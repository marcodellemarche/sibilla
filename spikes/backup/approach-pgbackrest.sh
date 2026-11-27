#!/usr/bin/env bash
# Approach B: pgBackRest in a sidecar. archive_command copies each segment into
# a spool volume; the sidecar pushes it and takes the (block incremental) backups.

# shellcheck source=lib.sh
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

idle=${SIBILLA_SPIKE_IDLE:-3600}
away=${SIBILLA_SPIKE_AWAY:-$idle}
rounds=${SIBILLA_SPIKE_ROUNDS:-10}

db="$prefix-pgbr-db"
sidecar="$prefix-pgbr-sidecar"
restored="$prefix-pgbr-restored"
work="$cache/work/pgbr"
# backup and check refuse an archive_command without the word "pgbackrest" in
# it (src/command/check/common.c), so the spool's path carries it.
spool=/var/lib/postgresql/pgbackrest-spool
archive_args=(-c archive_mode=on -c archive_timeout=60s
	-c "archive_command=cp %p $spool/%f.tmp && mv $spool/%f.tmp $spool/%f")

pgbr_down() {
	local c v
	for c in $(docker ps -a --format '{{.Names}}' | grep '^sibilla-backup-pgbr-'); do rm_containers "$c"; done
	for v in $(docker volume ls --format '{{.Name}}' | grep '^sibilla-backup-pgbr-'); do rm_volumes "$v"; done
}

# The sidecar's settings, one file per cluster under its own repository path.
# pgBackRest takes a host name as its "socket path" and connects over TCP.
env_file() { echo "$cache/work/pgbr-$1.env"; }
write_env() { # cluster
	(umask 077; cat >"$(env_file "$1")" <<-EOF
		PGBACKREST_STANZA=main
		PGBACKREST_REPO1_TYPE=s3
		PGBACKREST_REPO1_PATH=/pgbackrest/$1
		PGBACKREST_REPO1_S3_BUCKET=$s3_bucket
		PGBACKREST_REPO1_S3_ENDPOINT=$s3_endpoint
		PGBACKREST_REPO1_S3_REGION=$s3_region
		PGBACKREST_REPO1_S3_KEY=$s3_access
		PGBACKREST_REPO1_S3_KEY_SECRET=$s3_secret
		PGBACKREST_REPO1_S3_URI_STYLE=path
		PGBACKREST_REPO1_CIPHER_TYPE=aes-256-cbc
		PGBACKREST_REPO1_CIPHER_PASS=$cipher_pass
		PGBACKREST_REPO1_BUNDLE=y
		PGBACKREST_REPO1_BLOCK=y
		PGBACKREST_COMPRESS_TYPE=zst
		PGBACKREST_START_FAST=y
		PGBACKREST_PG1_PATH=/var/lib/postgresql/data
		PGBACKREST_PG1_SOCKET_PATH=$db
		PGBACKREST_PG1_USER=supabase_admin
		PGBACKREST_PG1_DATABASE=postgres
		PGPASSWORD=$db_password
		PGBACKREST_LOG_LEVEL_CONSOLE=info
		PGBACKREST_LOG_LEVEL_FILE=off
		PGBACKREST_LOCK_PATH=/tmp/pgbackrest
		RCLONE_CONFIG=/dev/null
		RCLONE_CONFIG_S3_TYPE=s3
		RCLONE_CONFIG_S3_PROVIDER=Other
		RCLONE_CONFIG_S3_ENDPOINT=$s3_endpoint
		RCLONE_CONFIG_S3_ACCESS_KEY_ID=$s3_access
		RCLONE_CONFIG_S3_SECRET_ACCESS_KEY=$s3_secret
		RCLONE_CONFIG_S3_REGION=$s3_region
		RCLONE_CONFIG_S3_FORCE_PATH_STYLE=true
		SIBILLA_ROOT_KEY_OBJECT=s3:$s3_bucket/pgbackrest-keys/$1/pgsodium_root.key.enc
	EOF
	)
}

pgbr_once() { # cluster args... : pgbackrest in a one-shot container, as postgres
	local cluster=$1; shift
	docker run --rm --user 100:101 --network "$net" --env-file "$(env_file "$cluster")" "$pgbackrest_image" pgbackrest "$@"
}

# A volume the postgres uid owns, for what a restore writes.
new_owned_volume() { # volume
	rm_volumes "$1"
	docker volume create "$1" >/dev/null
	docker run --rm -v "$1:/v" "$nginx_image" sh -c 'chown 100:101 /v && chmod 700 /v' || die "volume $1"
}

start_sidecar() { # cluster
	rm_containers "$sidecar"
	docker run -d --name "$sidecar" --user 100:101 --network "$net" --env-file "$(env_file "$1")" \
		-v "$prefix-pgbr-spool:/spool" -v "$prefix-pgbr-data:/var/lib/postgresql/data:ro" \
		-v "$here/tools/pgbackrest-uploader.sh:/uploader.sh:ro" "$pgbackrest_image" sh /uploader.sh >/dev/null ||
		die "sidecar"
}

# A new source cluster with archiving on, its sidecar, its stanza, and the Vault
# root key (outside PGDATA) encrypted with the repository passphrase next to it.
start_source() { # cluster seed|empty
	rm_containers "$db" "$sidecar"
	new_custom_volume "$prefix-pgbr-custom"
	rm_volumes "$prefix-pgbr-data"
	new_spool_volume "$prefix-pgbr-spool"
	write_env "$1"
	start_db "$db" "$prefix-pgbr-data" "$prefix-pgbr-custom" --docker -v "$prefix-pgbr-spool:$spool" -- "${archive_args[@]}"
	wait_db "$db" || die "$db not ready"
	if [ "$2" = seed ]; then
		seed_app "$db"
	else
		sql "$db" "create schema app; create table app.ticks (id bigserial primary key, at timestamptz not null default clock_timestamp())" >/dev/null
	fi
	start_sidecar "$1"
	docker exec "$sidecar" pgbackrest stanza-create >"$logdir/pgbackrest-$1-stanza.log" 2>&1 || die "stanza-create: $(why "$logdir/pgbackrest-$1-stanza.log")"
	docker exec "$sidecar" pgbackrest check >>"$logdir/pgbackrest-$1-stanza.log" 2>&1 || die "check: $(why "$logdir/pgbackrest-$1-stanza.log")"
	docker cp -q "$db:/etc/postgresql-custom/pgsodium_root.key" "$work/$1-root.key" || die "root key copy"
	docker run --rm --network "$net" --env-file "$(env_file "$1")" -v "$work:/work" "$pgbackrest_image" sh -c \
		"openssl enc -aes-256-cbc -pbkdf2 -pass env:PGBACKREST_REPO1_CIPHER_PASS -in /work/$1-root.key | rclone rcat \"\$SIBILLA_ROOT_KEY_OBJECT\"" ||
		die "root key upload"
}

backup() { # log-name type
	docker exec "$sidecar" pgbackrest backup --type="$2" >"$logdir/pgbackrest-$1.log" 2>&1
}

current_segment() { sql "$db" "select pg_walfile_name(pg_current_wal_lsn())"; }

# Waits until segment $1 has been archived and the spool is empty again.
wait_uploaded() { # segment seconds
	local i last
	for i in $(seq "$2"); do
		last=$(sql "$db" "select coalesce(last_archived_wal, '') from pg_stat_archiver")
		if [[ ! "$last" < "$1" ]] && [ -z "$(docker exec "$sidecar" ls /spool 2>/dev/null)" ]; then
			return 0
		fi
		sleep 1
		: "$i"
	done
	return 1
}

flush_wal() {
	local seg
	seg=$(current_segment)
	sql "$db" "select pg_switch_wal()" >/dev/null
	wait_uploaded "$seg" 120
}

# The repository's newest backup, as pgBackRest reports it.
backup_info() { pgbr_once "$1" info --output=json 2>/dev/null | jq -c "${2:-.[0].backup[-1]}"; }

# A restore as the brief defines it: empty volumes, the stock image, and only
# what an init container could prepare. Target empty means "as far as it goes".
restore() { # cluster target log-name
	local cluster=$1 target=$2 log="$logdir/pgbackrest-$3.log" args=()
	rm_containers "$restored"
	new_owned_volume "$prefix-pgbr-rdata"
	new_owned_volume "$prefix-pgbr-rwal"
	rm -f "$work/restored.key"
	if ! docker run --rm --name "$prefix-pgbr-fetch" --user 100:101 --network "$net" --env-file "$(env_file "$cluster")" \
		-v "$prefix-pgbr-rdata:/restore/data" -v "$prefix-pgbr-rwal:/restore/wal" -v "$work:/work" \
		-v "$here/tools/pgbackrest-restore.sh:/restore.sh:ro" "$pgbackrest_image" \
		timeout "${fetch_timeout:-1800}" sh /restore.sh restored.key >"$log" 2>&1; then
		return 1
	fi
	new_custom_volume "$prefix-pgbr-rcustom" "$work/restored.key"
	[ -n "$target" ] && args=(-c "recovery_target_time=$target" -c recovery_target_action=promote)
	start_db "$restored" "$prefix-pgbr-rdata" "$prefix-pgbr-rcustom" --docker -v "$prefix-pgbr-rwal:/restore/wal:ro" -- \
		-c "restore_command=cp /restore/wal/%f %p" "${args[@]}"
	if ! wait_writable "$restored" 300; then
		docker logs "$restored" >>"$log" 2>&1
		return 2
	fi
	docker logs "$restored" >>"$log" 2>&1
}

pgbr_down
start_s3
mkdir -p "$work" && chmod 0777 "$work"
cipher_pass=$(openssl rand -base64 48 | tr -d '\n')

# --- setup and the first backup --------------------------------------------------

step "source: the 100 MB app database with archiving to the spool"
start_source main seed
result "pgbackrest db size" "$(sql "$db" "select pg_database_size('postgres')")" bytes
flush_wal || fail "pgbackrest warm-up" "the first segment never reached S3"

step "first full backup"
stats_start "$sidecar" "$results/pgbackrest-sidecar-backup.stats"
s3_mark
t0=$(date +%s)
backup first-backup full || fail "pgbackrest first backup" "$(why "$logdir/pgbackrest-first-backup.log")"
result "pgbackrest first full backup" "$(s3_count)" "($(($(date +%s) - t0)) s) $(s3_count_by_method)"
result "pgbackrest sidecar during full backup" "$(stats_stop "$results/pgbackrest-sidecar-backup.stats")"
result "pgbackrest stored after first backup" "$(s3_stored pgbackrest/main)" bytes
result "pgbackrest first full, as pgBackRest sees it" "$(backup_info main '.[0].backup[-1] | {label, size: .info.size, repo: .info.repository.delta}')"

# --- the writes, each until its segment is on S3 ---------------------------------

workload() { # name sql
	local seg
	s3_mark
	sql "$db" "$2" >/dev/null || { fail "pgbackrest $1" "SQL failed"; return; }
	seg=$(current_segment)
	wait_uploaded "$seg" 240 || fail "pgbackrest $1" "segment $seg never uploaded"
	result "pgbackrest $1" "$(s3_count)" "$(s3_count_by_method)"
}

step "block incremental backup after ten updated rows"
flush_wal
workload ten-updated-rows "update app.notes set body = md5(random()::text) where id % 9000 = 0"
s3_mark
t0=$(date +%s)
backup incr-ten-rows incr || fail "pgbackrest incr after ten rows" "$(why "$logdir/pgbackrest-incr-ten-rows.log")"
result "pgbackrest incr backup after ten updated rows" "$(s3_count)" "($(($(date +%s) - t0)) s) $(s3_count_by_method)"
result "pgbackrest incr after ten rows, as pgBackRest sees it" "$(backup_info main '.[0].backup[-1] | {label, size: .info.size, repo: .info.repository.delta}')"

step "writes"
flush_wal
workload one-updated-row "update app.users set pass_hash = md5(random()::text) where email = 'user1@example.test'"
workload thousand-inserts "insert into app.notes (user_id, title, body) select (select id from app.users limit 1), 'bulk '||n, repeat(md5(n::text), 20) from generate_series(1, 1000) n"
stats_start "$sidecar" "$results/pgbackrest-sidecar-busy.stats"
workload whole-table-update "update app.notes set updated_at = now()"
result "pgbackrest sidecar during whole-table update" "$(stats_stop "$results/pgbackrest-sidecar-busy.stats")"

step "block incremental backup after the writes (whole-table update included)"
s3_mark
t0=$(date +%s)
backup incr-backup incr || fail "pgbackrest incr backup" "$(why "$logdir/pgbackrest-incr-backup.log")"
result "pgbackrest incr backup after the writes" "$(s3_count)" "($(($(date +%s) - t0)) s)"
backup_info main '.[0].backup[] | {label, type, size: .info.size, repo: .info.repository.delta}' | tee "$results/pgbackrest-backups.json"

# --- can the server read old backups ------------------------------------------------

step "encryption: what the sidecar's own settings can read"
first_label=$(backup_info main '.[0].backup[0].label' | tr -d '"')
first_seg=$(pgbr_once main repo-ls --recurse archive/main 2>/dev/null | grep -oE '[0-9A-F]{24}-' | head -1 | tr -d -)
manifest=$(docker exec "$sidecar" pgbackrest repo-get "backup/main/$first_label/backup.manifest" 2>&1)
grep -q '^\[backup\]' <<<"$manifest"
verdict "pgbackrest server reads old backups" "the sidecar decrypts the manifest of the first full backup ($first_label)" "the sidecar cannot decrypt it"
docker exec "$sidecar" pgbackrest archive-get "$first_seg" "/tmp/$first_seg" >/dev/null 2>&1
verdict "pgbackrest server reads old WAL" "the sidecar decrypts the oldest WAL segment ($first_seg)" "the sidecar cannot decrypt it"
docker run --rm --user 100:101 --network "$net" --env-file "$(env_file main)" -e PGBACKREST_REPO1_CIPHER_PASS=not-the-passphrase \
	"$pgbackrest_image" pgbackrest info >"$logdir/pgbackrest-wrong-pass.log" 2>&1
result "pgbackrest info with a wrong passphrase" "exit $?" "$(grep -E 'status:|FormatError' "$logdir/pgbackrest-wrong-pass.log" | head -2 | tr -s ' ' | tr '\n' ' ' | cut -c1-200)"

# --- idle ---------------------------------------------------------------------------

step "idle ${idle}s (pg_cron ticks once a minute, nothing else)"
flush_wal
stats_start "$sidecar" "$results/pgbackrest-sidecar-idle.stats"
s3_mark
sleep "$idle"
result "pgbackrest idle ${idle}s" "$(s3_count)" "$(s3_count_by_method)"
result "pgbackrest sidecar idle" "$(stats_stop "$results/pgbackrest-sidecar-idle.stats")"
result "pgbackrest stored after idle" "$(s3_stored pgbackrest/main)" bytes

# --- restore to a second in the middle of the writes ------------------------------

step "point-in-time restore"
start_ticks "$db"
sleep 15
hole_seg=$(current_segment)
sql "$db" "select pg_switch_wal()" >/dev/null
sleep 15
# Halfway between two ticks, so no commit sits on the boundary.
target=$(sql "$db" "select to_char((max(at) + interval '500 milliseconds') at time zone 'UTC', 'YYYY-MM-DD HH24:MI:SS.US+00') from app.ticks")
sleep 20
stop_ticks "$db"
flush_wal || fail "pgbackrest pitr" "the last segment never reached S3"
before=$(sql "$db" "select count(*) from app.ticks where at < '$target'")
after=$(sql "$db" "select count(*) from app.ticks where at >= '$target'")
source_print=$(fingerprint "$db")
note "target $target: $before ticks before it, $after after it on the source"

s3_mark
t0=$(date +%s)
restore main "$target" pitr
rc=$?
if [ "$rc" = 0 ]; then
	result "pgbackrest restore of the 100 MB db to a second" "$(($(date +%s) - t0)) s" "$(s3_count)"
	check_pitr pgbackrest "$restored" "$target" "$before" "$after" "$source_print"
else
	fail "pgbackrest pitr" "restore step $rc failed: $(why "$logdir/pgbackrest-pitr.log" 4)"
fi
rm_containers "$restored"

# --- restores made to fail ----------------------------------------------------------

step "restore with a WAL segment missing ($hole_seg)"
hole_obj=$(rclone lsf -R "s3:$s3_bucket/pgbackrest/main/archive/main/" 2>/dev/null | grep "/$hole_seg-")
[ -n "$hole_obj" ] || die "no object for $hole_seg"
rclone copyto "s3:$s3_bucket/pgbackrest/main/archive/main/$hole_obj" /work/aside >/dev/null 2>&1 || die "cannot copy $hole_seg aside"
rclone deletefile "s3:$s3_bucket/pgbackrest/main/archive/main/$hole_obj" >/dev/null 2>&1 || die "cannot delete $hole_seg"
docker exec "$sidecar" pgbackrest check >"$logdir/pgbackrest-check-hole.log" 2>&1
result "pgbackrest check with a segment missing" "exit $?" "$(grep -E 'ERROR|WARN|completed' "$logdir/pgbackrest-check-hole.log" | tail -1 | cut -c1-200)"
# The WAL ranges verify found are logged only at the detail level.
pgbr_once main verify --output=text --verbose --log-level-console=detail >"$logdir/pgbackrest-verify-hole.log" 2>&1
result "pgbackrest verify with a segment missing" "exit $?" "$(grep -E '^status:' "$logdir/pgbackrest-verify-hole.log" | head -1), $(grep -E '^    missing:' "$logdir/pgbackrest-verify-hole.log" | head -1 | tr -s ' ')"
result "pgbackrest verify WAL ranges" "$(grep -c 'wal start:' "$logdir/pgbackrest-verify-hole.log")" \
	"$(grep -oE 'wal start: [0-9A-F]+, wal stop: [0-9A-F]+' "$logdir/pgbackrest-verify-hole.log" | tr '\n' ';')"
docker exec "$sidecar" pgbackrest archive-get "$hole_seg" /tmp/seg >"$logdir/pgbackrest-archive-get-hole.log" 2>&1
result "pgbackrest archive-get of the missing segment" "exit $?" "$(grep -E 'unable to find|ERROR|WARN' "$logdir/pgbackrest-archive-get-hole.log" | tail -1 | cut -c1-200)"
restore main "$target" missing-wal
rc=$?
if [ "$rc" = 0 ]; then
	fail "pgbackrest missing-wal" "the restore came up as if nothing was missing"
else
	pass "pgbackrest missing-wal" "noticed (step $rc): $(why "$logdir/pgbackrest-missing-wal.log" 2 | tr '\n' ' ')"
fi
rm_containers "$restored"
restore main "" missing-wal-latest
rc=$?
if [ "$rc" = 0 ]; then
	result "pgbackrest missing-wal, restore to the end" "came up" \
		"with $(sql "$restored" "select count(*) from app.ticks") of $(sql "$db" "select count(*) from app.ticks") ticks: Postgres stops at the hole and promotes, no error"
else
	result "pgbackrest missing-wal, restore to the end" "failed (step $rc)" "$(why "$logdir/pgbackrest-missing-wal-latest.log" 1)"
fi
rm_containers "$restored"
rclone copyto /work/aside "s3:$s3_bucket/pgbackrest/main/archive/main/$hole_obj" >/dev/null 2>&1 || die "cannot put the segment back"

# The newest backup's largest object: a latest restore certainly reads it.
latest=$(backup_info main '.[0].backup[-1].label' | tr -d '"')
obj=$(rclone lsf -R --format sp "s3:$s3_bucket/pgbackrest/main/backup/main/$latest/" 2>/dev/null | sort -n | tail -1 | cut -d';' -f2)
step "restore with one byte flipped in $latest/$obj"
rclone copyto "s3:$s3_bucket/pgbackrest/main/backup/main/$latest/$obj" /work/obj.orig >/dev/null 2>&1 || die "cannot read $obj"
flip_byte "$cache/work/obj.orig" "$cache/work/obj.bad"
rclone copyto /work/obj.bad "s3:$s3_bucket/pgbackrest/main/backup/main/$latest/$obj" >/dev/null 2>&1 || die "cannot write $obj"
pgbr_once main verify --output=text --verbose >"$logdir/pgbackrest-verify-corrupt.log" 2>&1
result "pgbackrest verify with a flipped byte" "exit $?" "$(grep -E 'status: (error|invalid)|checksum invalid: [1-9]' "$logdir/pgbackrest-verify-corrupt.log" | head -3 | tr -s ' ' | tr '\n' ' ' | cut -c1-300)"
t0=$(date +%s)
fetch_timeout=240 restore main "$target" corrupt-object
rc=$?
result "pgbackrest restore of a corrupted object" "$([ "$rc" = 0 ] && echo came up || echo "failed (step $rc)")" \
	"after $(($(date +%s) - t0)) s, $(grep -cE 'ERROR|WARN.*retry' "$logdir/pgbackrest-corrupt-object.log") error lines"
if [ "$rc" = 0 ]; then
	fail "pgbackrest corrupt-object" "the restore came up from a corrupted backup"
else
	pass "pgbackrest corrupt-object" "noticed (step $rc): $(why "$logdir/pgbackrest-corrupt-object.log" 2 | tr '\n' ' ')"
fi
result "pgbackrest restore verifies what it read" "$([ "$rc" = 0 ] && echo no || echo yes)" "(one flipped byte in an encrypted backup object)"
rm_containers "$restored"
rclone copyto /work/obj.orig "s3:$s3_bucket/pgbackrest/main/backup/main/$latest/$obj" >/dev/null 2>&1 || die "cannot restore $obj"
rm -f "$cache/work/obj.orig" "$cache/work/obj.bad" "$cache/work/aside"
rm_volumes "$prefix-pgbr-rdata" "$prefix-pgbr-rwal" "$prefix-pgbr-rcustom"

# --- the sidecar dies, then S3 goes away --------------------------------------------

spool_report() { docker run --rm -v "$prefix-pgbr-spool:/s" "$nginx_image" sh -c 'echo "$(ls /s | wc -l) files, $(du -sm /s | cut -f1) MB"'; }

step "sidecar dies for 3 minutes, with a commit every second"
start_ticks "$db"
docker kill "$sidecar" >/dev/null
sleep 180
ticks0=$(sql "$db" "select count(*) from app.ticks")
sleep 2
[ "$(sql "$db" "select count(*) from app.ticks")" -gt "$ticks0" ]
verdict "pgbackrest sidecar-death writes" "commits go on" "commits stopped"
result "pgbackrest spool after 3 min without sidecar" "$(spool_report)" "$(sql "$db" "select 'archiver failed_count ' || failed_count from pg_stat_archiver")"
t0=$(date +%s)
start_sidecar main
if wait_uploaded "$(sql "$db" "select last_archived_wal from pg_stat_archiver")" 300; then
	result "pgbackrest catch-up after sidecar restart" "$(($(date +%s) - t0)) s"
else
	fail "pgbackrest sidecar catch-up" "spool not drained in 300 s"
fi

step "S3 unreachable for ${away}s, with a commit every second"
docker network disconnect "$net" "$proxy"
sleep "$away"
[ "$(sql "$db" "select count(*) from app.ticks")" -gt "$ticks0" ]
verdict "pgbackrest s3-away writes" "commits go on" "commits stopped"
result "pgbackrest spool after ${away}s without S3" "$(spool_report)" \
	"pg_wal $(sql "$db" "select pg_size_pretty(sum(size)) from pg_ls_waldir()"), $(docker logs "$sidecar" 2>&1 | grep -c 'push failed') failed pushes"
docker logs "$sidecar" 2>&1 | grep 'push failed' | tail -1 | cut -c1-300 | sed 's/^/   > last: /'
docker network connect "$net" "$proxy"
t0=$(date +%s)
if wait_uploaded "$(sql "$db" "select last_archived_wal from pg_stat_archiver")" 900; then
	result "pgbackrest catch-up after S3 returns" "$(($(date +%s) - t0)) s" "(nothing restarted)"
else
	fail "pgbackrest s3 catch-up" "spool not drained in 900 s"
fi
stop_ticks "$db"

# --- retention ----------------------------------------------------------------------

step "retention: three more full backups, then keep two"
for i in 1 2 3; do
	backup "full-$i" full || fail "pgbackrest full $i" "$(why "$logdir/pgbackrest-full-$i.log")"
done
listed=$(backup_info main '.[0].backup | length')
stored=$(s3_stored pgbackrest/main)
s3_mark
t0=$(date +%s)
pgbr_once main expire --repo1-retention-full=2 >"$logdir/pgbackrest-expire.log" 2>&1 || fail "pgbackrest expire" "$(why "$logdir/pgbackrest-expire.log")"
result "pgbackrest expire retention-full=2" "$(s3_count)" "($(($(date +%s) - t0)) s) $(s3_count_by_method)"
result "pgbackrest backups before and after expire" "$listed -> $(backup_info main '.[0].backup | length')" \
	"stored $stored -> $(s3_stored pgbackrest/main) bytes"

# --- how old is the newest commit that survives the server vanishing ----------------

step "data loss when the server vanishes ($rounds rounds)"
for round in $(seq "$rounds"); do
	start_source "rpo-$round" empty
	start_ticks "$db"
	sleep 5
	backup "rpo-$round-base" full || { fail "pgbackrest rpo $round" "base backup"; continue; }
	sleep $((20 + RANDOM % 60))
	kill_at=$(date +%s.%N)
	docker kill "$db" "$sidecar" >/dev/null
	rm_containers "$db" "$sidecar"
	rm_volumes "$prefix-pgbr-data" "$prefix-pgbr-spool" "$prefix-pgbr-custom"
	if restore "rpo-$round" "" "rpo-$round"; then
		last=$(sql "$restored" "select coalesce(extract(epoch from max(at)), 0) from app.ticks")
		[ "$last" = 0 ] && fail "pgbackrest rpo $round" "not even the ticks before the base backup survived"
		result "pgbackrest rpo round $round" "$(awk -v k="$kill_at" -v l="$last" 'BEGIN { printf "%.1f s", k - l }')" "lost since the newest surviving commit"
	else
		fail "pgbackrest rpo $round" "restore failed: $(why "$logdir/pgbackrest-rpo-$round.log")"
	fi
	rm_containers "$restored"
done
grep '^pgbackrest rpo round' "$result_file" | awk '{ v = $5 + 0; s += v; if (v > m) m = v; n++ }
	END { if (n) printf "pgbackrest rpo over %d rounds: max %.1f s, mean %.1f s\n", n, m, s / n }' | tee -a "$result_file"

pgbr_down
echo "approach B done, $failures failures"
[ "$failures" = 0 ]

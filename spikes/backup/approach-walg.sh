#!/usr/bin/env bash
# Approach A: WAL-G in a sidecar. archive_command copies each segment into a
# spool volume; the sidecar pushes it and takes the (delta) base backups.

# shellcheck source=lib.sh
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

idle=${SIBILLA_SPIKE_IDLE:-3600}
away=${SIBILLA_SPIKE_AWAY:-$idle}
rounds=${SIBILLA_SPIKE_ROUNDS:-10}

db="$prefix-walg-db"
sidecar="$prefix-walg-sidecar"
restored="$prefix-walg-restored"
spool=/var/lib/postgresql/spool
archive_args=(-c archive_mode=on -c archive_timeout=60s
	-c "archive_command=cp %p $spool/%f.tmp && mv $spool/%f.tmp $spool/%f")

walg_down() {
	local c v
	for c in $(docker ps -a --format '{{.Names}}' | grep '^sibilla-backup-walg-'); do rm_containers "$c"; done
	for v in $(docker volume ls --format '{{.Name}}' | grep '^sibilla-backup-walg-'); do rm_volumes "$v"; done
}

# The sidecar's settings, one file per cluster: each cluster gets its own prefix
# (WAL names restart with every initdb) and only the sidecar ever sees them.
env_file() { echo "$cache/work/walg-$1.env"; }
write_env() { # cluster
	(umask 077; cat >"$(env_file "$1")" <<-EOF
		WALG_S3_PREFIX=s3://$s3_bucket/walg/$1
		AWS_ENDPOINT=$s3_endpoint
		AWS_S3_FORCE_PATH_STYLE=true
		AWS_ACCESS_KEY_ID=$s3_access
		AWS_SECRET_ACCESS_KEY=$s3_secret
		AWS_REGION=$s3_region
		WALG_COMPRESSION_METHOD=zstd
		WALG_DELTA_MAX_STEPS=6
		WALG_LIBSODIUM_KEY=$libsodium_key
		WALG_LIBSODIUM_KEY_TRANSFORM=base64
		PGHOST=$db
		PGUSER=supabase_admin
		PGPASSWORD=$db_password
		PGDATABASE=postgres
		PGDATA=/var/lib/postgresql/data
	EOF
	)
}

walg_once() { # cluster args... : wal-g in a one-shot container
	local cluster=$1; shift
	docker run --rm --network "$net" --env-file "$(env_file "$cluster")" -v "$cache/work:/work" "$tools_image" wal-g "$@"
}

start_sidecar() { # cluster
	rm_containers "$sidecar"
	docker run -d --name "$sidecar" --network "$net" --env-file "$(env_file "$1")" \
		-v "$prefix-walg-spool:/spool" -v "$prefix-walg-data:/var/lib/postgresql/data:ro" \
		-v "$here/tools/walg-uploader.sh:/uploader.sh:ro" "$tools_image" sh /uploader.sh >/dev/null ||
		die "sidecar"
}

# A new source cluster with archiving on, its sidecar, and the Vault root key
# (outside PGDATA, so WAL-G does not see it) stored next to its backups.
start_source() { # cluster seed|empty
	rm_containers "$db" "$sidecar"
	new_custom_volume "$prefix-walg-custom"
	rm_volumes "$prefix-walg-data"
	new_spool_volume "$prefix-walg-spool"
	write_env "$1"
	start_db "$db" "$prefix-walg-data" "$prefix-walg-custom" --docker -v "$prefix-walg-spool:$spool" -- "${archive_args[@]}"
	wait_db "$db" || die "$db not ready"
	if [ "$2" = seed ]; then
		seed_app "$db"
	else
		sql "$db" "create schema app; create table app.ticks (id bigserial primary key, at timestamptz not null default clock_timestamp())" >/dev/null
	fi
	start_sidecar "$1"
	docker cp -q "$db:/etc/postgresql-custom/pgsodium_root.key" "$cache/work/$1-root.key" || die "root key copy"
	walg_once "$1" st put "/work/$1-root.key" custom/pgsodium_root.key 2>>"$logdir/walg-st.log" || die "root key upload"
}

backup_push() { # log-name [docker exec args...]
	local name=$1; shift
	docker exec "$@" "$sidecar" wal-g backup-push /var/lib/postgresql/data >"$logdir/walg-$name.log" 2>&1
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

# Ends the current segment and waits until it is on S3.
flush_wal() {
	local seg
	seg=$(current_segment)
	sql "$db" "select pg_switch_wal()" >/dev/null
	wait_uploaded "$seg" 120
}

# A restore as the brief defines it: empty volumes, the stock image, and only
# what an init container could prepare. Target empty means "as far as it goes".
restore() { # cluster backup target log-name
	local cluster=$1 backup=$2 target=$3 log="$logdir/walg-$4.log" args=()
	rm_containers "$restored"
	rm_volumes "$prefix-walg-rdata" "$prefix-walg-rwal"
	docker volume create "$prefix-walg-rdata" >/dev/null
	docker volume create "$prefix-walg-rwal" >/dev/null
	rm -f "$cache/work/restored.key"
	if ! docker run --rm --name "$prefix-walg-fetch" --network "$net" --env-file "$(env_file "$cluster")" -e WALG_DOWNLOAD_FILE_RETRIES="${retries:-15}" \
		-v "$prefix-walg-rdata:/restore/data" -v "$prefix-walg-rwal:/restore/wal" -v "$cache/work:/work" \
		-v "$here/tools/walg-restore.sh:/restore.sh:ro" "$tools_image" \
		timeout "${fetch_timeout:-1800}" sh /restore.sh "$backup" restored.key >"$log" 2>&1; then
		return 1
	fi
	new_custom_volume "$prefix-walg-rcustom" "$cache/work/restored.key"
	[ -n "$target" ] && args=(-c "recovery_target_time=$target" -c recovery_target_action=promote)
	start_db "$restored" "$prefix-walg-rdata" "$prefix-walg-rcustom" --docker -v "$prefix-walg-rwal:/restore/wal:ro" -- \
		-c "restore_command=cp /restore/wal/%f %p" "${args[@]}"
	if ! wait_writable "$restored" 300; then
		docker logs "$restored" >>"$log" 2>&1
		return 2
	fi
	docker logs "$restored" >>"$log" 2>&1
}

verdict() { # name ok-message failure-message, on the status of the previous command
	local rc=$?
	if [ "$rc" = 0 ]; then pass "$1" "$2"; else fail "$1" "$3"; fi
}

# Last lines of a log that say why something stopped.
why() { grep -E 'ERROR|FATAL|PANIC|error|failed' "$1" | grep -vE 'Finished|starting up' | tail -"${2:-2}" | cut -c1-300; }

walg_down
start_s3
libsodium_key=$(openssl rand -base64 32)

# --- setup and the first backup --------------------------------------------------

step "source: the 100 MB app database with archiving to the spool"
start_source main seed
result "walg db size" "$(sql "$db" "select pg_database_size('postgres')")" bytes
result "walg archive_mode context" "$(sql "$db" "select context from pg_settings where name = 'archive_mode'")" \
	"(postmaster: turning archiving on needs a Postgres restart; archive_command and archive_timeout only a reload)"
flush_wal || fail "walg warm-up" "the first segment never reached S3"

step "first full backup"
stats_start "$sidecar" "$results/walg-sidecar-backup.stats"
s3_mark
t0=$(date +%s)
backup_push first-backup || fail "walg first backup" "$(why "$logdir/walg-first-backup.log")"
result "walg first full backup" "$(s3_count)" "($(($(date +%s) - t0)) s) $(s3_count_by_method)"
result "walg sidecar during full backup" "$(stats_stop "$results/walg-sidecar-backup.stats")"
result "walg stored after first backup" "$(s3_stored walg/main)" bytes

# --- the writes, each until its segment is on S3 ---------------------------------

workload() { # name sql
	local seg
	s3_mark
	sql "$db" "$2" >/dev/null || { fail "walg $1" "SQL failed"; return; }
	seg=$(current_segment)
	# archive_timeout closes the segment within a minute; nothing is forced.
	wait_uploaded "$seg" 240 || fail "walg $1" "segment $seg never uploaded"
	result "walg $1" "$(s3_count)" "$(s3_count_by_method)"
}

step "writes"
flush_wal
workload one-updated-row "update app.users set pass_hash = md5(random()::text) where email = 'user1@example.test'"
workload thousand-inserts "insert into app.notes (user_id, title, body) select (select id from app.users limit 1), 'bulk '||n, repeat(md5(n::text), 20) from generate_series(1, 1000) n"
stats_start "$sidecar" "$results/walg-sidecar-busy.stats"
workload whole-table-update "update app.notes set updated_at = now()"
result "walg sidecar during whole-table update" "$(stats_stop "$results/walg-sidecar-busy.stats")"

step "delta backup after the writes"
s3_mark
t0=$(date +%s)
backup_push delta-backup || fail "walg delta backup" "$(why "$logdir/walg-delta-backup.log")"
result "walg delta backup" "$(s3_count)" "($(($(date +%s) - t0)) s)"
walg_once main backup-list --detail --json 2>/dev/null | jq -c '.[] | {backup_name, compressed_size, uncompressed_size}' |
	tee "$results/walg-backups.json"

# --- idle ---------------------------------------------------------------------------

step "idle ${idle}s (pg_cron ticks once a minute, nothing else)"
flush_wal
stats_start "$sidecar" "$results/walg-sidecar-idle.stats"
s3_mark
sleep "$idle"
result "walg idle ${idle}s" "$(s3_count)" "$(s3_count_by_method)"
result "walg sidecar idle" "$(stats_stop "$results/walg-sidecar-idle.stats")"
result "walg stored after idle" "$(s3_stored walg/main)" bytes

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
flush_wal || fail "walg pitr" "the last segment never reached S3"
before=$(sql "$db" "select count(*) from app.ticks where at < '$target'")
after=$(sql "$db" "select count(*) from app.ticks where at >= '$target'")
source_print=$(fingerprint "$db")
note "target $target: $before ticks before it, $after after it on the source"

s3_mark
t0=$(date +%s)
restore main LATEST "$target" pitr
rc=$?
if [ "$rc" = 0 ]; then
	result "walg restore of the 100 MB db to a second" "$(($(date +%s) - t0)) s" "$(s3_count)"
	got_before=$(sql "$restored" "select count(*) from app.ticks where at < '$target'")
	got_after=$(sql "$restored" "select count(*) from app.ticks where at >= '$target'")
	[ "$got_before" = "$before" ] && [ "$got_after" = 0 ]
	verdict "walg pitr rows" "$got_before ticks before the target are there, none of the $after after it" "before $got_before (want $before), after $got_after (want 0)"
	sql "$restored" "create table app.after_restore (x int); insert into app.after_restore values (1)" >/dev/null
	verdict "walg pitr writable" "insert after promotion works" "insert failed"
	[ "$(fingerprint "$restored")" = "$source_print" ]
	verdict "walg pitr extensions and roles" "same extensions, versions, roles and password hashes" "they differ from the source"
	checked=$(amcheck_all "$restored")
	verdict "walg pitr amcheck" "$checked btree indexes clean" "$checked"
	[ "$(sql "$restored" "select decrypted_secret from vault.decrypted_secrets where name = 'spike_secret'")" = spike-vault-secret-content ]
	verdict "walg pitr vault" "the Vault secret decrypts with the restored root key" "the Vault secret does not decrypt"
	docker exec -e PGPASSWORD=reader-pass-123 "$restored" \
		psql -X -h "$restored" -U app_reader -d postgres -tAc 'select count(*) from app.users' >/dev/null 2>&1
	verdict "walg pitr password" "app_reader logs in over TCP with its old password" "app_reader cannot log in with its password"
else
	fail "walg pitr" "restore step $rc failed: $(why "$logdir/walg-pitr.log" 4)"
fi
rm_containers "$restored"

# --- restores made to fail ----------------------------------------------------------

step "restore with a WAL segment missing ($hole_seg)"
rclone copyto "s3:$s3_bucket/walg/main/wal_005/$hole_seg.zst" "/work/aside.zst" >/dev/null 2>&1 || die "cannot copy $hole_seg aside"
rclone deletefile "s3:$s3_bucket/walg/main/wal_005/$hole_seg.zst" >/dev/null 2>&1 || die "cannot delete $hole_seg"
walg_once main wal-verify integrity >"$logdir/walg-wal-verify.log" 2>&1
note "wal-g wal-verify integrity says: $(grep -iE 'status|missing|LOST|FAILURE' "$logdir/walg-wal-verify.log" | head -3 | tr '\n' ' ' | cut -c1-300)"
restore main LATEST "$target" missing-wal
rc=$?
if [ "$rc" = 0 ]; then
	fail "walg missing-wal" "the restore came up as if nothing was missing"
else
	pass "walg missing-wal" "noticed (step $rc): $(why "$logdir/walg-missing-wal.log" 2 | tr '\n' ' ')"
fi
rm_containers "$restored"
# The same hole when restoring as far as the archive goes, as after losing the server.
restore main LATEST "" missing-wal-latest
rc=$?
if [ "$rc" = 0 ]; then
	result "walg missing-wal, restore to the end" "came up" \
		"with $(sql "$restored" "select count(*) from app.ticks") of $(sql "$db" "select count(*) from app.ticks") ticks: Postgres stops at the hole and promotes, no error"
else
	result "walg missing-wal, restore to the end" "failed (step $rc)" "$(why "$logdir/walg-missing-wal-latest.log" 1)"
fi
rm_containers "$restored"
rclone copyto /work/aside.zst "s3:$s3_bucket/walg/main/wal_005/$hole_seg.zst" >/dev/null 2>&1 || die "cannot put the segment back"

full=$(walg_once main backup-list --json 2>/dev/null | jq -r '.[0].backup_name')
part=$(rclone lsf -R "s3:$s3_bucket/walg/main/basebackups_005/$full/tar_partitions/" 2>/dev/null | grep '^part_' | head -1)
step "restore with one byte flipped in $full/$part"
rclone copyto "s3:$s3_bucket/walg/main/basebackups_005/$full/tar_partitions/$part" /work/part.orig >/dev/null 2>&1 || die "cannot read $part"
python3 -I -c 'import sys; b = bytearray(open(sys.argv[1], "rb").read()); b[len(b) // 2] ^= 0x01; open(sys.argv[2], "wb").write(b)' \
	"$cache/work/part.orig" "$cache/work/part.bad"
rclone copyto /work/part.bad "s3:$s3_bucket/walg/main/basebackups_005/$full/tar_partitions/$part" >/dev/null 2>&1 || die "cannot write $part"
# WAL-G retries a failed part with a doubling pause (15 times by default), so
# the fetch is cut short after 4 minutes.
t0=$(date +%s)
retries=1 fetch_timeout=240 restore main LATEST "$target" corrupt-object
rc=$?
note "$(grep -c 'corrupted chunk' "$logdir/walg-corrupt-object.log") 'corrupted chunk' errors in $(($(date +%s) - t0)) s, last: $(grep 'retries left' "$logdir/walg-corrupt-object.log" | tail -1 | cut -c1-120)"
if [ "$rc" = 0 ]; then
	fail "walg corrupt-object" "the restore came up from a corrupted backup"
else
	pass "walg corrupt-object" "noticed (step $rc): $(why "$logdir/walg-corrupt-object.log" 2 | tr '\n' ' ')"
fi
result "walg restore verifies what it read" "$([ "$rc" = 0 ] && echo no || echo yes)" "(one flipped byte in an encrypted base backup part)"
rm_containers "$restored"
rclone copyto /work/part.orig "s3:$s3_bucket/walg/main/basebackups_005/$full/tar_partitions/$part" >/dev/null 2>&1 || die "cannot restore $part"
rm -f "$cache/work/part.orig" "$cache/work/part.bad" "$cache/work/aside.zst"
rm_volumes "$prefix-walg-rdata" "$prefix-walg-rwal" "$prefix-walg-rcustom"

# --- the sidecar dies, then S3 goes away --------------------------------------------

spool_report() { docker run --rm -v "$prefix-walg-spool:/s" "$nginx_image" sh -c 'echo "$(ls /s | wc -l) files, $(du -sm /s | cut -f1) MB"'; }

step "sidecar dies for 3 minutes, with a commit every second"
start_ticks "$db"
docker kill "$sidecar" >/dev/null
sleep 180
ticks0=$(sql "$db" "select count(*) from app.ticks")
sleep 2
[ "$(sql "$db" "select count(*) from app.ticks")" -gt "$ticks0" ]
verdict "walg sidecar-death writes" "commits go on" "commits stopped"
result "walg spool after 3 min without sidecar" "$(spool_report)" "$(sql "$db" "select 'archiver failed_count ' || failed_count from pg_stat_archiver")"
t0=$(date +%s)
start_sidecar main
if wait_uploaded "$(sql "$db" "select last_archived_wal from pg_stat_archiver")" 300; then
	result "walg catch-up after sidecar restart" "$(($(date +%s) - t0)) s"
else
	fail "walg sidecar catch-up" "spool not drained in 300 s"
fi

step "S3 unreachable for ${away}s, with a commit every second"
docker network disconnect "$net" "$proxy"
sleep "$away"
[ "$(sql "$db" "select count(*) from app.ticks")" -gt "$ticks0" ]
verdict "walg s3-away writes" "commits go on" "commits stopped"
result "walg spool after ${away}s without S3" "$(spool_report)" \
	"pg_wal $(sql "$db" "select pg_size_pretty(sum(size)) from pg_ls_waldir()"), $(docker logs "$sidecar" 2>&1 | grep -c 'push failed') failed pushes"
docker logs "$sidecar" 2>&1 | grep 'push failed' | tail -1 | cut -c1-300 | sed 's/^/   > last: /'
docker network connect "$net" "$proxy"
t0=$(date +%s)
if wait_uploaded "$(sql "$db" "select last_archived_wal from pg_stat_archiver")" 900; then
	result "walg catch-up after S3 returns" "$(($(date +%s) - t0)) s" "(nothing restarted)"
else
	fail "walg s3 catch-up" "spool not drained in 900 s"
fi
stop_ticks "$db"

# --- retention ----------------------------------------------------------------------

step "retention: three more full backups, then keep two"
for i in 1 2 3; do
	backup_push "full-$i" -e WALG_DELTA_MAX_STEPS=0 || fail "walg full $i" "$(why "$logdir/walg-full-$i.log")"
done
listed=$(walg_once main backup-list --json 2>/dev/null | jq length)
stored=$(s3_stored walg/main)
s3_mark
t0=$(date +%s)
walg_once main delete retain FULL 2 --confirm >"$logdir/walg-delete.log" 2>&1 || fail "walg delete" "$(why "$logdir/walg-delete.log")"
result "walg delete retain FULL 2" "$(s3_count)" "($(($(date +%s) - t0)) s) $(s3_count_by_method)"
result "walg backups before and after delete" "$listed -> $(walg_once main backup-list --json 2>/dev/null | jq length)" \
	"stored $stored -> $(s3_stored walg/main) bytes"

# --- how old is the newest commit that survives the server vanishing ----------------

step "data loss when the server vanishes ($rounds rounds)"
for round in $(seq "$rounds"); do
	start_source "rpo-$round" empty
	start_ticks "$db"
	sleep 5
	backup_push "rpo-$round-base" || { fail "walg rpo $round" "base backup"; continue; }
	# A random point in the 60 s archive_timeout cycle.
	sleep $((20 + RANDOM % 60))
	kill_at=$(date +%s.%N)
	docker kill "$db" "$sidecar" >/dev/null
	rm_containers "$db" "$sidecar"
	rm_volumes "$prefix-walg-data" "$prefix-walg-spool" "$prefix-walg-custom"
	if restore "rpo-$round" LATEST "" "rpo-$round"; then
		last=$(sql "$restored" "select coalesce(extract(epoch from max(at)), 0) from app.ticks")
		[ "$last" = 0 ] && fail "walg rpo $round" "not even the ticks before the base backup survived"
		result "walg rpo round $round" "$(awk -v k="$kill_at" -v l="$last" 'BEGIN { printf "%.1f s", k - l }')" "lost since the newest surviving commit"
	else
		fail "walg rpo $round" "restore failed: $(why "$logdir/walg-rpo-$round.log")"
	fi
	rm_containers "$restored"
done
grep '^walg rpo round' "$result_file" | awk '{ v = $5 + 0; s += v; if (v > m) m = v; n++ }
	END { if (n) printf "walg rpo over %d rounds: max %.1f s, mean %.1f s\n", n, m, s / n }' | tee -a "$result_file"

walg_down
echo "approach A done, $failures failures"
[ "$failures" = 0 ]

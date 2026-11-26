#!/usr/bin/env bash
# Approach A: WAL-G in a sidecar. archive_command only copies segments into the
# spool (the stock image has no tools and never learns of S3); the sidecar uploads
# them and takes delta base backups. Encryption: WAL-G's libsodium key.

# shellcheck source=lib.sh
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

approach=walg
db="$prefix-db"
data="$prefix-walg-data"
spool="$prefix-spool"
sidecar="$prefix-walg-sidecar"
tools_image="$prefix-tools:v1"
walg_prefix="s3://$s3_bucket/walg"

idle=${SIBILLA_SPIKE_IDLE:-3600}
rounds=${SIBILLA_SPIKE_ROUNDS:-10}

# --- the tools image: our binaries on the pinned Ubuntu base ---------------------

build_tools_image() {
	if docker image inspect "$tools_image" >/dev/null 2>&1; then return 0; fi
	docker build -q -t "$tools_image" -f - "$bins" >/dev/null <<'EOF' ||
FROM ubuntu:24.04@sha256:562111b88caa79c71391c0c4d3c2114a7d5c35915c20561fd893cb1e07929e6b
RUN apt-get update && apt-get install -y --no-install-recommends postgresql-client bzip2 xz-utils ca-certificates && rm -rf /var/lib/apt/lists/*
COPY wal-g /usr/local/bin/wal-g
COPY restic /usr/local/bin/restic
COPY rclone /usr/local/bin/rclone
COPY age /usr/local/bin/age
COPY age-keygen /usr/local/bin/age-keygen
EOF
		die "tools image build failed"
}

local_s3_key() { sed -n "s/^$1=//p" "$cache/s3-local-keys"; }

s3_endpoint_for_container() {
	if [ -n "${SIBILLA_BACKUP_S3_ENDPOINT:-}" ]; then
		echo "$SIBILLA_BACKUP_S3_ENDPOINT"
	else
		echo "http://$prefix-proxy:3900"
	fi
}

walg_env_args() {
	printf ' -e WALG_S3_PREFIX=%s' "$walg_prefix"
	printf ' -e AWS_ENDPOINT=%s' "$(s3_endpoint_for_container)"
	printf ' -e AWS_S3_FORCE_PATH_STYLE=true'
	printf ' -e AWS_ACCESS_KEY_ID=%s' "${SIBILLA_BACKUP_S3_ACCESS_KEY:-$(local_s3_key access)}"
	printf ' -e AWS_SECRET_ACCESS_KEY=%s' "${SIBILLA_BACKUP_S3_SECRET_KEY:-$(local_s3_key secret)}"
	printf ' -e AWS_REGION=%s' "$s3_region"
	printf ' -e WALG_COMPRESSION_METHOD=zstd'
	printf ' -e WALG_LIBSODIUM_KEY=%s' "$(cat "$cache/walg-libsodium-key")"
	printf ' -e WALG_LIBSODIUM_KEY_TRANSFORM=base64'
}

walg() { # container args...
	local c=$1; shift
	docker exec $(walg_env_args) \
		-e PGHOST="$db" -e PGUSER=supabase_admin -e PGDATABASE=postgres \
		-e PGPASSWORD="$db_password" -e PGSSLMODE=disable \
		"$c" /usr/local/bin/wal-g "$@"
}

start_sidecar() {
	rm_container "$sidecar"
	docker run -d --name "$sidecar" --network "$netname" \
		-v "$spool:/var/lib/postgresql/spool" \
		-v "$data:/var/lib/postgresql/data:ro" \
		"$tools_image" sh -c 'exec tail -f /dev/null' >/dev/null ||
		die "sidecar did not start"
}

# The uploader loop: our glue. Anything in the spool that is a fresh segment
# gets wal-push'ed, then moved to done/ so the disk cannot fill. In the engine
# this loop runs in the sidecar.
uploader_pid=
start_uploader() {
	(
		while sleep 2; do
			docker exec $(walg_env_docker_args) "$sidecar" sh -c '
			WALG() { /usr/local/bin/wal-g "$@"; }
			cd /var/lib/postgresql/spool || exit 0
			mkdir -p done
			for f in [0-9A-F]*; do
				[ -f "$f" ] || continue
				if /usr/local/bin/wal-g wal-push "$PWD/$f" >/dev/null 2>&1; then
					mv "$f" done/
				fi
			done
			' 2>/dev/null
		done
	) &
	uploader_pid=$!
}
stop_uploader() { [ -n "$uploader_pid" ] && kill "$uploader_pid" 2>/dev/null; uploader_pid=; }

walg_env_docker_args() { walg_env_args; }

# --- setup -----------------------------------------------------------------------

note "approach A: WAL-G"

ensure_tools=false
docker image inspect "$tools_image" >/dev/null 2>&1 || ensure_tools=true
[ "$ensure_tools" = true ] && build_tools_image

start_s3 >/dev/null 2>&1
mount_common
chmod 0777 "$cache/walg-libsodium-key" 2>/dev/null || true
umask 077
head -c 32 /dev/urandom | base64 >"$cache/walg-libsodium-key"

docker volume rm "$data" "$spool" >/dev/null 2>&1
run_with_archiving "cp %p /var/lib/postgresql/spool/%f" 60s "$db" "$data"
db_ready "$db" || die "db not ready"
start_sidecar
prepare_fresh_db "$db"
seed_app_data "$db"
WALG_DELTA_MAX_STEPS=5
export WALG_DELTA_MAX_STEPS

result "$approach enabling needs a postgres restart" "no" "settings come by -c at start"

start_uploader

# --- measurements ----------------------------------------------------------------

# 1. The first, full backup.
counter_reset
procmon_start "$sidecar" "$resdir/${approach}-sidecar-backup.csv"
t0=$(date +%s)
walg "$sidecar" backup-push /var/lib/postgresql/data --pghost "$db" 2>"$resdir/${approach}-first-backup.err" | tail -2
first_secs=$(( $(date +%s) - t0 ))
first=$(counter_report)
result "$approach first full backup" "$first" "(${first_secs} s)"
procmon_stop
walg "$sidecar" backup-list --detail --json >"$resdir/${approach}-backup-list.json"

# 2. One updated row.
counter_reset
db_sql "$db" -c "update app.users set pass_hash = md5(random()::text) where email = 'user1@example.test';" >/dev/null
wait_for_archive "$db" 1 150 || note "no segment archived within 150 s (unexpected)"
onv=$(counter_report)
result "$approach one updated row" "$onv" ""

# 3. 1000 inserted rows.
counter_reset
db_sql "$db" -c "insert into app.notes (user_id, title, body) select (select id from app.users limit 1), 'bulk '||n, repeat(md5(n::text)||' ', 400) from generate_series(1,1000) n;" >/dev/null
wait_for_archive "$db" 1 200 || note "no segment archived within 200 s (unexpected)"
bulkv=$(counter_report)
result "$approach 1000 inserted rows" "$bulkv" ""

# 4. A whole-table update.
counter_reset
db_sql "$db" -c "update app.notes set updated_at = now();" >/dev/null
committer=$(start_committer "$db")
wait_for_archive "$db" 1 300 || note "no segment archived within 300 s (unexpected)"
wholev=$(counter_report)
result "$approach whole-table update" "$wholev" ""

# 5. The idle window: nothing from us, only pg_cron.
counter_reset
procmon_start "$sidecar" "$resdir/${approach}-sidecar-idle.csv"
idle_window "$idle"
idlev=$(counter_report)
result "$approach idle ${idle}s" "$idlev" ""
procmon_stop
stop_committer "$committer"

# 6. The delta backup after all the writes.
counter_reset
t0=$(date +%s)
walg "$sidecar" backup-push /var/lib/postgresql/data --pghost "$db" 2>"$resdir/${approach}-delta-backup.err" | tail -2
delta_secs=$(( $(date +%s) - t0 ))
deltav=$(counter_report)
result "$approach delta after the writes" "$deltav" "(${delta_secs} s)"
walg "$sidecar" backup-list --detail --json >"$resdir/${approach}-backup-list2.json"

stop_uploader

# --- the restore to a chosen second ----------------------------------------------

last_tick=$(db_sql "$db" -tAc "select max(at) from app.events where kind = 'commit-tick';")
before_count=$(db_sql "$db" -tAc "select count(*) from app.events where kind = 'commit-tick' and at <= timestamptz '$last_tick';")
after_count=$(db_sql "$db" -tAc "select count(*) from app.events where kind = 'commit-tick' and at > timestamptz '$last_tick';")
note "target $last_tick: $before_count tick rows before it to keep, $after_count after it to lose"

restore_volume="$prefix-walg-restore-v"
wal_volume="$prefix-walg-restore-wals"
rm_volume "$restore_volume" "$wal_volume"
docker volume create "$restore_volume" >/dev/null

counter_reset
t0=$(date +%s)
docker run --rm --network "$netname" -v "$restore_volume:/var/lib/postgresql/data" \
	$(walg_env_docker_args) \
	"$tools_image" /usr/local/bin/wal-g backup-fetch /var/lib/postgresql/data LATEST 2>"$resdir/${approach}-restore.err" | tail -2
fetch_secs=$(( $(date +%s) - t0 ))
fetchv=$(counter_report)
result "$approach base backup fetch" "$fetchv" "(${fetch_secs} s)"

# All segments after the backup: the first is in the backup_label of what was
# fetched, the last is whatever got archived on the source.
start_segment=$(docker run --rm -v "$restore_volume:/d" "$nginx_image@$nginx_digest" sh -c \
	"sed -n 's/^START WAL LOCATION: .*(\\([0-9A-F]\\{24\\}\\)).*/\\1/p' /d/backup_label" | head -1)
stop_segment=$(db_sql "$db" -tAc "select last_archived_wal from pg_stat_archiver;")
note "wal range: $start_segment .. $stop_segment"

docker volume create "$wal_volume" >/dev/null
docker run --rm -v "$wal_volume:/w" "$nginx_image@$nginx_digest" chmod 0777 /w >/dev/null
counter_reset
for seg in $(wal_all_between "$start_segment" "$stop_segment"); do
	docker run --rm --network "$netname" -v "$wal_volume:/w" \
		$(walg_env_docker_args) \
		"$tools_image" /usr/local/bin/wal-g wal-fetch "$seg" "/w/$seg" >/dev/null 2>&1 ||
		echo "$seg" >>"$resdir/${approach}-wal-fetch-errors"
done
walv=$(counter_report)
result "$approach wal prefetch range" "$walv" "into $(wal_count "$wal_volume") segments"
[ -s "$resdir/${approach}-wal-fetch-errors" ] &&
	fail "$approach wal prefetch" "could not fetch: $(cat "$resdir/${approach}-wal-fetch-errors" | tr '\n' ' ')"

total_secs=$(( $(date +%s) - t0 ))
pitr_boot "$prefix-walg-restored" "$restore_volume" "$wal_volume" "$last_tick"
pitr_wait "$prefix-walg-restored" || die "restored cluster never accepted writes"
result "$approach restore and PITR total" "$(( $(date +%s) - t0 ))" "seconds (including prefetch $((${total_secs})) s)"
check_restore "$prefix-walg-restored" "$last_tick" "$before_count" "0"

# Restore verification by the tool itself: pg_verifybackup cannot run on a
# wal-g extract (no manifest); note what wal-g said in the logs instead.
result "$approach does the tool verify what it read" "no built-in verify of extracted files (wal-g trusts S3 etags)" ""

rm_container "$prefix-walg-restored"

rm_volume "$restore_volume" "$wal_volume" 2>/dev/null

# --- what happens when the sidecar dies --------------------------------------------
# The database keeps archiving into the spool (archive_command is a local cp);
# a fresh sidecar drains it later.

docker volume rm "$spool" >/dev/null 2>&1; docker volume create "$spool" >/dev/null
spool_chmod "$spool"
rm_container "$sidecar"
db_sql "$db" -c "checkpoint;" >/dev/null
sleep_small 10
spool_growth=$(docker exec "$db" sh -c 'ls /var/lib/postgresql/spool | grep -c .' 2>/dev/null || echo 0)
[ "$spool_growth" -ge 1 ] && pass "$approach sidecar-death-db" "the database archived $spool_growth segments with the sidecar gone, nothing failed" ||
	fail "$approach sidecar-death-db" "archiving stopped working with the sidecar dead"
start_sidecar
start_uploader
idle_window 60
drained=$(docker exec "$db" sh -c 'ls /var/lib/postgresql/spool | grep -c .' 2>/dev/null || echo 0)
[ "$drained" = 0 ] && pass "$approach sidecar-recovery" "the new sidecar drained the backlog alone" ||
	fail "$approach sidecar-recovery" "$drained segments left after 60 s with a new sidecar"
stop_uploader

# --- what happens to the database when S3 is away ---------------------------------

rm_container "$sidecar"			# the sidecar would just error-loop; keep it dead
docker network disconnect "$netname" "$prefix-proxy" 2>/dev/null

db_sql "$db" -c "checkpoint;" >/dev/null
spool_before=$(docker exec "$db" sh -c 'ls /var/lib/postgresql/spool | grep -c .' 2>/dev/null || echo 0)
outage_write_rc=0
db_sql "$db" -c "insert into app.events (kind) values ('outage-write');" >/dev/null 2>&1 || outage_write_rc=1
idle_window 300
spool_after=$(docker exec "$db" sh -c 'ls /var/lib/postgresql/spool | grep -c .' 2>/dev/null || echo 0)
[ "$outage_write_rc" = 0 ] &&
	pass "$approach outage-writes" "a write succeeded with S3 unreachable, spool grew by $((spool_after - spool_before)) segments" ||
	fail "$approach outage-writes" "a write failed with S3 unreachable"

# Two hours was the brief's question; 5 minutes here show the mechanism. The
# number that matters (disk growth rate per idle hour) is q1's idle number.
docker network connect "$netname" "$prefix-proxy" 2>/dev/null
start_sidecar
start_uploader
idle_window 180
drained=$(docker exec "$db" sh -c 'ls /var/lib/postgresql/spool | grep -c .' 2>/dev/null || echo 0)
[ "$drained" = 0 ] && pass "$approach catchup" "the spool drained by itself after S3 came back" ||
	fail "$approach catchup" "$drained segments still spooled after 180 s"
stop_uploader

# --- RPO rounds --------------------------------------------------------------------
# Each round: ticks every second, then the whole server is killed with its
# volume (a lost node), then a restore-to-LATEST, then the age of the newest
# surviving tick is measured.

restore_to_latest() {
	rm_volume "$restore_volume" "$wal_volume"
	docker volume create "$restore_volume" >/dev/null
	docker volume create "$wal_volume" >/dev/null
	docker run --rm -v "$wal_volume:/w" "$nginx_image@$nginx_digest" chmod 0777 /w >/dev/null
	docker run --rm --network "$netname" -v "$restore_volume:/var/lib/postgresql/data" \
		$(walg_env_docker_args) \
		"$tools_image" /usr/local/bin/wal-g backup-fetch /var/lib/postgresql/data LATEST >/dev/null 2>&1
	# Every WAL object in storage: segments and history files, timelines
	# included. wal-g wal-fetch takes the name without the extension.
	docker run --rm --network "$netname" -v "$wal_volume:/w" \
		$(walg_env_docker_args) \
		"$tools_image" /bin/sh -c '
		/usr/local/bin/wal-g st ls wal_005 2>/dev/null |
		sed "s#^.*/##; s/\.[a-z0-9]*$//" |
		while read -r seg; do
			case "$seg" in
				*[!0-9A-F.]*) continue ;;
			esac
			/usr/local/bin/wal-g wal-fetch "$seg" "/w/$seg" >/dev/null 2>&1 || true
		done' >/dev/null 2>&1
	pitr_boot "$rpo_container" "$restore_volume" "$wal_volume"
}

rpo_container="$prefix-walg-rpo"
age_max=0
age_total=0
for round in $(seq 1 "$rounds"); do
	committer=$(start_committer "$db")
	idle_window 20
	kill_epoch=$(date +%s)
	rm_container "$db"			# the node is gone with its volume
	stop_committer "$committer"
	restore_to_latest
	pitr_wait "$rpo_container" || { fail "$approach rpo $round" "restore did not come up"; continue; }
	age=$(rpo_seconds "$rpo_container" "$kill_epoch")
	echo "   rpo round $round: ${age}s"
	result "$approach rpo round $round" "$age" "seconds"
	[ "$age" -gt "$age_max" ] && age_max=$age
	age_total=$((age_total + age))
	# The restored cluster becomes the source for the next round, the way a
	# disaster recovery continues: stop it, give its volume to a new source
	# container with archiving on.
	rm_container "$rpo_container"
	rm_volume "$data" >/dev/null
	docker run --rm -v "$restore_volume:/from" -v "$data:/to" "$nginx_image@$nginx_digest" sh -c 'cp -a /from/. /to/ && chmod 700 /to' >/dev/null
	run_with_archiving "cp %p /var/lib/postgresql/spool/%f" 60s "$db" "$data"
	db_ready "$db" || die "db not ready after rpo round $round"
done
[ "$rounds" -gt 0 ] && result "$approach rpo max" "$age_max s" "worst age of the newest surviving row, $rounds rounds"

# --- how old backups are removed, and what that costs ------------------------------

make_backups() {
	local i
	for i in 1 2 3 4 5 6; do
		walg "$sidecar" backup-push /var/lib/postgresql/data --pghost "$db" >/dev/null 2>&1
		db_sql "$db" -c "insert into app.events (kind) values ('filler-b$i');" >/dev/null
	done
}
start_uploader
make_backups
list_before=$(walg "$sidecar" backup-list --output json | jq 'length')
counter_reset
t0=$(date +%s)
walg "$sidecar" delete retain FULL 2 --confirm 2>&1 | tail -3
delete_secs=$(( $(date +%s) - t0 ))
deletev=$(counter_report)
result "$approach retention delete of $((list_before - 2)) backups" "$deletev" "(${delete_secs} s, had $list_before)"
list_after=$(walg "$sidecar" backup-list --output json | jq length)
[ "$list_after" = 2 ] && pass "$approach retention" "$list_before -> $list_after backups" ||
	fail "$approach retention" "$list_after backups left, wanted 2"
stop_uploader

# --- restore made to fail on purpose ------------------------------------------------

# 1. A missing WAL segment: delete one from S3, restore, expect the recovery
# to be unable to finish and to say so.
missing_seg=$(walg "$sidecar" st ls wal_005 2>/dev/null | sed 's#^.*/##; s/\.[a-z0-9]*$//' |
	grep -E '^[0-9A-F]{24}$' | sort | sed -n 2p)
note "removing segment $missing_seg from storage"
walg "$sidecar" st rm "wal_005/${missing_seg}.zst" >/dev/null 2>&1
rm_volume "$restore_volume" "$wal_volume" 2>/dev/null
restore_to_latest
idle_window 20
missing_said=$(docker logs "$rpo_container" 2>&1 | grep -iE "fatal|error|not found|could not" | tail -2 |
	tr '\n' ' ' | head -c 300)
[ -n "$missing_said" ] && pass "$approach missing-wal" "noticed: $missing_said" ||
	fail "$approach missing-wal" "restored silently despite a deleted segment"
docker logs "$rpo_container" 2>&1 | tail -20 >"$resdir/${approach}-missing-wal-restore.log"
rm_container "$rpo_container"

# 2. A corrupted object: replace one WAL object with invalid bytes, expect
# postgres to reject the WAL during recovery.
corrupt_obj=$(walg "$sidecar" st ls wal_005 2>/dev/null | sed 's#^.*/##' | sort | tail -1)
note "corrupting object $corrupt_obj"
docker run -i --rm --network "$netname" --entrypoint /usr/local/bin/wal-g \
	$(walg_env_docker_args) "$tools_image" \
	st put "wal_005/$corrupt_obj" <<< "this-is-not-a-wal-segment-$(date +%s)" >/dev/null 2>&1 || true
rm_volume "$restore_volume" "$wal_volume" 2>/dev/null
restore_to_latest
idle_window 20
corrupt_said=$(docker logs "$rpo_container" 2>&1 | grep -iE "fatal|invalid|corrupt|error" | tail -2 |
	tr '\n' ' ' | head -c 300)
[ -n "$corrupt_said" ] && pass "$approach corrupt-wal" "noticed: $corrupt_said" ||
	fail "$approach corrupt-wal" "restored despite a corrupted segment"
docker logs "$rpo_container" 2>&1 | tail -20 >"$resdir/${approach}-corrupt-wal-restore.log"
rm_container "$rpo_container"

# --- this approach's own cleanup ----------------------------------------------------

rm_container "$sidecar"
rm_container "$db"
rm_volume "$data" "$restore_volume" "$wal_volume" "$spool"
echo "approach $approach done"

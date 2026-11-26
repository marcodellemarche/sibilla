#!/usr/bin/env bash
# Approach A: WAL-G in a sidecar. archive_command only copies segments into the
# spool (the stock image has no tools and never learns of S3); the sidecar
# uploads them and takes base and delta backups. Encryption: wal-g's libsodium.

# shellcheck source=lib.sh
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

approach=walg
db="$prefix-db"
data="$prefix-walg-data"
spool="$prefix-spool"
sidecar="$prefix-walg-sidecar"
tools_image="$prefix-tools:$(sha256sum "$here/tools/prefetch-wals-walg.sh" | cut -c1-12)"
walg_prefix="s3://$s3_bucket/walg"

idle=${SIBILLA_SPIKE_IDLE:-3600}
rounds=${SIBILLA_SPIKE_ROUNDS:-10}

step() { printf '\n=== %s\n' "$*"; }

# --- the tools image: our binaries on the pinned Ubuntu base ---------------------

build_tools_image() {
	if docker image inspect "$tools_image" >/dev/null 2>&1; then return 0; fi
	cp "$here/tools/prefetch-wals-walg.sh" "$bins/"
	docker build -q -t "$tools_image" -f - "$bins" >/dev/null <<'EOF' ||
FROM ubuntu:24.04@sha256:562111b88caa79c71391c0c4d3c2114a7d5c35915c20561fd893cb1e07929e6b
RUN apt-get update && apt-get install -y --no-install-recommends postgresql-client bzip2 xz-utils ca-certificates && rm -rf /var/lib/apt/lists/*
COPY wal-g restic rclone age age-keygen /usr/local/bin/
COPY prefetch-wals-walg.sh /usr/local/bin/prefetch-wals-walg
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

walg_docker_env() {
cat <<ENVVARS
WALG_S3_PREFIX=$walg_prefix
AWS_ENDPOINT=$(s3_endpoint_for_container)
AWS_S3_FORCE_PATH_STYLE=true
AWS_ACCESS_KEY_ID=${SIBILLA_BACKUP_S3_ACCESS_KEY:-$(local_s3_key access)}
AWS_SECRET_ACCESS_KEY=${SIBILLA_BACKUP_S3_SECRET_KEY:-$(local_s3_key secret)}
AWS_REGION=$s3_region
WALG_COMPRESSION_METHOD=zstd
WALG_DELTA_MAX_STEPS=5
WALG_LIBSODIUM_KEY=$(cat "$cache/walg-libsodium-key")
WALG_LIBSODIUM_KEY_TRANSFORM=base64
PGHOST=$db
PGUSER=supabase_admin
PGDATABASE=postgres
PGPASSWORD=$db_password
PGSSLMODE=disable
ENVVARS
}

# Written once, after the keys exist: the uploader loop and the driver both
# read it, and a concurrent rewrite would let one of them see a half file.
env_file="$cache/${approach}-env"
walg_env_flags() { printf ' --env-file %s' "$env_file"; }
write_env_file() { walg_docker_env >"$env_file"; }

# A different cluster (a fresh initdb) has a different system identifier and
# its own WAL numbering: it needs its own prefix, which is also what a
# platform would give each project.
use_prefix() { # prefix-name
	walg_prefix="s3://$s3_bucket/walg-$1"
	write_env_file
}

# Raw object download with rclone: wal-g's st get insists on decoding, which
# mangles an object written with --no-encrypt --no-compress.
s3_rclone_env() {
	printf ' -e RCLONE_CONFIG_S3_TYPE=s3 -e RCLONE_CONFIG_S3_PROVIDER=Other'
	printf ' -e RCLONE_CONFIG_S3_ENDPOINT=%s' "$(s3_endpoint_for_container)"
	printf ' -e RCLONE_CONFIG_S3_ACCESS_KEY_ID=%s' "${SIBILLA_BACKUP_S3_ACCESS_KEY:-$(local_s3_key access)}"
	printf ' -e RCLONE_CONFIG_S3_SECRET_ACCESS_KEY=%s' "${SIBILLA_BACKUP_S3_SECRET_KEY:-$(local_s3_key secret)}"
	printf ' -e RCLONE_CONFIG_S3_REGION=%s' "$s3_region"
	printf ' -e RCLONE_CONFIG_S3_FORCE_PATH_STYLE=true'
}
s3_get_raw() { # remote-path local-dir
	local remote=$1 outdir=$2
	docker run --rm --network "$netname" $(s3_rclone_env) -v "$outdir:/out" \
		"$tools_image" rclone copyto "s3:$s3_bucket/walg/$remote" "/out/$(basename "$remote")"
}

# wal-g command in a container: walgc <container> <args...>
walgc() {
	local c=$1; shift
	docker exec $(walg_env_flags) "$c" timeout 280 /usr/local/bin/wal-g "$@"
}

# wal-g as a one-shot container: walgr <docker-run-args...> -- <args...>
walgr() {
	local docker_args=()
	while [ "$1" != "--" ]; do docker_args+=("$1"); shift; done
	shift
	docker run --rm --network "$netname" $(walg_env_flags) \
		"${docker_args[@]}" "$tools_image" timeout 280 /usr/local/bin/wal-g "$@"
}

start_sidecar() {
	rm_container "$sidecar"
	docker run -d --name "$sidecar" --network "$netname" \
		-v "$spool:/var/lib/postgresql/spool" \
		-v "$data:/var/lib/postgresql/data:ro" \
		"$tools_image" sh -c 'exec tail -f /dev/null' >/dev/null ||
		die "sidecar did not start"
}

# The uploader loop: our glue. Each pass pushes every spooled segment and
# moves it to done/. Every failure of every pass is logged and counted.
uploader_pid=
uploader_log="$logdir/${approach}-uploader.log"
uploader_dead=false
trap 'uploader_dead=true' USR1
start_uploader() {
	: >"$uploader_log"
	(
		parent=$$
		while :; do
			docker exec $(walg_env_flags) "$sidecar" sh -c '
				cd /var/lib/postgresql/spool || exit 1
				mkdir -p done
				for f in [0-9A-F]*; do
					[ -f "$f" ] || continue
					out=$(timeout 120 /usr/local/bin/wal-g wal-push "$f" 2>&1)
					if [ $? = 0 ]; then
						mv "$f" done/ && echo "pushed $f"
					else
						echo "PUSH FAILED $f rc=$? :: $(echo "$out" | tail -1)"
					fi
				done
			' >>"$uploader_log" 2>&1
			kill -0 "$parent" 2>/dev/null || exit 0
			sleep 3
		done
	) &
	uploader_pid=$!
}

stop_uploader() {
	[ -n "$uploader_pid" ] && kill "$uploader_pid" 2>/dev/null && wait "$uploader_pid" 2>/dev/null
	uploader_pid=
}

# The fail-stop discipline: call between steps. Prints the failures so a smoke
# run stops at the first step that did not hold.
check_step() {
	if [ "${failures:-0}" -gt "${step_failures:-0}" ]; then
		echo "STOP: step failures: see above" >&2
		exit 1
	fi
	step_failures=${failures:-0}
}

# --- setup -----------------------------------------------------------------------

note "approach A: WAL-G"
build_tools_image
start_s3
mount_common
umask 077
head -c 32 /dev/urandom | base64 >"$cache/walg-libsodium-key"

write_env_file
docker volume rm "$data" "$spool" >/dev/null 2>&1 || true
run_with_archiving "cp %p /var/lib/postgresql/spool/%f" 60s "$db" "$data"
db_ready "$db" || die "db not ready"
start_sidecar
prepare_fresh_db "$db"
seed_app_data "$db"

# Vault's root key lives next to PGDATA in the real deployment (planner
# finding): back it up with the database and prove it decrypts after the
# restore. Here the secret itself proves the round trip.
db_sql "$db" -c "select vault.create_secret('spike-vault-secret-content', 'spike_secret');" >/dev/null ||
	die "cannot create the vault secret"

result "$approach enabling needs a postgres restart" "no" "settings arrive by -c with the pod update"

start_uploader

# Warm-up check before measuring anything: the uploader must already have
# pushed at least one segment. If not, everything below would measure zero.
step "warm-up: first archived segment must reach S3"
db_sql "$db" -c "checkpoint;" >/dev/null
if ! wait_for_archive "$db" 1 120; then
	fail "$approach warm-up" "no segment archived in 120 s"
fi
pushed=$(grep -c "^pushed" "$uploader_log")
[ "${pushed:-0}" -ge 1 ] || fail "$approach warm-up" "the uploader pushed nothing: $(grep -c 'PUSH FAILED' "$uploader_log") failures in $uploader_log"
check_step || exit 1
first_pushed=$(db_sql "$db" -tAc "select last_archived_wal from pg_stat_archiver;")
note "uploader pushed its first segment ($first_pushed): $(grep -c '^pushed' "$uploader_log") pushes so far"

# --- measurements ----------------------------------------------------------------

# 1. The first, full backup (the sidecar also carries the custom dir: Vault's key).
step "first full backup"
counter_reset
procmon_start "$sidecar" "$resdir/${approach}-sidecar-backup.csv"
t0=$(date +%s)
if ! timeout 300 docker exec $(walg_env_flags) "$sidecar" /usr/local/bin/wal-g \
	backup-push /var/lib/postgresql/data >"$logdir/${approach}-first-backup.out" 2>"$logdir/${approach}-first-backup.err"; then
	fail "$approach first backup" "backup-push failed: $(tail -2 "$logdir/${approach}-first-backup.err" | tr '\n' ' ')"
fi
first_secs=$(( $(date +%s) - t0 ))
procmon_stop
first=$(counter_report)
result "$approach first full backup" "$first" "(${first_secs} s)"

# The operator keeps Vault's root key in /etc/postgresql-custom (the `custom`
# subPath of the same volume as PGDATA). wal-g only sees PGDATA, so our glue
# carries the key with every backup: one object, a few dozen bytes.
docker cp "$db":/etc/postgresql-custom/pgsodium_root.key "$cache/${approach}-pgsodium_root.key" 2>/dev/null ||
	note "no pgsodium root key found in the db container: the custom dir is empty?"
if [ -s "$cache/${approach}-pgsodium_root.key" ]; then
	timeout 60 docker run --rm --network "$netname" $(walg_env_flags) \
		-v "$cache/${approach}-pgsodium_root.key:/key:ro" \
		"$tools_image" /usr/local/bin/wal-g st put --no-encrypt --no-compress -f /key custom/pgsodium_root.key \
		>/dev/null 2>"$logdir/${approach}-st-put.err" &&
		note "uploaded the vault root key with the backup" ||
		fail "$approach custom dir" "could not upload pgsodium_root.key: $(tail -1 "$logdir/${approach}-st-put.err")"
fi

# the custom dir: pgsodium's root key travels with each backup, keyed by the
# backup name wal-g just made
last_backup=$(timeout 60 docker exec $(walg_env_flags) "$sidecar" /usr/local/bin/wal-g backup-list --detail --json |
	jq -r '.[-1].backup_name' 2>/dev/null || echo "")
docker cp "$sidecar":/etc/postgresql-custom/pgsodium_root.key "$cache/${approach}-pgsodium_root.key" 2>/dev/null ||
	true
step_failures_before=$failures
[ -n "$last_backup" ] || { fail "$approach backup-list" "no backup listed after backup-push"; last_backup=unknown; }

# 2..5. The workloads. Each waits for its own archived segment so the sidecar
# sees the effect before the counters are read.
workload() { # label sql
	local label=$1 sql=$2 got
	counter_reset
	if ! db_sql "$db" -c "$sql" >/dev/null 2>"$logdir/${approach}-workload-$label.err"; then
		fail "$approach $label" "the SQL failed: $(tail -1 "$logdir/${approach}-workload-$label.err")"
		return
	fi
	wait_for_archive "$db" 1 180 ||
		fail "$approach $label" "no segment was archived within 180 s; nothing to push"
	sleep_small 10	# let the uploader see the new file
	got=$(counter_report)
	result "$approach $label" "$got" ""
}

workload one-updated-row "update app.users set pass_hash = md5(random()::text) where email = 'user1@example.test';"
workload thousand-inserts "insert into app.notes (user_id, title, body) select (select id from app.users limit 1), 'bulk '||n, repeat(md5(n::text)||' ', 400) from generate_series(1,1000) n;"
workload whole-table "update app.notes set updated_at = now();"

# The idle window: nothing changes; only pg_cron ticks and the forced segments.
step "idle window (${idle}s)"
counter_reset
procmon_start "$sidecar" "$resdir/${approach}-sidecar-idle.csv"
idle_window "$idle"
idlev=$(counter_report)
result "$approach idle ${idle}s" "$idlev" ""
procmon_stop

# 6. The delta backup.
step "delta backup"
counter_reset
t0=$(date +%s)
if ! timeout 300 docker exec $(walg_env_flags) "$sidecar" /usr/local/bin/wal-g \
	backup-push /var/lib/postgresql/data >"$logdir/${approach}-delta-backup.out" 2>"$logdir/${approach}-delta-backup.err"; then
	fail "$approach delta backup" "delta backup-push failed: $(tail -2 "$logdir/${approach}-delta-backup.err" | tr '\n' ' ')"
fi
delta_secs=$(( $(date +%s) - t0 ))
deltav=$(counter_report)
result "$approach delta after the writes" "$deltav" "(${delta_secs} s)"

if [ -s "$cache/${approach}-pgsodium_root.key" ]; then
	timeout 60 docker run --rm --network "$netname" $(walg_env_flags) \
		-v "$cache/${approach}-pgsodium_root.key:/key:ro" \
		"$tools_image" /usr/local/bin/wal-g st put --no-encrypt --no-compress -f /key custom/pgsodium_root.key \
		>/dev/null 2>&1
fi

stop_uploader
check_step || exit 1

# --- the restore to a chosen second ----------------------------------------------

step "PITR to a target second"
# The target has to sit inside the archived WAL, not past its end: keep the
# committer writing, force one segment out, and pick a second a little before
# the newest archived segment. Then let a few more ticks in, which the restore
# must lose.
committer=$(start_committer "$db")
sleep_small 15
db_sql "$db" -c "checkpoint;" >/dev/null
wait_for_archive "$db" 1 180 || fail "$approach pitr" "no segment archived before the target"
last_archived=$(db_sql "$db" -tAc "select last_archived_wal from pg_stat_archiver;")
note "last archived segment before the target: $last_archived"
sleep_small 5
target=$(db_sql "$db" -tAc "select to_char(max(at) at time zone 'UTC', 'YYYY-MM-DD HH24:MI:SS.US') || '+00' from app.events where kind = 'commit-tick';")
before_count=$(db_sql "$db" -tAc "select count(*) from app.events where kind = 'commit-tick' and at < timestamptz '$target';")
note "target $target, $before_count tick rows to keep"
# a few more ticks after the target, which must not be in the restored cluster
sleep_small 10
after_count=$(db_sql "$db" -tAc "select count(*) from app.events where kind = 'commit-tick' and at >= timestamptz '$target';")
note "$after_count ticks committed after the target must be lost"
stop_committer "$committer"
# everything up to the target must be on S3 before the restore: force the
# segment holding it out and wait until the uploader has pushed it.
db_sql "$db" -c "checkpoint;" >/dev/null
wait_for_archive "$db" 1 240 || fail "$approach pitr" "the segment holding the target never archived"
sleep_small 15	# let the uploader push what the archiver just wrote
pushed_count=$(grep -c '^pushed' "$uploader_log")
note "the uploader has pushed $pushed_count segments; last archived $(db_sql "$db" -tAc "select last_archived_wal from pg_stat_archiver;")"

restore_volume="$prefix-walg-restore-v"
wal_volume="$prefix-walg-restore-wals"
rm_volume "$restore_volume" "$wal_volume"
docker volume create "$restore_volume" >/dev/null
docker volume create "$wal_volume" >/dev/null
docker run --rm -v "$wal_volume:/w" "$nginx_image@$nginx_digest" chmod 0777 /w >/dev/null

start_uploader
counter_reset
t0=$(date +%s)
if ! timeout 280 docker run --rm --network "$netname" $(walg_env_flags) \
	-v "$restore_volume:/var/lib/postgresql/data" \
	"$tools_image" /usr/local/bin/wal-g backup-fetch /var/lib/postgresql/data LATEST \
	>"$logdir/${approach}-restore-fetch.out" 2>"$logdir/${approach}-restore-fetch.err"; then
	fail "$approach restore fetch" "backup-fetch failed: $(tail -2 "$logdir/${approach}-restore-fetch.err" | tr '\n' ' ')"
fi
fetch_secs=$(( $(date +%s) - t0 ))
fetchv=$(counter_report)
result "$approach base fetch" "$fetchv" "(${fetch_secs} s)"

# the custom dir comes down with it (Vault's root key)
docker run --rm --network "$netname" $(walg_env_flags) \
	-v "$restore_volume:/var/lib/postgresql/data" \
	"$tools_image" /bin/sh -c '
	/usr/local/bin/wal-g st get custom/pgsodium_root.key >/var/lib/postgresql/data/../pgsodium_root.key 2>/dev/null ||
		echo "no custom dir in storage (first run)"' >>"$logdir/${approach}-restore-fetch.out" 2>&1 || true
stop_uploader

mkdir -p "$cache/${approach}-custom"
rm -f "$cache/${approach}-custom/pgsodium_root.key"
s3_get_raw custom/pgsodium_root.key "$cache/${approach}-custom" \
	>"$logdir/${approach}-custom-fetch.out" 2>"$logdir/${approach}-custom-fetch.err" ||
	note "custom dir not in storage yet: $(tail -1 "$logdir/${approach}-custom-fetch.err" 2>/dev/null)"

# Every WAL object in storage: segments and timeline history files.
counter_reset
timeout 280 docker run --rm --network "$netname" $(walg_env_flags) \
	-v "$wal_volume:/w" \
	"$tools_image" /usr/local/bin/prefetch-wals-walg /w \
	>"$logdir/${approach}-wal-prefetch.out" 2>"$logdir/${approach}-wal-prefetch.err"
walv=$(counter_report)
grep "fetch failed" "$logdir/${approach}-wal-prefetch.out" | tee -a "$logdir/${approach}-wal-prefetch.err" | head -3
[ -s "$logdir/${approach}-wal-prefetch.err" ] &&
	fail "$approach wal prefetch" "some segments would not come down"

# boot with the custom volume and the fetched wals
custom_volume="$prefix-walg-custom-restored"
rm_volume "$custom_volume"
docker volume create "$custom_volume" >/dev/null
if [ -s "$cache/${approach}-custom/pgsodium_root.key" ]; then
	seed_custom_volume "$custom_volume" "$cache/${approach}-custom/pgsodium_root.key"
	note "restored the vault root key into the custom volume"
else
	seed_custom_volume "$custom_volume"
	note "no vault key in storage: the custom volume holds the image's files only"
fi
RESTORE_CUSTOM_VOLUME="$custom_volume" pitr_boot "$prefix-walg-restored" "$restore_volume" "$wal_volume" "$target"
if ! pitr_wait "$prefix-walg-restored"; then
	fail "$approach pitr" "the restored cluster never reached a writable state"
	docker logs "$prefix-walg-restored" 2>&1 | tail -20 >"$logdir/${approach}-pitr-fail.log"
	echo "--- restored cluster log:" >&2
	tail -6 "$logdir/${approach}-pitr-fail.log" >&2
else
	result "$approach restore+PITR total" "$(( $(date +%s) - t0 ))" "seconds since fetch start"
fi
check_restore "$prefix-walg-restored" "$target" "$before_count" 0
result "$approach does the tool verify what it restored" "no" "wal-g has no check of what it extracted; pg_verifybackup cannot run on its tar parts"
rm_container "$prefix-walg-restored"
rm_volume "$restore_volume" "$wal_volume"
check_step || exit 1

# --- the sidecar dies -------------------------------------------------------------

step "sidecar death"
rm_container "$sidecar"
db_sql "$db" -c "checkpoint;" >/dev/null
sleep_small 5
if ! db_sql "$db" -c "insert into app.events (kind) values ('sidecar-dead');" >/dev/null 2>"$logdir/${approach}-sidecar-death.err"; then
	fail "$approach sidecar-death" "a write failed with the sidecar dead"
else
	pass "$approach sidecar-death" "writes still work (archive_command is a local cp)"
fi
spooled=$(spool_queued "$db")
[ "${spooled:-0}" -ge 1 ] && note "$spooled segment(s) queued while the sidecar was dead"
# the OUTAGE test doubles as the recovery test (a longer window).

# --- S3 away for five minutes ------------------------------------------------------

step "S3 unreachable"
rm_container "$sidecar"
docker network disconnect "$netname" "$prefix-proxy" 2>/dev/null || true
db_sql "$db" -c "checkpoint;" >/dev/null
spool_before=$(spool_queued "$db")
if ! db_sql "$db" -c "insert into app.events (kind) values ('outage-write');" >/dev/null 2>"$logdir/${approach}-outage-write.err"; then
	fail "$approach outage" "a write failed with S3 unreachable"
fi
idle_window 300
spool_after=$(spool_queued "$db")
result "$approach spool growth while S3 away (5 min)" "$((spool_after - spool_before))" "segments"
docker network connect "$netname" "$prefix-proxy" 2>/dev/null || true

# catch-up: a fresh sidecar must drain without help
start_sidecar
start_uploader
# Wait for the drain rather than for a fixed window: the queued segments go
# one per pass, and a big outage leaves many.
catchup_secs=0
while [ "$catchup_secs" -lt 600 ]; do
	queued=$(spool_queued "$db")
	[ "${queued:-1}" = 0 ] && break
	sleep_small 10
	catchup_secs=$((catchup_secs + 10))
done
if [ "${queued:-1}" = 0 ]; then
	pass "$approach catchup" "the spool drained alone after S3 came back, in ${catchup_secs}s"
else
	fail "$approach catchup" "$queued segments still queued after ${catchup_secs}s"
fi
stop_uploader
check_step || exit 1

# --- RPO rounds ---------------------------------------------------------------------

step "RPO rounds"
rpo_container="$prefix-walg-rpo"
custom_volume="$prefix-walg-custom-restored"
# The restored clusters in this section reuse the custom volume seeded above,
# so every RPO round reads the same Vault key.

restore_to_latest() {
	rm_volume "$restore_volume" "$wal_volume"
	docker volume create "$restore_volume" >/dev/null
	docker volume create "$wal_volume" >/dev/null
	docker run --rm -v "$wal_volume:/w" "$nginx_image@$nginx_digest" chmod 0777 /w >/dev/null
	start_uploader
	timeout 280 docker run --rm --network "$netname" $(walg_env_flags) \
		-v "$restore_volume:/var/lib/postgresql/data" \
		"$tools_image" /usr/local/bin/wal-g backup-fetch /var/lib/postgresql/data LATEST \
		>/dev/null 2>"$logdir/${approach}-rpo-fetch.err" ||
		fail "$approach rpo fetch" "backup-fetch failed"
	docker run --rm --network "$netname" $(walg_env_flags) \
		-v "$wal_volume:/w" \
		"$tools_image" /bin/sh -c '
		/usr/local/bin/prefetch-wals-walg /w' >"$logdir/${approach}-rpo-prefetch.out" 2>&1
	stop_uploader
	RESTORE_CUSTOM_VOLUME="$custom_volume" pitr_boot "$rpo_container" "$restore_volume" "$wal_volume"
}

age_max=0
# A fresh source with its own prefix and a base backup, so each round measures
# one cluster's own lag and not the lag it inherited.
fresh_source() { # label
	rm_volume "$data"
	docker volume create "$data" >/dev/null
	use_prefix "$1"
	run_with_archiving "cp %p /var/lib/postgresql/spool/%f" 60s "$db" "$data"
	db_ready "$db" || die "db not ready for $1"
	prepare_fresh_db "$db"
	seed_app_data "$db" >/dev/null
	# A few committed ticks before the base, so the restored cluster has rows
	# to show even when everything after the base is lost.
	committer=$(start_committer "$db")
	sleep_small 10
	stop_committer "$committer"
	start_uploader
	timeout 280 docker exec $(walg_env_flags) "$sidecar" /usr/local/bin/wal-g \
		backup-push /var/lib/postgresql/data >/dev/null 2>"$logdir/${approach}-rpo-backup.err" ||
		fail "$approach rpo base" "the base backup of $1 failed: $(tail -1 "$logdir/${approach}-rpo-backup.err")"
	stop_uploader
}

for round in $(seq 1 "$rounds"); do
	fresh_source "rpo$round"
	committer=$(start_committer "$db")
	idle_window 15
	kill_epoch=$(date +%s)
	rm_container "$db"		# the node dies with its disk
	rm_volume "$data"
	stop_committer "$committer"
	restore_to_latest
	if ! pitr_wait "$rpo_container"; then
		fail "$approach rpo $round" "the restore did not come up"
		docker logs "$rpo_container" 2>&1 | tail -4 >"$logdir/${approach}-rpo-$round-fail.log"
		rm_container "$rpo_container"
		exit 1
	fi
	src_last=$(db_sql "$db" -tAc "select coalesce(max(at)::text,'-') from app.events where kind='commit-tick';" 2>/dev/null || echo lost)
	rest_last=$(db_sql "$rpo_container" -tAc "select coalesce(max(at)::text,'-') from app.events where kind='commit-tick';")
	note "kill at $(date -d "@$kill_epoch" -u +%H:%M:%S)Z, source last tick $src_last, restored last tick $rest_last"
	if ! age=$(rpo_seconds "$rpo_container" "$kill_epoch"); then
		fail "$approach rpo $round" "the restored cluster has no committed tick at all"
		age=""
	fi
	if [ -n "$age" ]; then
		result "$approach rpo round $round" "$age" "s since kill of the newest surviving commit"
		[ "$age" -gt "$age_max" ] && age_max=$age
		echo "   round $round: ${age}s"
	fi
	rm_container "$rpo_container"
done
result "$approach rpo max (worst of $rounds)" "$age_max" "s"
check_step || exit 1

# --- retention -----------------------------------------------------------------------

step "retention"
start_sidecar
start_uploader
# Full backups only, so `retain FULL 2` has something to expire.
for _ in 1 2 3 4; do
	timeout 280 docker exec -e WALG_DELTA_MAX_STEPS=0 $(walg_env_flags) "$sidecar" \
		/usr/local/bin/wal-g backup-push /var/lib/postgresql/data \
		>/dev/null 2>"$logdir/${approach}-filler.err" ||
		fail "$approach retention fillers" "a filler backup failed: $(tail -1 "$logdir/${approach}-filler.err")"
	db_sql "$db" -c "insert into app.events (kind) values ('filler');" >/dev/null
done
list_before=$(timeout 60 docker exec $(walg_env_flags) "$sidecar" /usr/local/bin/wal-g backup-list --json 2>/dev/null | jq 'length')
counter_reset
t0=$(date +%s)
timeout 280 docker exec $(walg_env_flags) "$sidecar" /usr/local/bin/wal-g delete retain FULL 2 --confirm \
	>"$logdir/${approach}-delete.out" 2>"$logdir/${approach}-delete.err" ||
	fail "$approach retention" "delete failed: $(tail -2 "$logdir/${approach}-delete.err" | tr '\n' ' ')"
del_secs=$(( $(date +%s) - t0 ))
delv=$(counter_report)
list_after=$(timeout 60 docker exec $(walg_env_flags) "$sidecar" /usr/local/bin/wal-g backup-list --json 2>/dev/null | jq length)
result "$approach retention delete $((list_before - list_after)) of ${list_before} backups" "$delv" "(${del_secs} s) left $list_after"
[ "$list_after" = 2 ] && pass "$approach retention-count" "$list_before -> $list_after" ||
	fail "$approach retention-count" "wanted 2 backups left, have $list_after"
stop_uploader
check_step || exit 1

# --- restore made to fail --------------------------------------------------------------

step "restore failures, deliberate"
start_uploader

# a missing middle segment: delete it from storage, restore must not come up
missing_seg=$(timeout 60 docker exec $(walg_env_flags) "$sidecar" /usr/local/bin/wal-g st ls wal_005 2>/dev/null |
	awk '$1=="obj" {print $NF}' | sed 's/\.zst//' | sort | sed -n 3p)
note "deleting segment $missing_seg from storage"
timeout 60 docker exec $(walg_env_flags) "$sidecar" /usr/local/bin/wal-g st rm "wal_005/${missing_seg}.zst" >/dev/null 2>"$logdir/${approach}-st-rm.err"
rm_volume "$restore_volume" "$wal_volume"
restore_to_latest
idle_window 30
# A hole in the WAL is either refused outright or stops recovery short. Both
# are noticed; what must not happen is a restore that looks complete.
if pitr_wait "$rpo_container"; then
	recovered_to=$(db_sql "$rpo_container" -tAc "select coalesce(max(at)::text,'-') from app.events where kind='commit-tick';")
	fail "$approach missing-wal" "the restore came up as if complete despite a hole (recovered to $recovered_to)"
else
	what=$(docker logs "$rpo_container" 2>&1 | grep -iE 'could not|fatal|not found|no such file' | tail -2 | tr '\n' ' ')
	pass "$approach missing-wal" "refused: $(echo "$what" | head -c 220)"
fi
docker logs "$rpo_container" 2>&1 | tail -15 >"$resdir/${approach}-missing-wal-restore.log"
rm_container "$rpo_container"

# the hole in storage stays on purpose: the corruption test below restores
# around it, and the retention reset in a full rerun starts from a clean bucket

# a corrupted segment: valid name, garbage content
corrupt_seg=$(timeout 60 docker exec $(walg_env_flags) "$sidecar" /usr/local/bin/wal-g st ls wal_005 2>/dev/null |
	awk '$1=="obj" {print $NF}' | sort | tail -1)
note "corrupting $corrupt_seg"
rm_volume "$restore_volume" "$wal_volume"
# wal-fetch first (decrypt+decompress fails or yields garbage), then restore
restore_to_latest
# corrupt the fetched copy in the wal volume, then boot on it (the storage copy
# is wal-g-encrypted; the honest corruption is at storage level)
timeout 30 docker run --rm -v "$wal_volume:/w" alpine:3.19 sh -c "printf 'garbage-where-a-segment-should-be' > /w/${corrupt_seg%.zst}"
pitr_boot "$rpo_container" "$restore_volume" "$wal_volume"
idle_window 30
if pitr_wait "$rpo_container"; then
	fail "$approach corrupt-wal" "the restore came up despite a corrupted segment"
else
	what=$(docker logs "$rpo_container" 2>&1 | grep -iE 'invalid|corrupt|fatal|error' | tail -3 | tr '\n' ' ')
	pass "$approach corrupt-wal" "refused: $(echo "$what" | head -c 240)"
fi
docker logs "$rpo_container" 2>&1 | tail -15 >"$resdir/${approach}-corrupt-wal-restore.log"
rm_container "$rpo_container"
stop_uploader
check_step || exit 1

# --- cleanup ----------------------------------------------------------------------------

rm_container "$sidecar" "$db"
rm_volume "$data" "$restore_volume" "$wal_volume"
echo "approach $approach done: $failures failures"
exit $([ $failures = 0 ] && echo 0 || echo 1)

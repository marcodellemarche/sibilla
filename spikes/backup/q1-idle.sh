#!/usr/bin/env bash
# Question 1: what does the empty database write per hour by itself, and how
# much does archive_timeout change it. Runs on a fresh empty volume.

# shellcheck source=lib.sh
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

idle=${SIBILLA_SPIKE_IDLE:-3600}

mount_common

note "starting the empty database with pg_cron parked and no archiving"
docker volume rm "$prefix-empty" >/dev/null 2>&1
start_db "$prefix-db" "$prefix-empty" \
	-c hba_file=/etc/postgresql-custom/hba-backup.conf \
	-c summarize_wal=on
db_ready "$prefix-db" || die "empty db not ready"
prepare_fresh_db "$prefix-db"

wal_dir=/var/lib/postgresql/data/pg_wal
wal_size() { docker exec "$prefix-db" sh -c "du -sb $wal_dir" | cut -f1; }

before_size=$(wal_size)
sleep "$idle"
after_size=$(wal_size)
result "q1 wal bytes in ${idle}s of idle pg_cron" "$((after_size - before_size))" bytes
db_sql "$prefix-db" -tc "select count(*) from cron.job_run_details;"

# The same window with archive_timeout=60s: the archiver only moves completed
# segments, so this measures how many forced segments an hour costs.
note "restarting with archive_timeout=60s to count forced segments"
docker rm -f "$prefix-db" >/dev/null
start_db "$prefix-db" "$prefix-empty" \
	-c hba_file=/etc/postgresql-custom/hba-backup.conf \
	-c archive_mode=always \
	-c "archive_command=cp %p /var/lib/postgresql/spool/%f" \
	-c archive_timeout=60s \
	-c summarize_wal=on
db_ready "$prefix-db" || die "empty db not ready"

# Count only the segments archived inside the window: the spool is emptied
# first and whatever lands in it after that is the forced set.
docker exec "$prefix-db" sh -c "rm -f /var/lib/postgresql/spool/*" 2>/dev/null
sleep "$idle"
segments=$(docker exec "$prefix-db" sh -c "ls /var/lib/postgresql/spool | grep -c .")
result "q1 archived segments in ${idle}s with archive_timeout=60s" "$segments" "segments"

# How big are those segments really, gzip'ed the way an uploader would?
spool_count=$(docker exec "$prefix-db" sh -c "ls /var/lib/postgresql/spool | wc -l")
raw_size=$(docker exec "$prefix-db" sh -c "du -sb /var/lib/postgresql/spool" | cut -f1)
comp_pipe=$(docker exec "$prefix-db" sh -c "cat /var/lib/postgresql/spool/* | gzip -6 | wc -c")
[ "$spool_count" = 0 ] && comp_pipe=0
result "q1 spool segments in the window" "$spool_count" "files"
result "q1 their raw size" "$raw_size" "bytes"
result "q1 their size gzipped -6 (one stream)" "$comp_pipe" "bytes"
if [ "$spool_count" -gt 0 ]; then
	pass "q1" "an idle database still archives ${segments} segments in ${idle}s, $((raw_size / 1024 / 1024)) MiB raw"
fi

rm_container "$prefix-db"
rm_volume "$prefix-empty"
rm_volume "$prefix-spool"

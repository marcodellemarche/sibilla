#!/usr/bin/env bash
# Question 1: WAL of an empty idle database (pg_cron, a polled logical slot),
# with and without a cron job, with and without archive_timeout=60s.

# shellcheck source=lib.sh
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

idle=${SIBILLA_SPIKE_IDLE:-3600}
spool=/var/lib/postgresql/spool
variants="nojob-plain nojob-archive job-plain job-archive"

q1_down() {
	local v
	for v in $variants; do
		rm_containers "$prefix-q1-$v"
		rm_volumes "$prefix-q1-$v-data" "$prefix-q1-$v-custom" "$prefix-q1-$v-spool"
	done
}

start_variant() { # variant
	local v=$1 name="$prefix-q1-$1" args=()
	new_custom_volume "$name-custom"
	rm_volumes "$name-data"
	new_spool_volume "$name-spool"
	case "$v" in
		*-archive) args=(-c archive_mode=on -c "archive_command=cp %p $spool/%f" -c archive_timeout=60s) ;;
	esac
	start_db "$name" "$name-data" "$name-custom" --docker -v "$name-spool:$spool" -- "${args[@]}"
	wait_db "$name" || die "$name not ready"
	sql "$name" "create extension if not exists pg_cron" >/dev/null || die "$name pg_cron"
	sql "$name" "select pg_create_logical_replication_slot('realtime', 'test_decoding')" >/dev/null || die "$name slot"
	case "$v" in
		job-*) sql "$name" "select cron.schedule('tick', '* * * * *', 'select 1')" >/dev/null ;;
	esac
	docker exec -d "$name" psql -X -U supabase_admin -d postgres -c \
		"do \$\$ begin loop perform count(*) from pg_logical_slot_get_changes('realtime', null, null); commit; perform pg_sleep(10); end loop; end \$\$;"
}

q1_down
step "q1: four empty databases idle for ${idle}s"
for v in $variants; do start_variant "$v"; done
# Let the first boot settle (init scripts, first checkpoint) before measuring.
sleep 120
declare -A lsn0
for v in $variants; do
	name="$prefix-q1-$v"
	lsn0[$v]=$(sql "$name" "select pg_current_wal_lsn()")
	docker exec "$name" sh -c "rm -f $spool/*"
	sql "$name" "select pg_stat_reset_shared('archiver')" >/dev/null
done
note "measuring from $(date -u +%H:%M:%S)Z"
sleep "$idle"

hours=$(awk -v s="$idle" 'BEGIN { printf "%.3f", s / 3600 }')
note "window ${idle}s = $hours h; per-hour figures are the window scaled by 1/$hours"
for v in $variants; do
	name="$prefix-q1-$v"
	lsn1=$(sql "$name" "select pg_current_wal_lsn()")
	bytes=$(sql "$name" "select pg_wal_lsn_diff('$lsn1', '${lsn0[$v]}')::bigint")
	case "$v" in
		*-plain)
			result "q1 $v wal bytes in ${idle}s" "$bytes" "(LSN $lsn1 - ${lsn0[$v]})"
			# What wrote it: the WAL records of the window by resource manager.
			docker exec "$name" pg_waldump --stats -p /var/lib/postgresql/data/pg_wal \
				-s "${lsn0[$v]}" -e "$lsn1" >"$logdir/q1-$v-waldump.txt" 2>&1 ||
				note "$v: pg_waldump could not read the whole window (segments recycled)"
			note "$v: top writers by bytes:"
			awk '$1 ~ /^[A-Za-z]/ && $2 ~ /^[0-9]+$/ && $2 > 0 { print "      " $0 }' "$logdir/q1-$v-waldump.txt" |
				grep -v ' Total ' | sort -k7 -n -r | head -6
			;;
		*-archive)
			archived=$(sql "$name" "select archived_count || ' archived, ' || failed_count || ' failed' from pg_stat_archiver")
			result "q1 $v segments archived in ${idle}s" "$archived"
			rm -rf "$cache/work/q1-$v"
			mkdir -p "$cache/work/q1-$v"
			docker cp -q "$name:$spool/." "$cache/work/q1-$v/"
			raw=$(cat "$cache/work/q1-$v"/0* 2>/dev/null | wc -c)
			zst=0 gz=0
			for f in "$cache/work/q1-$v"/0*; do
				[ -f "$f" ] || continue
				zst=$((zst + $(zstd -3 -c -q "$f" | wc -c)))
				gz=$((gz + $(gzip -6 -c "$f" | wc -c)))
			done
			result "q1 $v spooled bytes raw" "$raw"
			result "q1 $v spooled bytes zstd -3 (per file)" "$zst"
			result "q1 $v spooled bytes gzip -6 (per file)" "$gz"
			rm -rf "$cache/work/q1-$v"
			;;
	esac
done
q1_down

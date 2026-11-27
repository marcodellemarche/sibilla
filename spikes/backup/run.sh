#!/usr/bin/env bash
# Driver: run.sh <deps|q1|walg|pgbackrest|all|down>. SIBILLA_SPIKE_IDLE (seconds, default 3600)
# and SIBILLA_SPIKE_ROUNDS (default 10) shorten the slow parts.

# shellcheck source=lib.sh
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

run_part() { # part
	local rc
	: >"$results/$1.txt"
	bash "$here/$1.sh" 2>&1 | tee "$logdir/$1.log"
	rc=${PIPESTATUS[0]}
	[ "$rc" = 0 ] && echo "PASS $1" || echo "FAIL $1 (exit $rc), log in $logdir/$1.log"
	return "$rc"
}

# Every part shares one S3 server, proxy and network, so one run at a time.
exec 9>"$cache/run.lock"
flock -n 9 || die "another run.sh is running (lock $cache/run.lock)"

case "${1:-}" in
	deps) download_deps && build_tools_image && build_pgbackrest_image ;;
	q1) require_disk 30 && run_part q1-idle ;;
	walg) require_disk 30 && build_tools_image && run_part approach-walg ;;
	pgbackrest) require_disk 30 && build_tools_image && build_pgbackrest_image && run_part approach-pgbackrest ;;
	streaming) die "approach $1 is not written yet (see FINDINGS.md)" ;;
	all) require_disk 30 && build_tools_image && build_pgbackrest_image && run_part q1-idle && run_part approach-walg && run_part approach-pgbackrest ;;
	down) down_all && note "every sibilla-backup-* container, volume and image is gone, and $net" ;;
	*) sed -n '2,3p' "$0"; exit 2 ;;
esac

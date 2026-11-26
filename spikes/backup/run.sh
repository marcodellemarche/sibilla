#!/usr/bin/env bash
# Driver: run.sh <deps|s3|q1|walg|pgbackrest|streaming|all|down>. SIBILLA_SPIKE_IDLE
# (sec, 3600) and SIBILLA_SPIKE_ROUNDS (10) shrink the slow parts for smoke runs.

set -u -o pipefail

# shellcheck source=lib.sh
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

idle_seconds=${SIBILLA_SPIKE_IDLE:-3600}
kill_rounds=${SIBILLA_SPIKE_ROUNDS:-10}

cmd=${1:-help}

case "$cmd" in
	down)
		down_all
		exit 0
		;;
	help | "")
		grep '^#' "$0" | head -8
		echo "commands: deps s3 q1 walg pgbackrest streaming all down"
		exit 0
		;;
	deps | s3 | q1 | walg | pgbackrest | streaming | all)
		;;
	*)
		die "unknown command $cmd"
		;;
esac

: >"$resdir/measurements.txt"
log="$logdir/$cmd.log"

require_disk 12
[ "$cmd" = down ] || clean_own

case "$cmd" in
	deps)
		download_deps
		build_pgbackrest
		note "tools ready"
		;;
	s3)
		start_s3
		;;
	q1)
		bash "$here/q1-idle.sh" |& tee "$log"
		;;
	walg | pgbackrest | streaming)
		bash "$here/approach-$cmd.sh" |& tee "$log"
		[ "${PIPESTATUS[0]}" = 0 ] || fail "$cmd" "the driver exited non-zero"
		;;
	all)
		download_deps
		build_pgbackrest
		start_s3
		for part in q1 walg pgbackrest streaming; do
			bash "$here/run.sh" "$part"
		done
		down_all
		;;
esac

[ $failures = 0 ] && echo "ALL PASS" || echo "$failures FAILURES"
exit $([ $failures = 0 ] && echo 0 || echo 1)

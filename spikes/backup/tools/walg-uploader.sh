#!/bin/sh
# The sidecar's main loop: push each finished segment in the spool, oldest
# first, and delete it once WAL-G has it. A failed push is retried next pass.
cd /spool || exit 1
while :; do
	for f in *; do
		case "$f" in *.tmp | "*") continue ;; esac
		if out=$(wal-g wal-push "/spool/$f" 2>&1); then
			rm -f "$f"
			echo "$(date +%s) pushed $f"
		else
			echo "$(date +%s) push failed $f: $(echo "$out" | tail -1)"
			break
		fi
	done
	sleep 1
done

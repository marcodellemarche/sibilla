#!/bin/sh
# Fetched into the tools image: downloads every WAL object under the wal_005
# prefix into $1. Prints one line per object that would not come down.
set -u
dest=$1
/usr/local/bin/wal-g st ls wal_005 2>/dev/null |
awk '$1 == "obj" { print $NF }' |
while read -r name; do
	seg=${name%.*}
	if /usr/local/bin/wal-g wal-fetch "$seg" "$dest/$seg" >/dev/null 2>&1; then
		:
	else
		echo "fetch failed: $name"
	fi
done

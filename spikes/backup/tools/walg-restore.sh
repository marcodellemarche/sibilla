#!/bin/sh
# What an init container would do before the stock image starts: a base backup
# into /restore/data, every archived WAL segment into /restore/wal, and the
# Vault root key into /work/<name>.
set -eu
backup=$1 keyout=$2
wal-g backup-fetch /restore/data "$backup"
touch /restore/data/recovery.signal
chown -R 100:101 /restore/data /restore/wal
chmod 700 /restore/data
wal-g st get custom/pgsodium_root.key.zst "/work/$keyout"
for seg in $(wal-g st ls wal_005/ | awk '$1 == "obj" { print $NF }' | sed 's/\.[a-z0-9]*$//'); do
	wal-g wal-fetch "$seg" "/restore/wal/$seg"
done
chown -R 100:101 /restore/wal
echo "fetched $(find /restore/wal -type f | wc -l) WAL files"

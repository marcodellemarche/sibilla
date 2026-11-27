#!/bin/sh
# What an init container would do before the stock image starts: the latest
# backup into /restore/data, every archived WAL segment into /restore/wal, and
# the Vault root key into /work/<name>. Runs as the postgres uid.
set -eu
keyout=$1
# archive-get checks each segment against the pg_control it finds here.
export PGBACKREST_PG1_PATH=/restore/data
pgbackrest restore --recovery-option="restore_command=cp /restore/wal/%f %p"
for seg in $(pgbackrest repo-ls --recurse archive/main | grep -oE '[0-9A-F]{24}-' | tr -d -); do
	pgbackrest archive-get "$seg" "/restore/wal/$seg"
done
rclone cat "$SIBILLA_ROOT_KEY_OBJECT" | openssl enc -d -aes-256-cbc -pbkdf2 -pass env:PGBACKREST_REPO1_CIPHER_PASS >"/work/$keyout"
echo "fetched $(find /restore/wal -type f | wc -l) WAL files"

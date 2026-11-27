# Backup spike: findings so far

Task 049. This file covers question 1 (how quiet an idle database is) and approach A (WAL-G), points 5 and 6 of the brief. Approach B (pgBackRest) and approach C (streaming with `pg_receivewal`) are not done yet: no script, no numbers. The recommendation at the end is about A alone and can change once B and C are measured.

Every number here is printed by a script in this folder. The logs of the run are in `.cache/backup/logs/` (`q1-idle.log`, `approach-walg.log`, and one `walg-*.log` per backup, restore and failure case), the printed numbers in `.cache/backup/results/`.

## How to rerun

```sh
spikes/backup/run.sh q1      # 1 hour
spikes/backup/run.sh walg    # about 2 hours with the settings below
spikes/backup/run.sh down
```

`SIBILLA_SPIKE_IDLE` (seconds, default 3600) sets the idle window, `SIBILLA_SPIKE_AWAY` (default the same) how long S3 is away, `SIBILLA_SPIKE_ROUNDS` (default 10) the data loss rounds. The run behind this file used `IDLE=3600 AWAY=900 ROUNDS=10`: the idle hours are real hours, the S3 outage lasted 15 minutes and is scaled to an hour below.

S3 is a local Garage (`dxflrs/garage:v2.6.0`) behind an nginx that logs every request with its bytes both ways: every "requests", "up" and "down" number comes from that log. With `SIBILLA_BACKUP_S3_ENDPOINT`, `_ACCESS_KEY`, `_SECRET_KEY` (and optionally `_BUCKET`, `_REGION`) the same scripts run against the S3 provider, without the counts.

The database is the stock `supabase/postgres:17.6.1.136`, started the way the operator starts it, plus only what the pod overlay can add: `-c` arguments, our own `hba_file`, and volumes (data, `/etc/postgresql-custom`, a spool). The app has 20 000 users with password hashes, 90 000 notes with a btree and a GIN index, a role with a password, a pg_cron job every minute and a Vault secret: 88.6 MB by `pg_database_size`.

## Question 1: how quiet is an idle database

Four empty databases idle side by side for one real hour (11:54 to 12:54 UTC on 2026-11-27). Each has pg_cron loaded and a logical slot that a session reads every 10 s, as Realtime does.

| Empty database, 1 hour | WAL written | Segments archived with `archive_timeout=60s` | Raw | zstd -3 | gzip -6 |
|---|---|---|---|---|---|
| pg_cron, no job | 320 bytes | 2 | 32 MiB | 185 KB | 239 KB |
| pg_cron, one job a minute | 147 400 bytes | 58 | 928 MiB | 266 KB | 1.2 MB |

What writes it, from `pg_waldump --stats` over the same hour (`.cache/backup/logs/q1-*-waldump.txt`):

- No job: 3 `Standby` records (running transaction snapshots) and 2 `XLOG` records (checkpoints). Nothing else. Reading the slot every 10 s writes no WAL.
- One job a minute: pg_cron itself. Of the record bytes, 61 % heap (a row in `cron.job_run_details` per run, inserted then updated), 21 % commit records, then btree, standby snapshots and checkpoints. About 2.5 KB per run.

So an empty project is quiet only without cron jobs. One job a minute is enough for `archive_timeout=60s` to close a segment every minute: 58 segments an hour, 16 MiB each on the spool, about 4.6 KB each once compressed, because a young cluster's segments are zeros after the switch point. A recycled segment on an older cluster keeps stale WAL there and would compress worse; we did not measure that.

## Approach A: WAL-G

The shape: `archive_command` copies each finished segment into a spool volume (`cp %p spool/%f.tmp && mv spool/%f.tmp spool/%f`). A sidecar with WAL-G v3.0.10 runs a loop of a few lines (`tools/walg-uploader.sh`) that pushes each spooled file with `wal-g wal-push` and deletes it, and takes base backups with `wal-g backup-push` over a normal connection, reading PGDATA from a read-only mount. Compression zstd, encryption libsodium, `WALG_DELTA_MAX_STEPS=6`. S3 keys and the libsodium key live only in the sidecar's environment; the database container never sees them.

| Measure (100 MB app unless said) | Result |
|---|---|
| First full backup | 13 requests (9 PUT), 9.46 MB up, 4 s. WAL-G reports 104.5 MB read, 9.27 MB stored |
| One updated row | 1 PUT, 153 KB (the segment closed by `archive_timeout`) |
| 1000 inserted rows (about 650 KB of data) | 1 PUT, 119 KB |
| Whole-table update (90 000 rows) | 11 PUT, 16.7 MB |
| Delta backup after those writes | 17 requests, 12.95 MB up, 3 s (every page of `notes` changed, so the delta is nearly a full) |
| Idle hour (only the pg_cron job) | 59 PUT, 217 KB up, 19 KB down |
| Newest commit lost when the server vanishes, 10 rounds | max 40.5 s, mean 22.5 s (4.1 to 40.5) |
| Restore of the 100 MB database to a chosen second | 11 s, 454 requests, 62.9 MB down |
| Sidecar CPU and memory, idle hour | avg 0.3 % CPU, max 20 %; max 30 MiB (1754 samples) |
| Sidecar during the full backup | max 51 % CPU, 68 MiB |
| Sidecar while pushing the whole-table update | max 61 % CPU, avg 9 %; under 5 MiB between pushes |
| Sidecar dead 3 minutes, a commit every second | writes go on; 3 segments (49 MB) wait in the spool; drained within a second of the restart |
| S3 away 15 minutes, a commit every second | writes go on; 15 segments, 241 MB in the spool; `pg_wal` at 208 MB at the end, not growing (archiving never failed); the spool drained 65 s after S3 came back, nothing restarted |
| Turning it on | one Postgres restart: `archive_mode` is a `postmaster` setting; `archive_command` and `archive_timeout` only need a reload |
| Removing old backups, `delete retain FULL 2` from 5 backups | 52 requests (32 GET, 18 HEAD, 2 POST, the deletes are batched), 2 s; 97.3 MB stored down to 30.3 MB |
| Does the restore verify what it read | yes for the base backup (one flipped byte noticed, see below); a missing WAL segment is caught only by Postgres, and only with a target |

Scaled to an hour, the 15 minute outage means about 60 segments and 960 MB of spool per hour with one commit a second, and the same with a single cron job a minute, since each closed segment takes 16 MiB on the spool whatever it holds. Postgres never noticed: `archive_command` is a local `cp`, so it keeps succeeding as long as the spool has room. If the spool fills, `cp` fails, Postgres keeps WAL in `pg_wal` and retries, and the data volume fills next. We did not run that case.

The data loss numbers are what `archive_timeout=60s` promises: what was committed in the segment that was not closed yet is lost. In these rounds the worst was 40.5 s; the theoretical worst is about 60 s plus one push.

## The restore to a second

`tools/walg-restore.sh` runs in a one-shot container, the way an init container would: `wal-g backup-fetch` into an empty volume, `recovery.signal`, ownership for uid 100, every archived WAL segment with `wal-g wal-fetch` into a second volume, and the Vault root key from the bucket. Then the stock image starts on those volumes with `restore_command=cp`, `recovery_target_time` and `recovery_target_action=promote`.

The target was half a second after a commit, in the middle of 51 commits made once a second (31 before, 20 after). The restored cluster had the 31 rows before and none after, `amcheck` (`bt_index_check` with heap check) was clean on all 195 btree indexes, it accepted writes after promotion, its extensions with versions and its roles with password hashes matched the source exactly, `app_reader` logged in over TCP with its old password, and the Vault secret decrypted with the restored root key.

## Restores made to fail

A missing WAL segment (`000000010000000000000056`, between the base backup and the target, deleted from the bucket):

- Restoring to the chosen second fails, and it is Postgres that says so: `FATAL: recovery ended before configured recovery target was reached`.
- Restoring as far as the archive goes, which is what you do after losing a server, does not fail at all: Postgres stops at the hole, promotes, and comes up with 3 of the 51 ticks, without an error.
- `wal-g wal-verify integrity` does see the hole, but calls it `MISSING_UPLOADING` with overall status `WARNING`, not `FAILURE`, even with the next segment already `FOUND`.

One byte flipped in the middle of the encrypted base backup part (`part_001.tar.zst`): `wal-g backup-fetch` notices, `Extraction error in part_001.tar.zst: extractOne: Interpret failed: copy failed: corrupted chunk`, and then retries forever. With `WALG_DOWNLOAD_FILE_RETRIES=1` the log goes on to `retries left: -2` and the pauses double (60 s, 120 s, ...). Our script stops it after 4 minutes. With the default of 15 retries it would keep going for hours.

## What surprised us

- A restore to the end of the archive hides a hole in the WAL. Losing a segment means silently losing everything after it, unless something runs `wal-verify` first and treats its `WARNING` as an error.
- A restore to a second needs a commit after that second in the archive. Without one, Postgres refuses the restore (`recovery ended before configured recovery target was reached`). Our first try failed this way because the `pg_switch_wal()` ran in the same transaction as the last insert.
- `backup-fetch` does not give up on a corrupted object. A restore needs our own timeout.
- The stock image is Alpine and the WAL-G release is a glibc binary, so WAL-G cannot run inside the database container even if we mounted it. `restore_command` has to read WAL that something else fetched: we prefetch it all, including the WAL after the target.
- The Vault root key (`/etc/postgresql-custom/pgsodium_root.key`) is outside PGDATA and WAL-G never sees it. We store it with `wal-g st put`, encrypted with the same key. Without it a restore comes up but the Vault secrets do not decrypt.
- One pg_cron job a minute costs 59 PUTs an hour on an otherwise idle project. With the S3 provider's 0.3 to 1 s per request that is fine; per project it is about 1400 requests a day.
- WAL-G can encrypt with an OpenPGP public key and keep the private key only where restores run (README of v3.0.10). libsodium, which the brief asked for and we used, is a secret key that the sidecar must hold, so a stolen server can decrypt old backups.

## What A would need in the engine

- In the pod overlay: `archive_mode=on`, `archive_command` (the `cp` into the spool), `archive_timeout=60s` as arguments; a spool volume (an `emptyDir` lost with the pod would lose up to the spool's content, so it belongs on the data volume or a PVC of its own); the sidecar with WAL-G and our uploader loop; the S3 keys and the encryption key as a Secret mounted only in the sidecar.
- Our own glue: the uploader loop, the root key upload, a base backup schedule (with deltas), `delete retain` on a schedule, and `wal-verify integrity` with an alert on anything but `OK`.
- A restore job: an init container that fetches the base backup, the WAL and the root key into fresh volumes, with a timeout, then the stock image with the recovery arguments.
- An image of ours for the sidecar (WAL-G is not in the stock image and cannot run there).
- One Postgres restart per project when it is turned on.

## Measured and only read

Measured: everything in the tables above, the restore and its checks, the three failure cases, the `pg_waldump` breakdown.

Read, not measured: that WAL-G supports OpenPGP public-key encryption, what `WALG_DELTA_MAX_STEPS`, `delete retain FULL` and `wal-verify` do, and that WAL-G has a `wal-receive` streaming mode (all from https://github.com/wal-g/wal-g/blob/v3.0.10/docs/PostgreSQL.md and https://github.com/wal-g/wal-g/blob/v3.0.10/docs/README.md). What happens when the spool fills is reasoning, not a run.

## What we would not trust yet

- Request and byte counts on the S3 provider: these are from a local Garage. Latency there (0.3 to 1 s per request) may change the catch-up times and the data loss after a push.
- Compressed segment sizes on an old cluster with recycled segments: our clusters were young.
- The 65 s catch-up after S3 returned: it is mostly how long the AWS SDK inside WAL-G waits before its next try, measured once.
- The delta backup size: we only measured a delta after a whole-table update, which is close to a full. A delta after a few changed rows is not measured.
- The data loss numbers: 10 rounds on one machine, one commit a second.
- Memory and CPU: `docker stats` samples once a second, so short peaks during a push can be missed.

## Recommendation (A alone, provisional)

WAL-G in a sidecar works with the stock image and restores to a second correctly, Vault included, with little glue. Its numbers fit the brief: an idle project with a cron job costs about 60 small PUTs an hour, a changed row about 150 KB, and a server lost costs at most about a minute of commits. Before choosing it we would want three things fixed in our glue: refuse a restore when `wal-verify integrity` is not `OK`, put a timeout on every fetch, and use OpenPGP instead of libsodium so the server holds only a public key. Wait for B and C before deciding.

# Backup spike: findings so far

Task 049. This file covers question 1 (how quiet an idle database is), approach A (WAL-G) and approach B (pgBackRest), points 5 and 6 of the brief. Approach C (streaming with `pg_receivewal`) is not done yet: no script, no numbers. The recommendation at the end compares A and B only and can change once C is measured.

Every number here is printed by a script in this folder. The logs are in `.cache/backup/logs/` (`q1-idle.log`, `approach-walg.log`, `approach-pgbackrest.log`, and one `walg-*.log` or `pgbackrest-*.log` per backup, restore and failure case), the printed numbers in `.cache/backup/results/`.

## How to rerun

```sh
spikes/backup/run.sh q1           # 1 hour
spikes/backup/run.sh walg         # about 2 hours with the settings below
spikes/backup/run.sh pgbackrest   # about 2 hours with the settings below
spikes/backup/run.sh down
```

`SIBILLA_SPIKE_IDLE` (seconds, default 3600) sets the idle window, `SIBILLA_SPIKE_AWAY` (default the same) how long S3 is away, `SIBILLA_SPIKE_ROUNDS` (default 10) the data loss rounds. Both approaches ran with `IDLE=3600 AWAY=900 ROUNDS=10`: the idle hours are real hours, the S3 outage lasted 15 minutes and is scaled to an hour below. All parts share one S3 server, so `run.sh` refuses to start while another one runs.

Which run each number comes from, since they are not all from the same one:

- B: one run with those settings, 2026-11-27 20:57 to 22:36 CET (`approach-pgbackrest.log`). During its idle hour we listed the bucket by hand once: 3 requests (1 GET, 2 HEAD, 2 019 bytes up, 1 806 down) that are subtracted from the idle row below.
- A, the backups, the writes and the failure cases: a short run at 19:00 CET (`IDLE=30 AWAY=30 ROUNDS=1`, `approach-walg.log`), with the same seed and code as B. That run added the delta after ten rows and a `vacuum analyze` after the seed (see below), which changes A's small numbers: one updated row was 152 KB before the vacuum and 17 KB after.
- A, the idle hour, the 15 minute S3 outage, the 10 data loss rounds, the idle CPU, the restore to a second and the retention (all of which depend on how much WAL an idle hour left): the earlier full run with the settings above. The same script printed them, but its logs were overwritten by a later short rerun, so they are not in `.cache` any more. Rerunning `run.sh walg` with those settings would bring them back.

S3 is a local Garage (`dxflrs/garage:v2.6.0`) behind an nginx that logs every request with its bytes both ways: every "requests", "up" and "down" number comes from that log. With `SIBILLA_BACKUP_S3_ENDPOINT`, `_ACCESS_KEY`, `_SECRET_KEY` (and optionally `_BUCKET`, `_REGION`) the same scripts run against a real S3-compatible store, without the counts.

The database is the stock `supabase/postgres:17.6.1.136`, started the way the operator starts it, plus only what the pod overlay can add: `-c` arguments, our own `hba_file`, and volumes (data, `/etc/postgresql-custom`, a spool). The app has 20 000 users with password hashes, 90 000 notes with a btree and a GIN index, a role with a password, a pg_cron job every minute and a Vault secret: 89 MB by `pg_database_size`. After loading it we run `vacuum analyze`, as autovacuum would on a running app: without it the first backup after the load also carries every heap page rewritten for hint bits, and the "ten rows" incremental of B was 6.5 MB instead of 1 MB.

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

## The two shapes

Both use the same shape. `archive_command` copies each finished segment into a spool volume (`cp %p spool/%f.tmp && mv spool/%f.tmp spool/%f`), `archive_timeout=60s`. A sidecar runs a loop of a few lines (`tools/walg-uploader.sh`, `tools/pgbackrest-uploader.sh`) that pushes each spooled file and deletes it, and takes the base backups over a normal TCP connection, reading PGDATA from a read-only mount. The S3 keys and the encryption key live only in the sidecar's environment; the database container never sees them. A restore runs in a one-shot container, as an init container would (`tools/walg-restore.sh`, `tools/pgbackrest-restore.sh`), and the stock image then recovers from what it fetched.

- A: WAL-G v3.0.10, zstd, libsodium, delta base backups (`WALG_DELTA_MAX_STEPS=6`).
- B: pgBackRest 2.60.1, built from the release tarball in a sidecar image of ours (the project ships no binaries). zstd, `repo1-bundle=y`, `repo1-block=y` (block incremental), `repo1-cipher-type=aes-256-cbc`, incremental backups (`--type=incr`).

## A and B side by side

| Measure (100 MB app unless said) | A: WAL-G | B: pgBackRest |
|---|---|---|
| First full backup | 13 requests (9 PUT), 9.49 MB up, 4 s | 50 requests (18 PUT, 29 GET), 11.05 MB up, 0.43 MB down, 6 s |
| Ten updated rows (the WAL) | 1 PUT, 70 KB | 1 PUT and 2 GET, 9 KB |
| Delta or incremental backup after those ten rows | 16 requests, 278 KB up, 188 KB down, 3 s; WAL-G stores 96 KB | 51 requests (15 PUT), 1.01 MB up, 677 KB down, 5 s; pgBackRest stores 34 KB of data |
| One updated row | 1 PUT, 17 KB | 1 PUT and 2 GET, 14 KB |
| 1000 inserted rows (about 650 KB of data) | 1 PUT, 119 KB | 1 PUT and 2 GET, 120 KB |
| Whole-table update (90 000 rows) | 11 PUT, 16.7 MB | 11 PUT and 22 GET, 15.2 MB |
| Delta or incremental after those writes | 17 requests, 12.9 MB up, 4 s | 68 requests, 13.8 MB up, 5 s |
| Idle hour (only the pg_cron job) | 59 PUT, 217 KB up, 19 KB down | 59 PUT and 118 GET, 185 KB up, 81 KB down |
| Newest commit lost when the server vanishes, 10 rounds | max 40.5 s, mean 22.5 s | max 58.6 s, mean 31.0 s (1.9 to 58.6) |
| Restore of the 100 MB database to a chosen second | 11 s, 454 requests, 62.9 MB down | 13 s, 754 requests, 49.6 MB down |
| Sidecar CPU and memory, idle hour | avg 0.3 % CPU, max 20 %; max 30 MiB | avg 0.3 % CPU, max 7.5 %; max 8 MiB |
| Sidecar during the full backup | max 119 % CPU, 99 MiB (2 samples) | max 56 % CPU, 7 MiB (3 samples) |
| Sidecar dead 3 minutes, a commit every second | writes go on; 3 segments (49 MB) in the spool; drained within a second of the restart | the same: 3 segments, 49 MB, drained in 1 s |
| S3 away 15 minutes, a commit every second | writes go on; 15 segments, 241 MB in the spool; `pg_wal` 208 MB; drained 65 s after S3 came back | writes go on; 15 segments, 241 MB in the spool; `pg_wal` 208 MB; 677 failed pushes; drained 2 s after S3 came back |
| Turning it on | one Postgres restart (`archive_mode` is `postmaster`) | the same, and `archive_command` must contain the word `pgbackrest` |
| Removing old backups, keep 2 full of 5 or 6 | `delete retain FULL 2`: 52 requests, 2 s; 97.3 MB down to 30.3 MB | `expire --repo1-retention-full=2`: 153 requests (127 DELETE), 2 s; 103.2 MB down to 32.7 MB, and the WAL older than the oldest kept backup |
| Does the restore verify what it read | yes, and then retries forever (see below) | yes, fails after 2 retries, 16 s |

Scaled to an hour, the 15 minute outage means about 60 segments and 960 MB of spool per hour with one commit a second, for both, since each closed segment takes 16 MiB on the spool whatever it holds. Postgres never noticed: `archive_command` is a local `cp`, so it keeps succeeding as long as the spool has room. If the spool fills, `cp` fails, Postgres keeps WAL in `pg_wal` and retries, and the data volume fills next. We did not run that case.

Each WAL push costs B three requests instead of one: a PUT, and a GET of `archive.info` and of its copy. On an idle project that is about 180 requests an hour instead of 60.

The incremental after ten rows deserves a line. pgBackRest stores 34 KB of changed blocks, but it uploads 1 MB and downloads 677 KB. Most of it is metadata: every backup writes a manifest of all 1051 files twice (`backup.manifest` and `backup.manifest.copy`, 194 KB each for a full here) and reads the previous one, and block incremental reads and writes block maps. We did not break the 1 MB down further: the retention step expired that backup before we looked. So on this database a "changed comma" costs about 1 MB per incremental with pgBackRest and about 280 KB with WAL-G, whose delta stores the changed pages and a smaller metadata file. Both are far below the 10 MB of a full. The WAL of the ten rows is cheap in both; the 70 KB against 9 KB is when the checkpoint fell, not the tool.

## The restore to a second

The same check for both (`check_pitr` in `lib.sh`). The target was half a second after a commit, in the middle of 51 commits made once a second (31 before, 20 after). In both restored clusters the 31 rows before were there and none after, `amcheck` (`bt_index_check` with heap check) was clean on all 195 btree indexes, the cluster accepted writes after promotion, extensions with versions and roles with password hashes matched the source exactly, `app_reader` logged in over TCP with its old password, and the Vault secret decrypted with the restored root key.

The Vault root key (`/etc/postgresql-custom/pgsodium_root.key`) is outside PGDATA, so neither tool sees it. A stores it with `wal-g st put`, encrypted with the same key. pgBackRest has no command to put a file in its repository, so B encrypts it with `openssl enc -aes-256-cbc -pbkdf2` and the repository passphrase and uploads it with `rclone` next to the repository.

For B, `pgbackrest restore` writes the files (172 MB, 3.6 s) and a `restore_command` of our choice; then the script fetches every archived segment with `pgbackrest archive-get` (93 of them), because, as with WAL-G, the pgBackRest binary is glibc and the stock image is Alpine, so it cannot be the `restore_command` inside the database container. `archive-get` checks each segment against the `pg_control` it finds in `pg1-path`, so the restore container points `pg1-path` at the restored data.

## Restores made to fail

A missing WAL segment, between the base backup and the target, deleted from the bucket:

| | A: WAL-G | B: pgBackRest |
|---|---|---|
| Restore to the chosen second | fails, Postgres says `FATAL: recovery ended before configured recovery target was reached` | the same |
| Restore as far as the archive goes | comes up with 0 of the 51 ticks, no error | the same, 0 of 51, no error (in both the hole was the segment where the ticks begin) |
| The tool's own check | `wal-verify integrity`: `MISSING_UPLOADING`, overall `WARNING` | `check`: exit 0, "completed successfully". `verify`: exit 0, `status: ok`, `missing: 0`; only at log level `detail` it prints two WAL ranges, `...01` to `...5B` and `...5D` to `...5E` |
| Fetching the missing segment | | `archive-get`: exit 1, `unable to find 00000001000000000000005C in the archive`, which is what tells Postgres "end of the archive" |

One byte flipped in the middle of a backup object:

| | A: WAL-G | B: pgBackRest |
|---|---|---|
| Object | `part_001.tar.zst` of the full | the largest object of the newest incremental (`pg_data/base/5/16727.pgbi`) |
| Restore | notices (`corrupted chunk`), then retries with a doubling pause, forever with `WALG_DOWNLOAD_FILE_RETRIES=1`; our timeout stops it after 4 minutes | notices and gives up: `ChecksumError ... actual checksum '269c...' does not match expected checksum '9b41...'` `on 2 retries from 463-15694ms`: `pgbackrest restore` stops 16 s after it started |
| The tool's own check | not tried | `verify`: `status: error`, the backup `status: invalid`, `checksum invalid: 1`, but exit code 0 |

## The three gaps WAL-G showed, for pgBackRest

1. A restore to the end of the archive through a missing segment: pgBackRest does not fail either. Postgres stops at the hole, promotes and comes up short with no error, as with WAL-G. Neither `check` (it only pushes a new segment and waits for it) nor `verify` (status `ok`, `missing: 0`) reports the hole; `verify` sees it only as two ranges in a `detail` log line. Our glue would have to read those ranges, or compare the newest segment in the archive with what the restore reached.
2. A corrupted object: it fails fast. Two retries, 16 s, then the restore stops with a checksum error naming the file. `verify` finds it too, but exits 0 with `status: error`, so a script has to read the text, not the exit code.
3. Encryption the server cannot undo: no. pgBackRest has one cipher, `aes-256-cbc`, with a symmetric passphrase (`repo-cipher-type` and `repo-cipher-pass` in the 2.60.1 reference). The info files, encrypted with that passphrase, hold the keys of everything else (`src/info/info.c`). We checked it with a run: with only the sidecar's own settings, `repo-get` decrypted the manifest of the first full backup and `archive-get` decrypted the oldest WAL segment; with a wrong passphrase `info` cannot read anything (`FormatError ... backup.info`), so the sidecar must hold the real one to push at all. A stolen server is a stolen archive: whoever has the sidecar's Secret reads every old backup and every WAL segment. WAL-G can do better with OpenPGP (a public key on the server); pgBackRest cannot.

## What surprised us

- In both, a restore to the end of the archive hides a hole in the WAL. Losing a segment means silently losing everything after it, and neither tool's check says so plainly.
- pgBackRest gives up on a corrupted object in seconds; WAL-G never does. A restore with WAL-G needs our own timeout.
- `pgbackrest verify` exits 0 even when it reports `status: error`. `pgbackrest info` with a wrong passphrase also exits 0 (`status: error (other)`).
- `pgbackrest backup` and `check` refuse an `archive_command` that does not contain the word `pgbackrest` (`archive_command '...' must contain pgbackrest`, `src/command/check/common.c`). Our `cp` into the spool passes only because the spool's path is `/var/lib/postgresql/pgbackrest-spool`.
- pgBackRest's "socket path" is passed to libpq as `host`, so a host name works and the sidecar connects over TCP like WAL-G; no shared socket volume needed.
- pgBackRest refuses to run as root, except `restore`. The sidecar and the restore container run as uid 100, gid 101, the stock image's `postgres`, which is also what lets them read PGDATA.
- pgBackRest catches up after an S3 outage in 2 s; WAL-G took 65 s, which looks like the AWS SDK's own pause between tries.
- pgBackRest's sidecar uses much less memory: 8 MiB at most idle, 7 MiB during a full, against 30 and 99 MiB for WAL-G.
- A freshly loaded table rewrites all its pages the first time it is read (hint bits). Without the `vacuum analyze` after the seed, the first incremental after ten changed rows was 6.5 MB, not 1 MB. On a real project the first backup after a bulk import will carry that too.
- pgBackRest's incremental after ten rows uploads 1 MB for 34 KB of data: the rest is its manifest and block maps.

## What each would need in the engine

Common to both:

- In the pod overlay: `archive_mode=on`, `archive_command` (the `cp` into the spool), `archive_timeout=60s` as arguments; a spool volume (an `emptyDir` lost with the pod would lose up to the spool's content, so it belongs on the data volume or a PVC of its own); the sidecar with our uploader loop; the S3 keys and the encryption key as a Secret mounted only in the sidecar.
- Our own glue: the uploader loop, the root key upload, a backup schedule, retention on a schedule, and a check of WAL continuity with an alert.
- A restore job: an init container that fetches the backup, the WAL and the root key into fresh volumes, with a timeout, then the stock image with the recovery arguments.
- An image of ours for the sidecar (neither tool is in the stock image, and neither glibc binary runs there).
- One Postgres restart per project when it is turned on.

For A in particular: OpenPGP instead of libsodium, a timeout on every fetch, and `wal-verify integrity` with anything but `OK` treated as an error.

For B in particular: building pgBackRest ourselves (sources only, a C build with meson and about ten `-dev` packages, `python3-yaml` included, which the user guide's package list does not name); the spool path with `pgbackrest` in it; `stanza-create` once per cluster; reading `verify`'s text and its `detail` log, not its exit code; and the root key stored by other means.

## Measured and only read

Measured: everything in the tables above, both restores and their checks, the failure cases with the tools' own messages, what the sidecar's settings can decrypt, the `pg_waldump` breakdown of question 1.

Read, not measured: that WAL-G supports OpenPGP public-key encryption, what `WALG_DELTA_MAX_STEPS`, `delete retain FULL` and `wal-verify` do (https://github.com/wal-g/wal-g/blob/v3.0.10/docs/PostgreSQL.md and https://github.com/wal-g/wal-g/blob/v3.0.10/docs/README.md). For pgBackRest, from the 2.60.1 tarball: that `aes-256-cbc` is the only cipher and that the info files hold the keys of the other files (`doc/xml/reference.xml`, `src/info/info.c`), that `repo-block` needs `repo-bundle` and that old files stop being block incremental (`repo-block-age-map`), the default of two job retries 15 s apart (`build/config.yaml`), and the `archive_command` check (`src/command/check/common.c`). The tarball's SHA-256 is pinned as we downloaded it; the project publishes no checksum. What happens when the spool fills is reasoning, not a run, for both.

## What we would not trust yet

- Request and byte counts on a real S3-compatible store: these are from a local Garage. Latency there (0.3 to 1 s per request) costs B more than A, since B makes three requests per segment and many more per backup.
- A's idle, outage, data loss and retention numbers come from a run whose logs are gone (see the top); B's from one run.
- Compressed segment sizes on an old cluster with recycled segments: our clusters were young.
- The catch-up times after S3 returned: measured once each.
- The block incremental numbers on a database with old files: `repo-block-age-map` makes old files stop being block incremental, and all our files were minutes old.
- The data loss numbers: 10 rounds on one machine, one commit a second.
- Memory and CPU: `docker stats` samples once a second, so short peaks during a push can be missed (2 or 3 samples during a full).

## Recommendation (A and B, provisional until C)

Both work in a sidecar with the stock image and restore to a second correctly, Vault included, with about the same glue. Both lose at most about a minute of commits, and neither notices a hole in the WAL by itself. B fails fast on a corrupted object, catches up in seconds and uses a few MiB; A is cheaper per change (one request per segment, 280 KB for a small delta against 1 MB) and needs no build of ours. The deciding point for the brief is encryption: B only has a symmetric passphrase the server must hold, so a stolen server reads every old backup. A with OpenPGP keeps only a public key on the server. So, between these two, A with OpenPGP, plus our own continuity check before every restore and a timeout on every fetch. Measure C before deciding, since `age` would also give public-key encryption.

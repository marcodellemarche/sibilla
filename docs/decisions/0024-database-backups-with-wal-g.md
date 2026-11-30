# 0024: Database backups with WAL-G

Date: 2026-11-27. Status: accepted by Marco.

## Decision

A project's Postgres is backed up continuously to S3 by WAL-G, in a sidecar of the project's database pod, with the stock image unchanged:

- Postgres archives each WAL segment to a spool on persistent storage (`archive_mode=on`, `archive_command` a copy into the spool, `archive_timeout=60s`, all as arguments through the operator's pod overlay). The sidecar pushes the spool to S3. Turning it on restarts Postgres once.
- Base backups are delta backups on a schedule, with retention; a restore goes to any second in the window.
- Everything is encrypted with an OpenPGP public key before it leaves the server. The private key is not on the server, so a stolen server cannot read old backups.
- Our own code covers the three gaps the spike found: a restore is refused unless `wal-g wal-verify integrity` says `OK` (a hole in the WAL otherwise lets Postgres come up short with no error), every fetch has a timeout (WAL-G retries a corrupted object forever), and a hole in the archive is reported as a failure, not a warning.
- The S3 credentials and the key are in the sidecar only. The target is any S3-compatible store.

## Why

The spike (`spikes/backup/FINDINGS.md`, task 049) measured WAL-G and pgBackRest the same way on a 100 MB app database. Both restore to a second exactly, Vault included, and lose at most about a minute of commits when the server vanishes (WAL-G: 22 s on average, 40 s at most over ten rounds). WAL-G is cheaper per change (one request per segment, 280 KB for a small delta against pgBackRest's 1 MB), ships as a binary, and can encrypt with a public key; pgBackRest has only a passphrase the server must hold, so a stolen server reads every old backup. pgBackRest fails faster on a corrupted object and catches up faster after an outage, but a timeout of ours closes the first, and the second costs seconds. Streaming with `pg_receivewal` would lose fewer seconds but means writing most of it ourselves; for a handful of small apps a minute is enough, so it was not tried.

## Consequences

- One image of ours for the sidecar (WAL-G is not in the stock image, and its glibc binary does not run there), pinned like every other.
- Each project restarts its Postgres once when backups are turned on, at creation or at the upgrade that brings them.
- A restore needs the private key, which only the owner holds.
- Not covered by this decision: Storage files (they are on the server's disk) and a whole server rebuilt from nothing. Each is its own task.
- The sidecar image carries our own `sibilla-backup` next to WAL-G: the push loop, the schedule, the status and the restore's steps are Go, on a distroless base with the glibc WAL-G needs. WAL-G's Ubuntu 22.04 build is the one that runs there.
- A project's keys (the operator's Secrets, the function secrets and `/etc/postgresql-custom`) are uploaded next to its WAL whenever they change, encrypted with the same public key, so a restored project answers with the same keys.
- A restore needs pods of the API's own: the engine account may create pods and volumes in project namespaces, held by an admission policy to the backup image and the stock Postgres image, off the host.
- Defaults: a base backup a day, a full a week, a window of 14 days, the platform database dumped daily with the last seven kept.

## Amendment, 2026-11-28: changing the key (task 059)

A base backup records the fingerprint of the key it is encrypted with, in its WAL-G sentinel. When the mounted public key is not the newest base backup's, the sidecar takes a full base backup at once and uploads the project's keys again, so after a key change a restore never needs both private keys. The sidecar acts on its own rather than on an order from the API: there is no new endpoint that writes, a sidecar that was down during the change catches up when it is back, and the server never needs the private key. `install.sh --upgrade` with a new key starts a platform dump and waits for every project, through `sibilla-api admin backup-key wait`. Old backups stay until the retention removes them.

## Update, 2026-11-30: Storage files (task 076)

Storage's files are backed up by a second sidecar of the backup image, in the Storage pod, under `storage/` of the backend's archive path: each content once per key, encrypted with the same public key, and a manifest of the tree at most once a minute when it changed, kept for the same 14 days. A restore writes the files of the newest manifest not after the target onto the new project's Storage volume before the chart is installed. Decision 0028 and `docs/spec/projects.md` have the details.

## Update, 2026-11-30: restore into the same ref, and rebuilding a server (task 078)

`admin restore --into <ref>` restores a project's backend into its own ref when its row is on the install and its namespace is not, keeping its URL, its keys, and everything the platform database holds for it. The restored backend is the project's next generation, with an archive of its own, so a restore never writes into the archive it reads. As the API starts, a project whose row says a stack runs and whose namespace is missing moves to a new status, `awaiting_restore` (`RESTORING`): not `no_backend`, which drops the functions, frees the project's place in `max_projects` and offers an empty backend in the console. Every platform dump also uploads `install.env` next to the dumps, in clear, so a rebuild reads the install's settings from the bucket. `docs/install.md` has the rebuild procedure and `make rebuild-test` runs it on the box; decision 0028 and `docs/spec/projects.md` have the details.

## Update, 2026-11-30: the platform database archived, the prefix kept to one install (task 079)

The platform database is archived the way a project's is, by the same sidecar in its pod, when backups are on, under `<prefix>/platform/archive/<system identifier>`: a database a new install makes has its own identifier, so it never writes over the segments of the one before, and a database restored from an archive goes on in it on a new timeline, whose first base backup the sidecar takes at once. Turning it on restarts the platform database once, at the install or the upgrade that brings it. The daily dump stays as the portable copy. `install.sh --restore-platform` restores the database in place to any second of the archive, recovering beside the data and swapping it in only once the recovery finished. Dumps are kept by age, 14 days and always the newest, and the sidecar's retention never deletes the newest base backup. The install writes its id under the prefix and refuses one holding another install's backups unless given `--backup-take-over`, which a rebuild uses. An install or upgrade without backups ends with a warning line. `docs/spec/projects.md` has the details.

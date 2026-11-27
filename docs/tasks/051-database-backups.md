# 051: Database backups with WAL-G

## Goal

Every project's Postgres on an install is backed up continuously to an S3 bucket, encrypted with a public key, and can be restored to any second of its window into a new project, on the same install or a fresh one, with the same keys, so an app keeps working after the restore with only its address changed.

## Context

Decision 0024 is the design, and `spikes/backup/FINDINGS.md` (task 049) is what it rests on: read both first. The spike's scripts in `spikes/backup/` (`approach-walg.sh`, `tools/walg-uploader.sh`, `tools/walg-restore.sh`, `lib.sh`) did all of this in plain Docker and passed: the archive settings, the spool, the uploader loop, the delta backups, retention, the restore with `recovery.signal`, the checks of a restore (rows before and after the target, `amcheck`, roles and passwords, Vault decrypting with the restored root key). Reuse what they learned; they are not product code.

- WAL-G v3.0.10. The spike used libsodium; the decision is OpenPGP with a public key on the server. The spike only read that WAL-G does this: prove it, and prove the server's own configuration cannot decrypt.
- The three gaps to close in our code: a restore is refused unless `wal-g wal-verify integrity` says `OK` (with a hole in the WAL a restore to the end of the archive comes up short with no error); every fetch has a timeout (a corrupted object is retried forever); a hole in the archive is a failure someone sees, not a warning in a log.
- A project's database is the unmodified `supabase/postgres` image run by the operator, changed only through the pod overlay in `internal/engine/values-project.yaml.tmpl` (arguments, sidecars, init containers, volumes). The spool must be on persistent storage, not an `emptyDir`.
- What makes an app keep working after a restore besides its rows: the project's secrets (`<fullname>-jwt` with the JWT secret and the keys, the Vault root key, the function secrets the platform stores). Back them up with the database, encrypted with the same public key, and restore them into the new project, so the restored project answers with the same keys.
- Projects are created and moved by the engine and the reconciler (`docs/spec/projects.md`, decision 0022): existing projects get backups at the upgrade that brings this, one at a time, each restarting its Postgres once.
- The install takes its settings as options and keeps them in `/var/lib/sibilla/install.env` (`docs/install.md`); `--upgrade` takes none today. A running install (a test server) must be able to turn backups on: decide how (an option `--upgrade` accepts, or a command of its own) and say why.
- The platform database (`sibilla-system`) holds the site deploys and the functions' code. Back it up too, the simple way: a `pg_dump` on a schedule, encrypted with the same key, with the last few kept.
- The real target is the S3 provider (`s3.example.com`): multipart, ranges and listing work, conditional writes are ignored, each request takes 0.3 to 1 s. Every test here uses a local S3 server in a container (the spike used Garage behind a counting proxy). No real account.
- Notes, the first real app to go on Sibilla, uses no Storage, so Storage files are not part of this task.

## Scope

1. The sidecar image of ours (WAL-G pinned by checksum, our uploader and scheduler), built like our other images and in the bundle.
2. The engine: archive settings, spool, sidecar, the Secret with the S3 credentials and the public key mounted only in the sidecar; on for every project when the install has backups configured, off otherwise. Base backups on a schedule (a full, then deltas), retention by age, both with defaults that suit a handful of small apps and say why.
3. The install: the S3 endpoint, bucket, credentials (from files, never on a command line) and the public key; a prefix per install and per project in the bucket so two installs can share one. Turning it on for an existing install.
4. Status: the console's project overview and the API say whether backups are working, when the newest WAL segment and the newest base backup reached S3, and the window a restore can reach. A segment stuck in the spool or a failing push is visible there within minutes.
5. Restore: one command an operator runs on a server (`sibilla-api admin restore ...` through `kubectl exec`, like `test-mail`) that takes a project ref, a time (or "latest") and the private key file, refuses when the WAL is not continuous up to the target, creates a new project, restores the database and the secrets into it, and prints what it did and the new project's address. It works on a fresh install pointed at the same bucket.
6. The platform database dump on a schedule, encrypted, and how to restore it, in `docs/install.md`.
7. Docs: `docs/install.md` (setting it up, the key pair and where the private key lives, restoring), `docs/spec/projects.md`, and decision 0024's consequences if anything differs.

## Out of scope

Storage files. Rebuilding a whole server in one command. Restoring over an existing project in place. A schedule per project. Any change to an upstream image.

## Acceptance criteria

- [ ] An e2e test on the local environment, with a local S3 server: create a project with backups on, write rows once a second, pick a second in the middle, restore it into a new project, and find the rows before it and none after, the same keys (a supabase-js client built with the old project's publishable key reads through the new project's URL), `amcheck` clean, writable.
- [ ] The same restore with a WAL segment removed from the bucket is refused before anything is created, saying which segment is missing. With one object corrupted it fails within the timeout, naming the object.
- [ ] The server's own configuration cannot decrypt a backup (a test reads one object with what the sidecar holds and fails).
- [ ] S3 away for some minutes: the project keeps writing, the status shows the backlog, and it catches up alone.
- [ ] `make upgrade-test` turns backups on during an upgrade and the projects keep working; the upgrade still passes from the bundle of `9a657a1`.
- [ ] The platform database dump runs, is encrypted, and is restorable by the documented steps (a test does it).
- [ ] Unit tests for what is ours (the restore's refusals, the status, the schedule).

## Verification

```sh
make check
make e2e
make upgrade-test
```

All from scratch (`make env-down` first). The local environment and the box are one each on this machine and another agent may need them: run every command that starts either inside `flock /home/dev/sibilla/.cache/env.lock <command>`, and nothing that starts them outside that lock. Run anything that starts Chromium with `env -u LD_LIBRARY_PATH`. Before every build `df -BG /` must show at least 30 GB free; below 15 GB stop and say so. Containers and networks not made by your scripts are not yours (`kind-control-plane`, `cele-*`, `sibilla-backup-net`); never prune Docker.

## Report

What was built, how an existing install turns backups on, the result line of each verification command, the restore and failure cases with what was printed, what you did not do, and anything that surprised you.

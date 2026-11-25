# 049: Continuous database backups, a spike

## Goal

Numbers, not opinions, on three ways to back up a project's Postgres to S3 almost continuously and differentially, each with a point-in-time restore that was really done. They feed a decision; nothing here ships.

What the owner asked for: as continuous as possible, and differential, so that a day with no change uploads nothing and a changed comma uploads little more than a comma. Encrypted before it leaves the server.

## Context

A project's database is the unmodified `supabase/postgres:17.6.1.136` (multi-architecture) that the operator runs as one container, with a data volume nobody else mounts. We may not change the image. We can, through the operator's pod overlay: change the arguments (today `-c config_file=... -c ssl=on ...`), add sidecar containers, init containers, volumes and mounts, and ConfigMaps. See `internal/engine/values-project.yaml.tmpl`.

Verified in that image (2026-11-25): `wal_level = logical`, `max_wal_senders = 10`, `max_replication_slots = 5`, `max_slot_wal_keep_size = 512` MB (a slot that falls further behind is dropped), `archive_mode` off, `pg_receivewal`, `pg_basebackup`, `pg_combinebackup`, `pg_verifybackup` present, neither WAL-G nor pgBackRest nor restic. `pg_hba.conf` has only `all` lines, which do not match physical replication (https://www.postgresql.org/docs/17/auth-pg-hba-conf.html), so a streaming receiver needs an `hba_file` of ours by argument, or the Unix socket. Postgres 17 takes incremental base backups with `summarize_wal` on (https://www.postgresql.org/docs/17/continuous-archiving.html).

Current releases: WAL-G v3.0.10 (binaries for amd64 and aarch64), pgBackRest 2.60.1, restic v0.20.0. Read each tool's own documentation and say where each claim comes from.

The target is S3-compatible (the S3 provider). Found there on 2026-11-25: multipart, ranges and listing work, `If-None-Match` is accepted and ignored, so no design may lean on conditional writes; each request takes 0.3 to 1 s. The credentials are not yours: use a local S3 server in a container, pinned, and take endpoint, bucket and keys from the environment so the planner reruns the same scripts on the S3 provider.

## Scope

Everything in plain Docker, not in the local environment (no `make env-up`), under `spikes/backup/`: one script per approach and one driver, so a person can rerun each. The database container runs the stock image with only what the overlay could give it. Put a schema and data in it that look like a small app (100 MB, some tables with indexes, `auth`-like rows), and one that is empty.

1. **How quiet is an idle database?** WAL bytes per hour of the empty one, with what a real project runs on it (`pg_cron` loaded, a logical slot as Realtime makes it). Say what writes it. Then with `archive_timeout = 60`: how many segments, how big compressed.
2. **A: WAL-G** in a sidecar. `archive_command` copies to a spool volume, the sidecar pushes; `archive_timeout` 60 s; delta base backups; its libsodium encryption. The credentials are in the sidecar only.
3. **B: pgBackRest** in a sidecar, the same way, with block incremental, bundling and its encryption.
4. **C: streaming.** `pg_receivewal` from the stock image in a container of its own (how it gets its connection is part of the answer), the growing `.partial` segment uploaded every 10 s when it changed, and `pg_basebackup --incremental` for base backups. For the upload of what it receives try both restic and the simplest thing that encrypts with a public key only (`age`), so a stolen server cannot read old backups. Say what a small program of ours would have to do that these do not.
5. For each, measured the same way: bytes and requests for the first backup; for an idle hour; for one updated row; for 1000 inserted rows; for a whole-table update; the age of the newest committed row that would survive the server vanishing now (commit a timestamp every second, kill everything, restore, compare; ten times); time and bytes for a restore of the 100 MB database to a given second; memory and CPU of what it adds, idle and busy; what happens to the database when S3 is away for an hour (does the disk fill, does a write fail, does it catch up alone) and when the sidecar dies; whether turning it on needs a restart of Postgres; how old backups are removed and what that costs; whether the restore verifies what it read.
6. **Restore** means: a new container of the stock image on an empty volume, recovery to a second chosen in the middle of the writes, the rows before it there, the ones after it not, `amcheck` clean, the cluster writable, and extensions, roles and passwords as they were.
7. `spikes/backup/FINDINGS.md`: the table, what surprised you, what each would need in the engine, and a recommendation of at most ten lines.

## Out of scope

Storage files, the platform's own database, secrets (the next spike). The engine, the API, the chart. Changing any image. Any real S3 account.

## Acceptance criteria

- [ ] Every number in FINDINGS is printed by a script in `spikes/backup/`, and the log of the run is in `.cache/backup/`.
- [ ] Each approach has a restore the driver runs and checks, and a restore made to fail on purpose (a missing WAL segment, a corrupted object) that is noticed, with what the tool said.
- [ ] `shellcheck` clean, every version pinned, everything the scripts make is removed by `down`.

## Verification

```sh
make check
spikes/backup/run.sh all
spikes/backup/run.sh down
```

Other containers on this machine (`cele-*`, `ctlptl-registry`, `kind-control-plane`, `k3d-sibilla-dev-*`, `sibilla-box`) are not yours, and Docker is never pruned. Name yours `sibilla-backup-*` and bind no port below 20000. Commit as soon as one approach restores, then after each. Logs in `.cache/`, not `/tmp`. Name the files you add, never `git add -A`, short English subjects, no trailers, no push, no `ssh`.

## Report

The table and the recommendation, what was measured and what only read, and what you would not trust yet.

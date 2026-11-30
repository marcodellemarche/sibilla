# 076: Backups of Storage files

## Goal

A project's Storage files are backed up, encrypted, next to its database archive, and a restore brings them back with the database. Step 1 of decision 0028.

## Context

- Decision 0028 (`docs/decisions/0028-backups-beyond-the-database.md`) is the source; decision 0024 and its updates are how the database is backed up today. The code: `internal/backup` (sidecar, OpenPGP key, S3, retention, restore), `cmd/sibilla-backup`, how the sidecar is added to the database pod (`internal/engine/values-project.yaml.tmpl`, `internal/engine/backup.go`), restore (`cmd/sibilla-api/restore.go`), and `docs/spec/projects.md`, "Backups" and "Backups of a backend".
- Storage runs from the operator's chart with the file backend on a volume of its own (check the chart and the template; find where the files and their versions live on disk and how Storage names them).
- A backend has its own archive path (task 068): keep the files under that backend's path.

## Scope

1. A sidecar on the Storage pod, from the `sibilla-backup` image, that only reads the Storage volume (mounted read-only), uploads every file not yet in the bucket, encrypted with the install's public key and content-addressed, and writes a manifest (paths, sizes, digests, time) at least every minute when something changed. It must cope with a file being written while it scans (never upload a half-written file as final).
2. Retention: a file absent from every manifest still kept is deleted from the bucket, with the same retention the database archive has.
3. Status: the backup status the API and console already show for a project gains the files' last manifest time and any error.
4. Restore: `admin restore` (and the restore route) puts the files back from the newest manifest not after the database's target time, into the new backend's Storage volume, before the stack serves. A project restored without files (none in the bucket) still restores.
5. Turning backups on for an existing project adds the sidecar through the normal platform move; projects without Storage files work as before.
6. Tests: unit tests for the scan, the manifest, encryption, retention and restore selection; an e2e step in the backups file that uploads files through the Storage API, waits for a manifest, restores the project and finds the same files with the same content (written, not run).
7. Docs: `docs/spec/projects.md` Backups; decision 0024 gets a short "Update, task 076".

## Out of scope

Restore into the same ref, the platform database, retention by age and the other items of decision 0028's plan (later tasks). Storage writing to S3.

## Verification

Only `make check`. Do not run `make e2e`, env-up, the box or VM suites; the planner runs the slow suites after the merge. Branch `task/076-storage-backups`, small commits, plain imperative subjects, no trailers.

## Report

What was done, where the files sit in the bucket, how a half-written file is handled, what could not be verified without the cluster, `make check` result, anything surprising.

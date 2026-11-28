# 059: Changing the backup key

## Goal

An operator who loses the backup private key, or wants a new one, runs one command with the new public key. From then on everything the server sends to the bucket is encrypted with the new key, and every project gets a fresh full base backup and a fresh copy of its keys right away, so a restore with the new private key never needs anything encrypted with the old one. The platform database's dump does the same.

## Context

- Backups are decision 0024 and task 051: WAL-G in a sidecar of every project's Postgres (`internal/backup`, `cmd/sibilla-backup`, the engine's values in `internal/engine`), OpenPGP with only the public key on the server, a base backup a day (a full one a week, deltas in between), the project's keys uploaded "whenever they change", the platform database dumped nightly. `docs/install.md`, "Backups", says how they are turned on: `install.sh --upgrade` with `--backup-s3-endpoint`, `--backup-s3-bucket`, `--backup-s3-credentials-file` and `--backup-public-key`.
- Nothing says what happens when `--backup-public-key` is a different key. Find out by reading the code (the settings Secret, the project generation in `internal/engine/generation.go`, what the sidecar does when it starts and when its settings change) and say it in the report. The likely gaps: the WAL and the deltas after the change are encrypted with the new key but the base backup they need is not; the keys copy is uploaded only when the keys change, so it stays encrypted with the old key; the nightly platform dump waits for the night.
- `sibilla-api admin restore` (`docs/install.md`, "Restoring a project") takes the private key and restores a project into a new ref; it refuses a hole in the WAL before it creates anything. It must keep working for a backup chain made entirely after the change.
- Task 058 just made upgrades move projects one at a time, each serving again before the next (`internal/engine/serving.go`, the reconciler). A key change moves every project's Postgres once; it must follow the same pace.
- Old backups encrypted with the old key stay in the bucket: they are unreadable without that key, so they are not a risk, only space. Removing them is out of scope.

## Scope

1. Changing the key is `install.sh --upgrade` with the same four backup options and the new public key file. The install notices the key changed (compare fingerprints), says so, and after the projects moved it starts, for each project, a full base backup and an upload of its keys with the new key, and a platform dump. It waits for each to finish (bounded) and prints, per project, the name of the new base backup, or names the projects where it did not finish. A same-key run starts none of this.
2. Whatever the sidecar or the API needs to do that: an API admin command, a sidecar action on start when the key fingerprint differs from the one its last base backup was made with, or another way. Choose and say why. Keep the private key never on the server.
3. `GET /platform/projects/{ref}/backups` and the console's Backups card show which key (fingerprint, shortened) the latest base backup is encrypted with, so an operator can see the change took.
4. A test on the local environment or the box (pick the cheaper one that has the S3 server: `scripts/dev-s3.sh`): backups on with key A, data written, key changed to key B, then a restore with only key B's private key to `latest` brings back every row, including rows written before the change; and a restore attempted with key A's private key on the new chain fails clearly. `make check` covers any unit logic.
5. Docs: `docs/install.md` "Backups" gets "Changing the key" (when, the command, what happens, that old backups stay unreadable in the bucket, and to test the new private key's copy before relying on it), decision 0024 a short amendment, `docs/spec/` for the API field.

## Out of scope

- Deleting old backups from the bucket.
- Passphrase-protected private keys.
- Any change to how often backups run.

## Acceptance criteria

- [ ] A key change prints the new base backup of every project, and a second run with the same key does nothing new.
- [ ] A restore with only the new private key brings back rows from before and after the change.
- [ ] The Backups card and the API show the key of the latest base backup.
- [ ] `make check` passes; the new test passes from scratch; `make upgrade-test` still passes.

## Verification

From scratch. The box and the local environment are one each on this machine: run every command that starts them inside `flock <repo>/.cache/env.lock <command>` (the lock is in the main checkout's `.cache/`), never a wait loop on `pgrep` inside the lock.

```sh
make check
flock <repo>/.cache/env.lock <the new test>
flock <repo>/.cache/env.lock make upgrade-test
```

## Report

What happens today on a key change (from the code, and from a run if you made one); what was done and why that way; the test results and durations; anything surprising.

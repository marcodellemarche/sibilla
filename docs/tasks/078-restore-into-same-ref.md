# 078: Restore into the same ref, and rebuilding a server

## Goal

A project's backend can be restored into its own ref, so everything the platform keeps for that ref (site, app, functions, domains, auth settings, mail) lines up with its data again; and a whole server can be rebuilt from the bucket and the private key by a written, tested procedure. Step 2 of decision 0028.

## Context

- Decision 0028 is the source. The audit behind it found: `admin restore` always makes a new ref (`cmd/sibilla-api/restore.go`, `newRef`) and resets auth to defaults; a platform dump restored on a new server brings back project rows as healthy with no Helm release, so settings and moves fail with `ErrNotDeployed` (`internal/engine/engine.go`) and `install.sh --upgrade` would wait on them; a fresh install with the same prefix keeps only the newest 7 dumps of that prefix; certificates are all reissued at once on a rebuild.
- Restore today: `docs/install.md` (restore and the platform dump), `docs/spec/projects.md` (Backups, restore), `internal/backup/restore.go`, `internal/engine/restore.go`, task 076's file restore.
- The box (`make box-e2e`, `scripts/box*.sh`) installs a real bundle on a throwaway machine; the upgrade test (`make upgrade-test`) is an example of a scripted scenario on it.

## Scope

1. `admin restore --into <ref>` (and the API route if restore has one): for a project whose row exists and whose stack is absent (no namespace), rebuild the backend from that ref's archive (database, keys, Storage files) to a target time, keeping the ref, the keys, the site, app, functions, domains, auth settings and mail. Refuse a ref that has a running stack, and a ref whose archive is missing, with clear messages.
2. After a platform dump is restored on a new install, the rows whose stack is absent are marked in a status that says so (reuse `no_backend` if it fits, or a new one; say which and why), so the reconciler, moves and `install.sh --upgrade` do not wait on them, and the console shows them as waiting for a restore.
3. A rebuild procedure in `docs/install.md`: install with the same domain and backup options, restore the platform dump, restore each project into its own ref, the order, the commands, how long each step takes, and the certificate limit (bring a wildcard certificate, or wait). Store `install.env` next to the dumps when a dump is taken (it holds no secret) so the procedure can read the settings from the bucket.
4. A scripted rebuild test on the box (`make rebuild-test` or similar): install, create a project with a site, a function, a Storage file, a custom domain and data, back up, wipe the box, rebuild from the bucket and the private key, and check every piece is back on the same ref with the same keys. Write it; do not run it.
5. Docs: `docs/spec/projects.md`, `docs/install.md`, decision 0024 "Update, task 078".

## Out of scope

The platform database's continuous archive, retention by age, the prefix check and the install warning (step 3 of the plan).

## Verification

Only `make check`. Never run `make e2e`, env-up, the box or VM suites. Branch `task/078-restore-into-same-ref`, small commits, plain imperative subjects, no trailers.

## Report

What was done, the commands of the rebuild procedure, what the rebuild test checks, what could not be verified without running it, `make check` result.

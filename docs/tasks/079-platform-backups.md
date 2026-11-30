# 079: The platform database archived continuously, and the rest of decision 0028

## Goal

The platform database loses at most a minute like a project's, backups are kept by age, an install refuses another install's prefix, an install without backups says so, and the certificate burst of a rebuild is documented. Step 3 of decision 0028.

## Context

- Decision 0028 and decision 0024 (with updates up to task 078) are the source. The platform database is `sibilla-db` in `deploy/platform.yaml`; its daily dump is `internal/backup/platformdump.go` and `deploy/backup.yaml`. A project's WAL-G sidecar and its archive layout are `internal/backup/sidecar.go` and the project template. Retention today: dumps by count (`dumpsToDelete`), project archives by the sidecar's own rules. Task 078 put `install.env` next to the dumps and wrote the rebuild procedure in `docs/install.md`.

## Scope

1. `sibilla-db` gets the same WAL-G archiving as a project (sidecar, spool, `archive_timeout`, key copy if relevant), under `<prefix>/platform/archive/`; the daily dump stays. Turning it on happens through `install.sh` and `install.sh --upgrade` (one restart of `sibilla-db`, said in the output). A restore of the platform database to a point in time is documented and, where `install.md` today restores the dump, the procedure offers both.
2. Retention by age for the platform dumps and archive (keep 14 days, and always the newest base backup), replacing the count.
3. The prefix check: `install.sh` records an install id in the bucket under the prefix; an install that finds another id there refuses, unless `--backup-take-over` is given (the rebuild procedure uses it).
4. An install or upgrade without backup options ends with one warning line; the console's settings page shows backups as off.
5. The certificate burst: already written in task 078's procedure; check it and link it from the install's backup section.
6. Tests: unit tests for retention and the prefix check; the platform archive covered in `scripts/rebuild-test.sh` (restore the platform to the archive's latest instead of the dump) and in the upgrade test where it fits. Written, not run.
7. Docs: `docs/install.md`, `docs/spec/projects.md` where it describes platform backups, decision 0024 "Update, task 079", decision 0028's plan.

## Out of scope

Anything else. Do not change the projects' own archive layout.

## Verification

Only `make check`. Never run `make e2e`, env-up, the box, upgrade or rebuild tests: another run holds the environment. Branch `task/079-platform-backups`, small commits, plain imperative subjects, no trailers.

## Report

What was done, the restart it causes on an upgrade, what could not be verified, `make check` result.

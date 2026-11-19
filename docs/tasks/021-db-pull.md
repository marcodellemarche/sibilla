# 021: `db pull` against a linked project

## Goal

`supabase db pull --remote` on a linked project writes a migration file with the project's schema and records it in the project's migration history, with only a platform token. The end-to-end suite proves it.

## Context

- Read `AGENTS.md`, `docs/testing.md`, `docs/spec/projects.md`, `docs/decisions/0013-database-router.md`, and the e2e CLI tests in `e2e/test/cli.test.ts`.
- CLI 3.2.0 (`e2e/node_modules/supabase`), `db pull --help`: migration mode compares `supabase/migrations` with the database `--remote` selects, writes the difference as migration files and records them in that database's history (a hosted database asks for confirmation, `--yes` in a non-interactive run). `--diff-engine` is `migra` or `pg-delta`; the help speaks of a "bundled pg-delta". The permissions it lists, with `--remote` and no password: `database_write`, `projects_read`, `database_pooling_config_read`, optional `database_network_bans_read` and `_write`, optional `project_admin_read`. So it probably calls `cli/login-role` and some routes we do not serve yet; find out which with the CLI's debug output and the platform API's logs, not by guessing.
- Whether a diff engine runs a Docker container, which image and tag it pins, and whether that image is reachable from the e2e host and CI, is not known. Read it in the CLI and say it in the report. Any image the suite needs must be pinned in `deploy/versions.env` and preloaded like the others, never pulled with a moving tag.
- `cli/login-role` refuses `read_only: true` with 400 (`docs/spec/projects.md`), because a role that is a member of `postgres` cannot be made read only by a session default. If `db pull` sends `read_only: true`, implement a real read-only role (not a member of `postgres`; for example a member of `pg_read_all_data`, with whatever the diff needs) and prove a write with it fails; if it sends `false`, leave the route as it is.
- An optional route the CLI can live without (network bans, `project_admin_read`) does not need serving: say what the CLI does when it gets 404, and serve it only if `db pull` fails without it.

## Scope

1. Whatever the platform must serve for `db pull --remote` to exit 0 on a linked project, with unit tests in `cmd/sibilla-api` for any new route.
2. A new e2e test `the CLI pulls the linked project's schema`: after the push test, in a fresh temporary copy of `e2e/supabase` with the migrations removed, `db pull --remote --yes` exits 0, writes one migration file that creates the `notes` table, and the project's migration history then lists that file's version.
3. Any image a diff engine needs, pinned and preloaded in the local environment and CI.
4. `docs/testing.md` (the new test) and `docs/spec/projects.md` (any new route).

## Out of scope

- `db pull --declarative`, `db dump`, `db diff`, the local stack.
- The console, TLS on 443.

## Acceptance criteria

- [ ] `make e2e` passes from no environment and on a running one with the new test.
- [ ] Prove the pull test can fail: one run where the pulled file is checked for a table that does not exist fails; report the output.
- [ ] `make check`, `make check-selftest`, `make platform-smoke`, `make engine-test`, `make env-smoke` pass; `git status --porcelain` is empty; `make env-down` leaves nothing behind.

## Verification

```sh
make check
make env-down; make env-up
make env-smoke
make e2e
make e2e
make env-status
make platform-smoke
make engine-test
make check-selftest
make env-down
git status --porcelain
```

Commit as soon as `make e2e` passes once with the new test. Before you stop, run `make env-down`. Never prune Docker globally (`docker builder prune`, `docker system prune`) or remove images you did not pull or build in this task. If `db pull` needs something we cannot provide without changing the CLI or an upstream image, stop and say so in the report.

## Report

In your final message: the output of both `make e2e` runs, every Management API request `db pull` made and what it got, the `read_only` value it sent, the diff engine and any image it ran, the failing-test proof, anything in this brief that was wrong, and anything surprising. Commit your work on the current branch with a short English subject. Do not push.

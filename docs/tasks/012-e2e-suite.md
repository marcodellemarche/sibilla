# 012: The end-to-end suite with real clients

## Goal

`make e2e` runs a suite that drives a real project in the local environment with the clients our users will use: the `supabase` command-line tool (CLI) applies the schema, supabase-js signs users in through a magic link caught by Mailpit, then exercises REST with row-level security, storage and realtime. Each test says what it checked and, on failure, shows the response that broke it. `make check` also typechecks the suite.

## Context

- Read `AGENTS.md`, `docs/testing.md` (the `make check` and local environment sections), `docs/decisions/0009-platform-api-in-go.md`, and `spikes/engine/FINDINGS.md` part 2, which ran the same supabase-js checks once by hand. `spikes/engine/clients.mjs` is a working reference for the supabase-js calls and `spikes/engine/migration.yaml` for the schema (table with `owner uuid not null default auth.uid()`, policies, a bucket, the `supabase_realtime` publication). Do not import or change anything under `spikes/`.
- The local environment (task 011): `make env-up` is idempotent; `make env-project-create NAME=<name>` creates a project, waits until it is ready and writes `.cache/local-env/project-<name>.env` with `PROJECT_URL`, `PUBLISHABLE_KEY`, `SECRET_KEY`, `JWT_SECRET` and `DB_PASSWORD`; `make env-project-delete NAME=<name>` removes it. The project answers on `http://<name>.sibilla.localhost:18000` through the ingress. Mailpit's API is `http://mail.sibilla.localhost:18000/api/v1`. Auth sends real mail (`GOTRUE_MAILER_AUTOCONFIRM=false`); `scripts/env-smoke.sh` shows a working magic-link flow with curl, including `create_user: true` on `/auth/v1/otp`.
- Port 5432 is not exposed from the cluster. The CLI reaches the project's Postgres through a `kubectl port-forward` to the project's Postgres service that the test fixture starts and stops (`KUBECONFIG=.cache/local-env/kubeconfig`). A port-forward is bound to one pod; nothing in this suite restarts Postgres.
- Verified versions: supabase-js `2.119.0` (task 007), the CLI `3.2.0` (task 001; the npm package `supabase` installs the binary). Node 24 runs TypeScript files directly by stripping types.
- Realtime on a fresh project sometimes drops the first change for a few seconds (task 007). `docs/testing.md` forbids retries that hide a flaky test, so wait for Realtime to be ready in the fixture (subscribe, insert probe rows until one arrives, with a deadline and a clear failure), then run the real realtime test once.
- `make check` (task 010) runs every step even after a failure and ends with one `PASS` or `FAIL` line per step; `scripts/check-selftest.sh` proves each step can fail.

## Scope

1. `e2e/`: a Node package with exact pinned dependencies and a committed `package-lock.json`: `@supabase/supabase-js`, `supabase` (the CLI), `typescript`, `@types/node`. Tests in TypeScript with the built-in `node:test` runner, no other test framework.
2. `e2e/supabase/migrations/`: the schema the suite needs, in CLI migration format: a `notes` table with row-level security keyed on `auth.uid()`, a private bucket with policies so a user reads and writes only objects under its own user id, `notes` in the `supabase_realtime` publication.
3. A fixture that creates one project per run with a unique name through `make env-project-create`, reads its keys file, starts the Postgres port-forward, and at the end stops the forward and deletes the project, also when a test fails or the run is interrupted. Setting `SIBILLA_E2E_KEEP=1` keeps the project and prints its name.
4. Tests, each with a name that says what it proves:

| Area | What it proves |
|---|---|
| CLI | `supabase db push --db-url ...` applies the migrations; a second push reports nothing to apply; `supabase migration list --db-url ...` lists them as applied |
| Auth | two new users sign up with a magic link: the mail arrives in Mailpit for each recipient, its link (or token) gives a session in supabase-js, `auth.getUser()` returns that address |
| REST with row-level security | each user inserts a note and reads back only its own; a client with only the publishable key reads none |
| Storage | a user uploads a file under its own prefix and downloads the same bytes; the other user cannot download it |
| Realtime | a user subscribed to `postgres_changes` on `notes` receives its own insert; the other user's subscription does not receive it |

5. `Makefile`: target `e2e` runs `env-up`, installs the suite's dependencies when needed, and runs the suite. A new `make check` step `e2e typecheck` runs `tsc --noEmit` over `e2e/`, installing the dependencies from the lockfile into `e2e/node_modules` when missing. Add a self-test case to `scripts/check-selftest.sh`: a type error in a test file must fail `e2e typecheck` and name the file.
6. Update `docs/testing.md`: the end-to-end section (what runs, how long, how to keep the project, how to read a failure) and the new `make check` step. The "Planned" rows for `make e2e` move to "Today".

## Out of scope

- The platform API, the Management API routes, `supabase link` and other CLI commands that need them. They come with milestone 1.
- Two projects per run, upgrades, the console, Studio, functions.
- CI.
- Changes to `scripts/env.sh`, `deploy/` or `spikes/`. If the environment is missing something the suite needs, stop and say so in your final message.

## Acceptance criteria

- [ ] `make e2e` passes on a running environment and on a machine where the environment is not up yet (it brings it up).
- [ ] Every test in the table exists and passes; the run prints one line per test with its name.
- [ ] Each test can fail. Prove it once by hand and report the output: with the `notes` select policy removed from the migration, the REST test fails with a message that says a user saw another user's note. Do not commit that change.
- [ ] After a run, pass or fail, no project namespace created by the suite is left (`make env-status` lists none) and no port-forward process is left.
- [ ] `make check` passes and includes `PASS e2e typecheck`; `make check-selftest` passes, including the new case.
- [ ] Dependencies are pinned to exact versions; `node_modules` is not committed; `git status --porcelain` is empty after `make e2e` and `make check`.
- [ ] `docs/testing.md` updated as in scope item 6.

## Verification

```sh
make env-down; make e2e          # from no environment
make e2e                          # again on the running environment
make env-status                   # no project left from the suite
pgrep -af port-forward            # nothing from the suite
make check
make check-selftest
git status --porcelain
make env-down
```

The first `make e2e` takes about 15 minutes, most of it `env-up` and the project becoming ready. Commit as soon as the suite has run end to end once, even with a failing test, then keep improving with further commits. Do not explore by hand in a kept project when rerunning a test answers the question. Before you stop, run `make env-down`.

## Report

In your final message: the output of both `make e2e` runs, the output of the deliberate RLS break, the versions you pinned, how the fixture waits for Realtime, and anything surprising. Commit your work on the current branch with a short English subject. Do not push.

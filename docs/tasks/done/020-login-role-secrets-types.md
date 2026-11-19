# 020: `cli/login-role`, `secrets` and `gen types` through the platform

## Goal

With only a platform token, the official CLI pushes migrations to a linked project with no database password, sets and lists the project's secrets, and generates TypeScript types. The end-to-end suite stops reading the database password from the project's Kubernetes secret.

## Context

- Read `AGENTS.md`, `docs/testing.md`, `docs/spec/projects.md`, `docs/decisions/0012-api-cluster-permissions.md`, `docs/decisions/0013-database-router.md`, `docs/research/spike-1-cli.md`, and `spikes/cli-profile/FINDINGS.md` parts 2 and 4, with the spike stub's handlers for these routes in `spikes/cli-profile/stub/main.go`.
- `db push` calls `POST /v1/projects/{ref}/cli/login-role` only when it has no password (`SUPABASE_DB_PASSWORD` or `--password` skips the call). The answer is 201 with `role`, `password` and `ttl_seconds`, all required. The CLI then logs in as that role through `db.<ref>.<domain>:5432` and switches to `postgres`, so the role must exist, log in, and be a member of `postgres`. Check the request body the CLI sends (the v1 OpenAPI spec names a `read_only` field) and handle what it sends.
- `secrets set` sends `POST /v1/projects/{ref}/secrets` with `[{name, value}]` and wants 201; `secrets list` sends `GET .../secrets` and wants `[{name, value, updated_at?}]` where `value` is a digest, never the value. Names starting with `SUPABASE_` are refused by the CLI and must be refused by the server too. `secrets unset` sends `DELETE .../secrets` with a list of names.
- `gen types typescript --linked` reads the database itself only when `link` recorded the PostgREST version, which needs the tenant probes on 443 that do not work here. Otherwise it prints the `types` field of `GET /v1/projects/{ref}/types/typescript` (a JSON object, not plain text). Every project runs the stock postgres-meta service (`meta` in the chart), which generates TypeScript types upstream; how to call it inside the cluster (service name, path, query parameters such as the schemas, any header it requires) is to be read in the pinned chart and the pinned postgres-meta image, and linked in the report.
- The API runs in `sibilla-system`, reads a project's secrets with its ServiceAccount (decision 0012), and can reach a project's Services inside the cluster. The project's `postgres` password is in `<ref>-supabase-project-postgres-auth`.
- Today `e2e/src/project.ts` and `scripts/env.sh` read the database password from that secret with the admin kubeconfig, as a development-only step, and the CLI tests pass it in `SUPABASE_DB_PASSWORD`.

## Scope

1. `POST /v1/projects/{ref}/cli/login-role`: the API connects to the project's Postgres inside the cluster as `postgres`, creates a role with a generated name and password that can log in, expires (`VALID UNTIL`) after the TTL it answers, and is a member of `postgres`, and answers 201. Expired roles the API created are dropped (on the next call for that project or by the reconciler, your choice, said in the spec). Only members of the project's organization may call it; each call goes in the audit log without the password.
2. `GET`, `POST`, `DELETE /v1/projects/{ref}/secrets`: stored in one Kubernetes Secret in the project's namespace, created by the API on first write (this is where a future Edge Runtime reads them as environment). `GET` answers names with a SHA-256 digest of the value. `SUPABASE_`-prefixed and malformed names get 400. Each write goes in the audit log with names only.
3. `GET /v1/projects/{ref}/types/typescript`: forwards to the project's postgres-meta and answers `{"types": "..."}`; an error from meta becomes a JSON error, not a 200.
4. Unit tests for each route in `cmd/sibilla-api` (authorization, the 400 cases, the answer shapes), with fakes where the cluster or the project's database would be.
5. The e2e suite: `db push` and `migration list` on the linked project with no password anywhere (remove the password from the fixture, the keys file and `scripts/env.sh`); new tests `the CLI sets, lists and unsets secrets` (the list shows the names and a digest, never the value) and `the CLI generates types for the linked project` (the output has the table from `e2e/supabase/migrations/`). `make platform-smoke` checks that a login role cannot be minted with another organization's token.
6. `docs/spec/projects.md`: the three routes, where secrets live, how login roles expire. `docs/testing.md`: the new tests. If giving the API superuser access to every project's database changes decision 0012's reasoning, add a short section to it.

## Out of scope

- `db pull`, `functions deploy`, the Edge Runtime reading the secrets, rotating the project's `postgres` password.
- The console, TLS on 443, the tenant probes.

## Acceptance criteria

- [ ] `make e2e` passes from no environment and on a running one with the new tests, and `grep -rn "postgres-auth\|DB_PASSWORD\|SUPABASE_DB_PASSWORD" e2e scripts` finds nothing.
- [ ] Prove the push uses the login role: one run where the route answers a role that does not exist makes the push test fail; report the output.
- [ ] After `make e2e`, the project's database has no login role left that is past its expiry (show the query and its output from a kept project, `SIBILLA_E2E_KEEP=1`).
- [ ] No secret value appears in the API's logs or in the audit log (show the check).
- [ ] `make check`, `make check-selftest`, `make platform-smoke`, `make engine-test` and `make env-smoke` pass; `git status --porcelain` is empty; `make env-down` leaves nothing behind.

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

Commit as soon as `make e2e` passes once with the new routes. Before you stop, run `make env-down`. The host disk is above 90% full: never prune Docker globally (`docker builder prune`, `docker system prune`, removing images you did not build in this task); if the cluster cannot start pods for lack of space, stop and say so in the report.

## Report

In your final message: the output of both `make e2e` runs, the request body the CLI sends to `cli/login-role`, how you call postgres-meta (with links to what you read), the failing-push proof, the expired-role query, the log check, anything in this brief that was wrong, and anything surprising. Commit your work on the current branch with a short English subject. Do not push.

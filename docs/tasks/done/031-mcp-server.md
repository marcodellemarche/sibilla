# 031: The official MCP server against our API

## Goal

The official Supabase Model Context Protocol (MCP) server, pinned and unmodified, started in stdio mode with `--api-url` pointing at our platform API, lists our projects and, scoped to one project, inspects its tables, runs SQL, applies and lists migrations, reads its publishable keys and types, and lists and reads its functions. The e2e suite proves it through an MCP client.

## Context

- Read `AGENTS.md`, `docs/testing.md`, `docs/spec/projects.md`, `docs/spec/functions.md`, decisions 0002 (the Management API is the product), 0009, 0010, 0013, and the `cli/login-role` route in `cmd/sibilla-api/` (how the API reaches a project's database as `supabase_admin` today, decision 0013 and `docs/spec/projects.md`).
- The server is the npm package `@supabase/mcp-server-supabase`, latest `0.19.0` on 2026-11-21 (https://www.npmjs.com/package/@supabase/mcp-server-supabase, source https://github.com/supabase/mcp, Apache-2.0). Its source ships in the package's source maps: `npm pack @supabase/mcp-server-supabase@0.19.0` in an empty directory, then read `sourcesContent` of `dist/chunk-*.js.map` (`src/server.ts`, `src/tools/*.ts`, `src/platform/api-platform.ts`). The planner read them; facts below are from 0.19.0 and must be rechecked if you pin another version.
- Command line (`dist/cli.js`): stdio by default, `--access-token` or `SUPABASE_ACCESS_TOKEN`, `--api-url`, `--project-ref`, `--read-only`, `--features`. `--http` needs `--secret-url-template` with a custom `--api-url`: out of scope, stdio only.
- Feature groups: `docs` (calls supabase.com, never ours), `account` (only without `--project-ref`: `list_organizations`, `get_organization`, `list_projects`, `get_project`, `get_cost`, `confirm_cost`, `create_project`, `pause_project`, `restore_project`), `database` (`list_tables`, `list_extensions`, `list_migrations`, `apply_migration`, `execute_sql`), `debugging` (`get_logs`, `get_advisors`), `development` (`get_project_url`, `get_publishable_keys`, `generate_typescript_types`), `functions` (`list_edge_functions`, `get_edge_function`, `deploy_edge_function`), `branching`, `storage`, `notebooks`, `feedback`.
- Routes the in-scope tools call, from `src/platform/api-platform.ts`: `POST /v1/projects/{ref}/database/query` with `{query, parameters, read_only}` (also behind `list_tables` and `list_extensions`), `GET` and `POST /v1/projects/{ref}/database/migrations` (`{name, query}`), `GET /v1/projects/{ref}/api-keys?reveal=false` then `GET /v1/projects/{ref}/api-keys/legacy`, `GET /v1/projects/{ref}/types/typescript`, the functions routes including `GET /v1/projects/{ref}/functions/{slug}/body`, `GET /v1/organizations`, `GET /v1/organizations/{slug}`, `GET /v1/projects`, `GET /v1/projects/{ref}`, and `GET /v1/profile` (it reads only the `X-Gotrue-Id` header, with a 5 second timeout). Build the exact tool-to-route table yourself from the source and put it in `docs/research/mcp-server.md` with the links, before writing routes.
- Routes we already serve: `cmd/sibilla-api/server.go`. Missing for this scope, as far as the planner saw: `database/query`, `database/migrations`, `api-keys/legacy`, `functions/{slug}/body`, `organizations/{slug}`, `profile`. Read the request and answer shapes from the package's types (`dist/*.d.ts` or the openapi types in the source) and from what the tools do with the answer, not from memory.
- `get_project_url` builds `https://<ref>.<domain>` where the domain is `supabase.co` for `api.supabase.com`, `supabase.green` for `api.supabase.green`, and `supabase.red` for any other API URL (`getProjectUrl` in `api-platform.ts`). With our API it returns a wrong URL, and we cannot change it without modifying upstream. Do not work around it: document it in the spec as a known limit and say it in the report.
- The CLI's migration history lives in `supabase_migrations.schema_migrations` (what `db push` writes, task 012 and the e2e suite). `apply_migration` and `list_migrations` must use the same table, so a migration applied through MCP shows in `supabase migration list` and the other way round.
- This host is arm64 with 2 cores and 11 GB; `make e2e` passes on it. CI runs `make check` and `make e2e` on amd64.

## Scope

- `docs/research/mcp-server.md`: the pinned version, how it was read, the tool-to-route table for the in-scope groups, the request and answer shapes we implement, and what is out.
- The routes above, under the same token checks and organization scoping as the other `/v1` routes, audited like the other writes (a query is audited with the project and the fact that SQL ran, never the SQL text or its results). One item per route group follows.
- Route `database/query`: runs the SQL in the project's database through the same path the API already uses to reach it. Decide which database role it runs as (the hosted platform's tool runs with full privileges on the project; `postgres` is what a project owner gets), write the choice and why in `docs/spec/database.md` (new) or `docs/spec/projects.md`. `read_only: true` runs in a read-only transaction, and a write inside it fails. `parameters` are bound, never interpolated. A bounded statement timeout and a bounded answer size, both stated in the spec. Errors come back as the upstream answer shape the tool expects, so the model sees the Postgres message.
- Route `database/migrations`: `GET` lists `supabase_migrations.schema_migrations`; `POST` applies `{name, query}` in one transaction and records it with a version the way the hosted platform does (read the shape the tool expects).
- `api-keys/legacy`, `functions/{slug}/body`, `organizations/{slug}`, `profile`: the minimum the in-scope tools need, matching the upstream answer shape.
- `MCP_SERVER_VERSION` pinned in `deploy/versions.env` (or the e2e `package.json` pin, with a test that keeps them equal if both exist), and a `make mcp` or documented command that starts the pinned server against the local environment with a platform token, for a person to try with their own MCP client.
- Unit tests for every new route: scoping (another organization's project is 404), read-only refusal of a write, parameter binding, the answer shapes, the audit rows.
- e2e, `e2e/test/mcp.test.ts`, with an MCP client library (pinned, the official one) that spawns the pinned server over stdio with `--api-url`, our self-signed CA trusted the way the CLI tests do it (`NODE_EXTRA_CA_CERTS`), and a platform token, in two runs (the next two items).
- e2e unscoped, `account` only: `list_projects` contains the suite's project, `get_project` returns it, `list_organizations` and `get_organization` answer;
- e2e scoped with `--project-ref`, features `database,development,functions`: `apply_migration` creates a table, `list_tables` shows it, `list_migrations` shows the migration and `supabase migration list` through the CLI shows it too, `execute_sql` reads a row back, `execute_sql` with `--read-only` refuses an insert, `get_publishable_keys` returns the project's publishable key, `generate_typescript_types` contains the new table, `list_edge_functions` and `get_edge_function` show a function the suite deployed.
- `docs/spec/` for the new routes and the known limits (`get_project_url`, the groups we do not serve), `docs/testing.md` for the new test.

## Out of scope

- The `docs`, `debugging`, `branching`, `storage`, `notebooks` and `feedback` groups, `deploy_edge_function` through MCP, `create_project`, `pause_project`, `restore_project`, `get_cost`, `confirm_cost`.
- The server's `--http` mode and hosting an MCP endpoint ourselves.
- Any change to the upstream package. If a tool cannot work against our API without one, say so in the report.
- `docs/vision.md`, `docs/roadmap.md`, `AGENTS.md`, decisions 0002, 0003, 0014: do not edit them. If something there is wrong, say it in the report.

## Acceptance criteria

- [ ] `docs/research/mcp-server.md` exists with the tool-to-route table and links.
- [ ] `make e2e` passes twice in a row on this host with the new tests, the second on the running environment.
- [ ] Prove the read-only test can fail: one run with `read_only` ignored by the route makes it fail; report the output.
- [ ] A query and a migration through MCP leave audit rows with no SQL text in them (show the check), and no SQL text in the API's logs.
- [ ] `make check`, `make check-selftest`, `make platform-smoke`, `make env-smoke` and `make dist` pass; `git status --porcelain` is empty; `make env-down` leaves nothing behind.

## Verification

```sh
make check
make env-down; make env-up
make env-smoke
make e2e
make e2e
make platform-smoke
make check-selftest
make dist
make env-down
git status --porcelain
```

The planner reruns this whole sequence: run it once yourself at the end, not repeatedly. Commit as soon as one tool answers end to end, then keep committing. Write exploration into a script or a test rather than poking a kept cluster for long. Before you stop, run `make env-down`. Keep at least 5 GB free on `/` (`df -h /` before pulling images). Never prune Docker globally (`docker builder prune`, `docker system prune`, removing images you did not pull in this task). Never touch the containers `app-server-1`, `app-postgres-1`, `app-caddy-1`, their images and volumes, or the GitHub Actions runner service on this host. If you are blocked (a decision only Marco can take, a broken host), stop and write it in the report: nobody can answer questions during the run.

## Report

In your final message: the summary lines of both `make e2e` runs, the tool-to-route table in short, the database role the query route runs as and why, the read-only proof, the audit and log check, every tool that does not work against our API and why (`get_project_url` at least), anything in this brief that was wrong, and anything surprising. Commit your work on the current branch with a short English subject, no trailers. Do not push.

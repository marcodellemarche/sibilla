# 017: Project routes and the reconciler

## Goal

The platform API creates, lists, shows and deletes projects through the Management API routes the official CLI uses, backed by the store, and a reconciler inside the API drives each project through its lifecycle with the engine. A project created with `POST /v1/projects` becomes `ACTIVE_HEALTHY` on its own and answers on its host; `DELETE` removes it from the cluster and marks it deleted. The CLI itself comes in the next brief.

## Context

- Read `AGENTS.md`, `docs/testing.md`, `docs/architecture/overview.md` (lifecycle), `docs/research/spike-1-cli.md`, decisions `0002`, `0010`, `0011` and `0012`, and the packages `internal/store`, `internal/engine` and `cmd/sibilla-api` (token middleware, `GET /v1/organizations`, configuration, `admin bootstrap`).
- The response shapes the CLI 3.2.0 accepted are in `spikes/cli-profile/stub/main.go` (`projectResponse`, `apiKeysResponse`, `storageConfigResponse`, `poolerConfigResponse`). The CLI decodes some responses against the schemas generated from the Management API spec, so a missing required field fails a command. The exact schemas are in the CLI source at tag `v3.2.0` of `github.com/supabase/cli`, `pkg/api/types.gen.go` (`V1ProjectWithDatabaseResponse`, `V1CreateProjectBody`, `ApiKeyResponse`, `V1ProjectRefResponse`). Read them there and match the required fields; cite the file and the type in a comment only where a field is non-obvious.
- Store lifecycle names map to Management API status values: `creating` is `COMING_UP`, `healthy` is `ACTIVE_HEALTHY`, `failed` is `INIT_FAILED`, `upgrading` is `UPGRADING`, `deleting` is `GOING_DOWN`. A deleted project is not found.
- The engine: `Create` is idempotent for a deployed release and returns `ErrInstallInProgress` or `ErrInstallFailed` otherwise; `Status` reads `Ready`, `Creating`, `Failed` or `NotFound`; `Keys` reads the keys; `Delete` waits until the namespace is gone. The operator deletes finished Jobs after 30 seconds, so a failed Job is visible only briefly: the reconciler needs its own deadline for a project in `creating`.
- The operator's `<fullname>-jwt` secret holds `publishable-key`, `secret-key`, `anon-key`, `service-key` and `jwt-secret` (`spikes/engine/FINDINGS.md`). The CLI's `link` reads `GET /v1/projects/{ref}/api-keys?reveal=true`.
- The platform runs in the local environment (`make env-up`, `make env-api` to redeploy the API, `make env-bootstrap EMAIL=...` for a token in `.cache/local-env/platform-token`, `make platform-smoke`). The API runs with one replica.

## Scope

1. Routes, all behind the token middleware, all checking that the token's user is a member of the project's organization (404 for a project the user may not see, so refs do not leak):

| Route | Does |
|---|---|
| `GET /v1/projects` | the user's projects, deleted ones left out |
| `POST /v1/projects` | creates a project in the given organization (by slug or id, as `V1CreateProjectBody` allows) in the store with status `creating`, answers 201 at once with the project; quota exceeded and not a member are 4xx with a JSON error |
| `GET /v1/projects/{ref}` | the project |
| `DELETE /v1/projects/{ref}` | moves the project to `deleting`, answers with the shape the spec gives |
| `GET /v1/projects/{ref}/api-keys` | `anon` and `service_role` (legacy JWTs) and the `publishable` and `secret` keys, with the values only when `reveal=true`; 409 or 503 with a JSON error while the project is not healthy |
| `GET /v1/projects/{ref}/config/storage`, `GET /v1/projects/{ref}/config/database/pooler` | the constant answers the stub gave, so `link` does not warn |

   Fields we cannot fill truthfully (for example the database version) come from the pinned versions in `deploy`, never from a guess. A `db_pass` in the create body is refused with 400 and a message saying the platform generates the database password, unless the chart lets us set it, in which case use it; say which in the report.
2. The engine's `Keys` also returns the legacy anon and service-role JWTs.
3. The reconciler: a loop in the API process, started at boot, that every few seconds takes the projects in `creating` and `deleting` (a new store operation, as `SystemActor`):

| Status | Step |
|---|---|
| `creating` | `engine.Create`, then `engine.Status`: `Ready` moves it to `healthy`; `Failed`, `ErrInstallFailed`, or 15 minutes since `created_at` move it to `failed` with the reason in the audit event; otherwise wait |
| `deleting` | `engine.Delete`, then `MarkProjectDeleted` |

   One project's error does not stop the loop for the others. A restart of the API resumes where it left off. Each status change is audited as `SystemActor` with the reason. The engine's `Config` comes from the API's configuration, including the ServiceAccount for the per-namespace RoleBinding.
4. Tests: unit tests for every route against the store with a fake engine (an interface the API depends on, implemented by `internal/engine` and by the fake), covering 401, 404 for another organization's project, quota exceeded, the status mapping and the reconciler's transitions including the deadline and an engine error on one project not blocking another. Extend `scripts/platform-smoke.sh`: create a project through `POST /v1/projects`, wait (with a deadline) for `ACTIVE_HEALTHY` through `GET`, read `api-keys?reveal=true`, check `GET http://<ref>.sibilla.localhost:18000/auth/v1/health` with the publishable key is 200, `DELETE` it, wait for `GET` to be 404 and the namespace to be gone. A project left by a failed smoke run is deleted on exit.
5. `docs/architecture/overview.md`: the reconciler in the components table and the lifecycle with the Management API status names. A short `docs/spec/projects.md` with the routes, the status mapping and what the reconciler does (decision 0006 says domains with behaviour get a living spec).

## Out of scope

- The CLI, `link`, the profile, the e2e suite, `scripts/env.sh project-create`. Next brief.
- More than one API replica (leader election); note it as a limit in the spec.
- Upgrades, pausing, restoring, other Management API routes.
- The 5432 router, secrets, types, functions.

## Acceptance criteria

- [ ] `make check` passes with the new unit tests.
- [ ] From `make env-down; make env-up`, `make platform-smoke` passes including the project lifecycle, and `make env-status` lists no project afterwards.
- [ ] Killing the API pod while a project is `creating` (do it once in the smoke or by hand and report) ends with the project `ACTIVE_HEALTHY` after the pod is back.
- [ ] A user of another organization gets 404 on the project and its keys (unit test and one `curl` in the smoke).
- [ ] The audit log has `project.created`, the status changes and `project.deleted` for the smoke's project, with the system actor on the reconciler's changes.
- [ ] `make e2e`, `make engine-test` and `make check-selftest` still pass.
- [ ] `git status --porcelain` is empty; `make env-down` leaves nothing behind.

## Verification

```sh
make check
make env-down; make env-up
make platform-smoke
make env-status
make engine-test
make e2e
make check-selftest
make env-down
git status --porcelain
```

Commit as soon as a project goes through create and delete once through the API. Before you stop, run `make env-down`.

## Report

In your final message: the output of `platform-smoke`, the fields of each response and where each value comes from, what you did with `db_pass` and why, the restart test, anything in this brief that was wrong, and anything surprising. Commit your work on the current branch with a short English subject. Do not push.

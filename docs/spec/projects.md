# Projects

What the platform API does with projects, as of task 017. The Management API subset here is what the official CLI calls (decision 0002); everything else on that API is out of scope.

## Statuses

The store keeps our names and the API publishes the Management API's. A deleted project is not found: it never appears in a response and `GET` answers 404.

| Store | Management API | Meaning |
|---|---|---|
| `creating` | `COMING_UP` | the row exists, the stack is being installed |
| `healthy` | `ACTIVE_HEALTHY` | every service answers, the keys are there |
| `failed` | `INIT_FAILED` | the install failed or the deadline passed |
| `upgrading` | `UPGRADING` | a new pinned release is going in (not used yet) |
| `deleting` | `GOING_DOWN` | the reconciler is removing the stack |
| `deleted` | `REMOVED` | the row stays, the ref stays taken, the project is not found |

`failed` is not a dead end: `DELETE` moves it to `deleting` like any other.

## Routes

Every route is behind the access token and checks that the token's user belongs to the project's organization. A project of another organization answers 404, not 403, so a ref does not leak.

| Route | Answer |
|---|---|
| `GET /v1/projects` | the user's projects, deleted ones left out, `V1ProjectWithDatabaseResponse` |
| `POST /v1/projects` | 201 with `V1ProjectResponse`, the row in `creating`; the install happens in the background |
| `GET /v1/projects/{ref}` | `V1ProjectWithDatabaseResponse` |
| `DELETE /v1/projects/{ref}` | 200 with `V1ProjectRefResponse`, the row in `deleting` |
| `GET /v1/projects/{ref}/api-keys` | the four keys; 409 while the project is not healthy |
| `GET /v1/projects/{ref}/config/storage` | the constant storage config |
| `GET /v1/projects/{ref}/config/database/pooler` | an empty list: the stack runs no Supavisor |

The fields we cannot read from the store come from the pins in `deploy/versions.env` and the API's configuration.

| Field | Where it comes from |
|---|---|
| `ref`, `id` | the store's `ref`; we have no numeric id |
| `organization_id` | the organization's uuid |
| `organization_slug` | the organization's slug |
| `name`, `region`, `created_at` | the store's row |
| `status` | the mapping above |
| `database.host` | `db.<ref>.<SIBILLA_PROJECT_DOMAIN>` |
| `database.version` | `PROJECT_POSTGRES_VERSION`, the operator's pinned Postgres |
| `database.postgres_engine` | the major version of that pin |
| `database.release_channel` | `ga` |

### Create

`V1CreateProjectBody` names the organization with `organization_slug` (current) or `organization_id` (deprecated); both are accepted, slug first. `region` is optional and defaults to `local`: one cluster serves every project, so the region is a label and nothing depends on it.

`db_pass` is refused with 400. The operator generates the database password into the `<fullname>-postgres-auth` secret and the chart has no value to set it, so accepting a client's password would be a lie.

Quota exceeded and not being a member are 403 with a JSON `message`.

### API keys

`GET /v1/projects/{ref}/api-keys` answers the legacy `anon` and `service_role` JWTs and the newer `default` `publishable` and `secret` keys, all read from the project's `<fullname>-jwt` secret. The values are null unless the request carries `reveal=true`, which is what `link` sends. The `secret` key carries `secret_jwt_template: {"role": "service_role"}`, which is how the CLI tells it apart from a publishable one.

The project has to be healthy: a key read from a stack that is still coming up is not a key yet, so the route answers 409 (not healthy) or 503 (the cluster did not answer).

## The reconciler

A loop in the API process, started at boot, every five seconds. It keeps no state: it reads the projects in `creating` and `deleting` from the store and works on them in goroutines of their own, so a slow install does not hold up the others. One project's error is logged and does not stop the loop. A project already being worked on is not started twice.

| Status | Step |
|---|---|
| `creating` | `engine.Create`, then `engine.Status`: `Ready` moves it to `healthy`, `Failed` or `ErrInstallFailed` to `failed`, otherwise wait |
| `creating`, an install that died | `engine.Status`: `Ready` moves it to `healthy`; otherwise `engine.Delete` and the next pass installs it from scratch |
| `deleting` | `engine.Delete`, then `MarkProjectDeleted`; a failed delete stays `deleting` and is retried on the next pass |

A release that never finished installing (`pending-install`) is what a process killed mid-install leaves behind, and nothing else will ever finish it. So the reconciler removes that project and lets the next pass install it again, which is also what makes a restart of the API mid-install safe.

A project in `creating` for longer than 15 minutes is moved to `failed`, with the reason in the audit event. The deadline is what catches an install that leaves no trace: the operator deletes a finished Job after 30 seconds, so a failed Job is visible only briefly.

Every status change is audited as `store.SystemActor`, with the reason.

### Limits

- One API replica. Two replicas would each run a reconciler and could start the same install twice. The engine is idempotent per project and the second install waits for the release, but the fix is a leader election, not more replicas.
- The reconciler's own deadline is the only clock: a project that would come up after 15 minutes is marked failed even though the install is still running.

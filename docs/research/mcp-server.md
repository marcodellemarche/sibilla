# The official MCP server against our API

The server is the npm package `@supabase/mcp-server-supabase` (https://www.npmjs.com/package/@supabase/mcp-server-supabase, source https://github.com/supabase/mcp, Apache-2.0), pinned at `MCP_SERVER_VERSION` in `deploy/versions.env` and at the same version in `e2e/package.json`; a test in `deploy/versions_test.go` keeps the two pins equal. It runs unmodified, in stdio mode, with `--api-url` pointing at our platform API.

## How this was read

The package ships its source in the source maps of its compiled `dist/` chunks, so every fact below is from `npm pack @supabase/mcp-server-supabase@0.19.0` and the `sourcesContent` of `dist/chunk-*.js.map` (`src/server.ts`, `src/platform/api-platform.ts`, `src/platform/types.ts`, `src/tools/*.ts`, `src/pg-meta/*.sql`). The schema the tools decode against is the openapi types in `src/management-api/types.ts`; the error handling the platform has to match is `assertSuccess` and `assertProjectScopedSuccess` in `src/management-api/index.ts`. The answer shapes below come from the zod schemas in those files, not from the hosted API. Everything here must be rechecked if the pin moves.

## Command line

`node dist/cli.js`: stdio by default, `--access-token` or `SUPABASE_ACCESS_TOKEN`, `--api-url`, `--project-ref`, `--read-only`, `--features` (a comma-separated list). `--http` needs `--secret-url-template` with a custom `--api-url`, so it only works against the hosted platform: out of scope here.

Feature groups: `docs` (calls supabase.com, never ours), `account` (served only when no `--project-ref` is given), `database`, `debugging`, `development`, `functions`, `branching`, `storage`, `notebooks`, `feedback`. When `--features` is given, exactly those groups are served; when it is not, the defaults are every group except `storage`. With a custom `--api-url` the `feedback` group is served, because the server sees a non-production API URL as "staging"; it posts to supabase.com on use, which is why the e2e run passes `--features` and never lets it in.

## Tool-to-route table, the in-scope groups

| Tool | Request | Route it calls on our API |
|---|---|---|
| `list_organizations` | `GET /v1/organizations` | served (the CLI's route) |
| `get_organization` | `GET /v1/organizations/{slug}` | served by this task, by slug or uuid |
| `list_projects` | `GET /v1/projects` | served (the CLI's route) |
| `get_project` | `GET /v1/projects/{ref}` | served (the CLI's route) |
| `execute_sql` | `POST /v1/projects/{ref}/database/query` with `{query, parameters, read_only}` | served by this task |
| `list_tables` | `POST .../database/query` with its own SQL and `read_only: true`, schemas as bound parameters | the same route |
| `list_extensions` | `POST .../database/query` with its own SQL and `read_only: true` | the same route |
| `list_migrations` | `GET /v1/projects/{ref}/database/migrations` | served by this task |
| `apply_migration` | `POST /v1/projects/{ref}/database/migrations` with `{name, query}` | served by this task |
| `get_project_url` | no request: built locally from the API host name | cannot work, see known limits |
| `get_publishable_keys` | `GET /v1/projects/{ref}/api-keys?reveal=false`, then `GET /v1/projects/{ref}/api-keys/legacy` | served (the CLI's route); the legacy route served by this task |
| `generate_typescript_types` | `GET /v1/projects/{ref}/types/typescript` | served (the CLI's route) |
| `list_edge_functions` | `GET /v1/projects/{ref}/functions` | served (task 029) |
| `get_edge_function` | `GET /v1/projects/{ref}/functions/{slug}`, then `GET .../functions/{slug}/body` as `multipart/form-data` | the first served (task 029); the body route served by this task |
| `deploy_edge_function` | `GET .../functions/{slug}`, then `POST .../functions/deploy` | the storage side is served; out of scope here to prove through MCP |
| feedback tools | `GET /v1/profile` (only reads the `X-Gotrue-Id` response header, 5 s timeout), then a POST to supabase.com | `GET /v1/profile` served by this task; the POST is out of scope |

The `account` group is served only when `--project-ref` is not given: with a ref, `create_project`, `pause_project`, `restore_project`, `get_cost` and `confirm_cost` are every tool of the group that exists, and they are out of scope here.

## Answer shapes we had to match

- `execute_sql` wants a JSON array of row objects, the column names as keys (`executeSql` returns `response.data as T[]`), which is the hosted platform's shape too. `pgx`'s `Values()` returns `[]any` per row, so the route pairs the field descriptions with the values.
- `list_tables` and `list_extensions` post their own SQL (read from `src/pg-meta/tables.sql`, `columns.sql`, `extensions.sql` in the package) and parse the answer with strict zod schemas, so the query route must bind parameters and answer objects, never arrays or scalars.
- `list_migrations` parses `[{version: string, name?: string}]`; the hosted platform's own version is a timestamp string, and ours is too.
- `apply_migration` discards the answer ("intentionally don't return the result of the migration to avoid prompt injection attacks", the comment in `api-platform.ts`), but `assertProjectScopedSuccess` reads the status and the `message` of an error, so a failed migration must answer a JSON error the tools surface.
- `get_publishable_keys` keeps the keys whose `name` is `anon` or whose `type` is `publishable`, and marks the legacy ones `disabled` when the legacy route answers `{"enabled": false}`. Our legacy JWT keys never go away, so our route answers the constant `{"enabled": true}`.
- `get_edge_function` requires `id`, `slug`, `name`, `status`, `version` on the function and a `multipart/form-data` answer from the body route, one file part per source, the part's `filename` being the workdir-relative path. The parser (`@mjackson/multipart-parser` via `@mjackson/headers`) keeps the directory part of `filename`, unlike Go's `mime/multipart`, whose `Part.FileName` strips it; a test in the API pins that.
- `get_organization` parses `organizationSchema`: `id`, `name`, optional `plan`, `allowed_release_channels` (an array), `opt_in_tags` (an array). `list_organizations` is the same route the CLI list, and its `id` is our slug: the `get_organization` call above passes whatever `list_organizations` answered, so the route accepts both the slug and the uuid.
- `GET /v1/profile` is read for one response header, `X-Gotrue-Id`, with a 5 s timeout; a JSON body is still answered because the openapi client tries to parse one. Our route answers the caller's id as `{"id": ...}` and sets no `X-Gotrue-Id` header; the feedback tools that need it are out of scope.

## The SQL route

The route runs the SQL in the project's database through the same path `cli/login-role` uses (the engine connects in the project namespace as `supabase_admin`, the operator-generated password), then `set local role postgres` before each statement, so the SQL a client sends runs with the privileges a project owner gets, not with the platform's own (`docs/spec/database.md` has the decision). `read_only: true` opens the transaction with `set transaction read only`, so the server refuses a write, whatever the text looks like; the Postgres error `25006` becomes our `ErrReadOnly` and the route answers 403 with a message the tools surface. `parameters` are bound through the driver, never spliced. Limits, both in the spec: a 30 s statement timeout and at most 1000 rows in one answer. A failure answers the upstream error shape, a JSON `message`, with the Postgres message inside, so the model sees what the server said; the SQL text reaches no answer, no log and no audit row.

## The migration route

`GET` lists `supabase_migrations.schema_migrations`, the table `db push` and `migration list` write and read, so a migration applied through MCP shows in `supabase migration list` and the other way round. A project with no history yet answers an empty list, not an error. `POST` applies `{name, query}` in one transaction: the SQL runs, then the history row is written, and a failure of either leaves both untouched. The version is a UTC timestamp, the hosted platform's own version format; the name is the caller's name without a trailing `.sql`. Each apply is audited as `database.migration_applied` with never the SQL text or the name in it, and each query as `database.query` with `read_only` only.

## The groups we do not serve

`docs` (calls supabase.com), `debugging` (ClickHouse logs and advisors we do not have), `branching`, `storage` (we serve the routes the tools use read-only: `GET config/storage` and `GET functions`; `listAllBuckets` needs `/storage/buckets`), `notebooks`, `feedback`. The scope of this task is `account` (read-only), `database`, `development`, `functions`.

## Known limits

- `get_project_url` builds `https://<ref>.<domain>` where the domain is `supabase.co` for `api.supabase.com`, `supabase.green` for `api.supabase.green`, and `supabase.red` for any other API URL (`getProjectUrl` in `api-platform.ts`). With our API it returns `<ref>.supabase.red`, which nothing answers and which is not even our scheme: the tool cannot work against us without modifying upstream, which the golden rules forbid. The spec documents it; the e2e suite does not test the tool.
- `deploy_edge_function` through MCP is out of scope: the tools work, the storage side is served (task 029), but the e2e suite deploys through the CLI and proving the MCP path too would double the suite for no new route.
- The `feedback` group is served with a custom `--api-url` (the server takes any non-hosted origin for "staging") and its tools POST to supabase.com: the suite always passes `--features`, which never includes it.

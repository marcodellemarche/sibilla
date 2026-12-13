# Database

What the platform API does with a project's database over the MCP routes, as of task 031. The SQL tools of the official MCP server (`@supabase/mcp-server-supabase`, pinned) run on these routes; the research file `docs/research/mcp-server.md` has the tool-to-route table and how the shapes were read.

## The role the SQL runs as

Both routes log in to the project's Postgres inside the cluster as `postgres`, with the operator-generated password it shares with `supabase_admin`. They log in as `postgres` rather than switching to it with `set role` on a `supabase_admin` connection, because the SQL could then `reset role` back to the superuser. `postgres` is the role a project owner gets on the hosted platform: the hosted `execute_sql` and `apply_migration` run with the owner's privileges, not with the hosting platform's own superuser. Running as `supabase_admin` would give a model the platform's privileges inside a project database (roles, replication, files), which no project owner has; running as a lesser role would refuse what a project owner may do. Neither route ever returns the connection string or the password: the password stays between the API and Postgres.

## Route: `POST /v1/projects/{ref}/database/query`

The route behind `execute_sql`, `list_tables` and `list_extensions`. The body is `{query, parameters?, read_only?}`, the upstream shape.

- Token checks and organization scoping are the same as every `/v1` project route: a project of another organization is 404, an unknown token is 401, a project that is not `ACTIVE_HEALTHY` is 409.
- `parameters` are bound through the driver, never interpolated into the text; more than 100 is 400.
- `read_only: true` opens the transaction with `set transaction read only`, so the server itself refuses a write inside it, whatever the text looks like. The Postgres error (SQLSTATE 25006) becomes 403 with a JSON `message` that mentions read-only, so the model sees the refusal; the SQL text is never echoed back.
- A statement times out after 30 seconds, and an answer holds at most 1000 rows; both are the route's own limits, not Postgres's.
- The answer is the upstream shape: `201` with a JSON array of row objects, the column names as keys. The official CLI's `db query` refuses any other status, the MCP server takes any 2xx. A database failure answers the upstream error shape, a JSON `message` with the Postgres message inside, so the model sees what the server said.
- Every call is audited as `database.query` with `read_only` in the details and nothing else: never the SQL text, never the results.

## Route: `GET /v1/projects/{ref}/database/migrations`

The project's migration history, the same `supabase_migrations.schema_migrations` table the CLI's `db push`, `migration list` and `migration repair` read and write, ordered by version. The answer is `[{version, name}]`, the upstream shape. A project with no history yet (before the first push or apply) answers an empty list, not an error: the table simply does not exist yet.

## Route: `POST /v1/projects/{ref}/database/migrations`

`{name, query}`, the upstream shape. Both statements run in one transaction: the SQL first, then the history row, so a failure of either leaves the schema and the history untouched. The version is a UTC `YYYYMMDDHHMMSS` timestamp, the hosted platform's own format, so the CLI's `migration list` shows it like any pushed migration. The name is stored as given, minus a trailing `.sql`.

Every apply is audited as `database.migration_applied` with `read_only: false` and nothing else: never the SQL text, never the name.

## Small routes

- `GET /v1/projects/{ref}/api-keys/legacy` answers `{"enabled": true}`: the platform always serves the legacy JWT keys, and the tools read this to mark the anon key as usable.
- `GET /v1/projects/{ref}/functions/{slug}/body` answers one function's sources as `multipart/form-data`, one file part per uploaded source, the part's filename the workdir-relative path. A function held as an eszip bundle (the CLI's Docker mode) has no sources, so the answer carries the stored bytes under the entrypoint path; the tools only read. The parser the tools use keeps the directory part of a filename, which Go's `mime/multipart` reader does not, so the API's tests read the `Content-Disposition` header directly.
- `GET /v1/organizations/{slug}` answers one organization by slug or uuid, with `allowed_release_channels` and `opt_in_tags` the tools parse. A user who is not a member gets 404, so an organization does not leak.
- `GET /v1/profile` answers `V1ProfileResponse_Output`, the schema the official CLI's `whoami` decodes: `{"gotrue_id": <the user's id>, "primary_email": <the user's address>, "username": <the same address>}`, all three required. A platform user has one address and no separate username. The MCP server reads only the `X-Gotrue-Id` response header for its feedback tools, which are out of scope; no such header is set.

## Known limits

- `get_project_url` builds `https://<ref>.<domain>` where the domain is `supabase.red` for any API URL that is not the hosted platform's (the tool's own code). Against our API it returns an address nothing answers. Fixing it means modifying the upstream package, which the platform never does, so the limit is documented here and the suite does not test the tool.
- The `docs`, `debugging`, `branching`, `storage`, `notebooks` and `feedback` MCP groups are not served: their routes either call supabase.com or need services the stack does not run.
- `database/query` runs one statement per call: the driver prepares the text, and Postgres refuses several commands in one prepared statement ("cannot insert multiple commands into a prepared statement"). The hosted route takes a script, so an `execute_sql` with two statements fails here. `database/migrations` takes several statements.

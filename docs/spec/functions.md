# Functions

What the platform API does with a project's Edge Functions, as of task 029: the routes `functions deploy`, `list` and `delete` of the official CLI call (decision 0002). Nothing serves a function yet; this task keeps exactly what the client uploaded so the next one can.

## What is stored

Two tables in the platform database (decision 0010), both keyed by the project's ref and the function's slug.

`project_functions` holds one row per function, whether it is live or removed:

| Column | What it is |
|---|---|
| `slug` | the function's name, in the CLI's own rule (`^[A-Za-z][A-Za-z0-9_-]*$`); it is the path segment of every route |
| `name` | the display name the client sent, the slug when it sent none |
| `version` | 1 on the first upload, one more on every upload that replaces it |
| `status` | `ACTIVE` or `REMOVED` |
| `verify_jwt` | what the client asked for, null when it asked nothing |
| `entrypoint_path`, `import_map_path` | the paths the client sent |
| `static_patterns` | the patterns the client sent, stored and not used yet |
| `ezbr_sha256` | the SHA-256 of the eszip body, in hex, for a bundled deploy only |
| `eszip` | the bundle, byte for byte, for a bundled deploy only |
| `created_at`, `updated_at` | when the function first arrived and when it last changed |
| `deleted_at` | set when the function is removed |

`function_files` holds the sources of a deploy that came with `--use-api`: one row per file, keyed by the workdir-relative path the CLI uploaded it with (`supabase/functions/withshared/index.ts`), with the bytes as they were sent. The layout is kept because it is what the runtime resolves relative imports against.

A function is stored one way at a time. A deploy of the other shape replaces what the function had: a bundled deploy removes the sources, a sources deploy empties the eszip. The version moves either way.

A removed function keeps its row, its slug, its name and its version, and loses its code: the eszip and the source files are gone. Deploying it again brings it back at the next version. A deleted project's functions are unreachable, because every route reads the project first and a deleted project is not found.

## Routes

Every route is behind the access token and the organization check of `spec/projects.md`: a project of another organization is 404. Every route also needs the project to be `healthy` and answers 409 otherwise, the way `api-keys` does: a function of a stack that is still coming up has nowhere to go.

| Route | Answer |
|---|---|
| `GET /v1/projects/{ref}/functions` | the live functions, by slug, `FunctionResponse` |
| `GET /v1/projects/{ref}/functions/{slug}` | one function; 404 when it is not live |
| `POST /v1/projects/{ref}/functions` | 201 with the function: the body is the eszip, the metadata is in the query string |
| `PATCH /v1/projects/{ref}/functions/{slug}` | 200 with the function: replaces an existing one's bundle |
| `POST /v1/projects/{ref}/functions/deploy` | 201 with `DeployFunctionResponse`: a multipart upload of sources, creating the function when it is not there |
| `PUT /v1/projects/{ref}/functions` | 200 with `{"functions": [...]}`: the metadata of a multi-function deploy |
| `DELETE /v1/projects/{ref}/functions/{slug}` | 200 with the function in `REMOVED`; 404 when it is not live |

A `FunctionResponse` carries `id` (the slug: we have no numeric function id), `slug`, `name`, `status`, `version`, `created_at` and `updated_at` in milliseconds, and `verify_jwt`, `entrypoint_path`, `import_map_path` and `ezbr_sha256` when there is something to say.

`ezbr_sha256` in the list is what makes a second deploy of unchanged code a no-op: the CLI compares the digest of the bundle it just built with the one the list reports and uploads nothing when they match. It is the digest of the body we hold, not of the value the client sent, so a body we could not store byte for byte would show up as a deploy that never settles.

### A bundled deploy

The CLI's default mode bundles each function with Docker and uploads the bundle as the whole request body, `Content-Type: application/vnd.denoland.eszip`, the four bytes `EZBR` followed by a brotli stream. Everything else is in the query string: `slug`, `name`, `entrypoint_path` (a `file:///` URL on the client's machine), `ezbr_sha256`, `import_map_path` when there is one, `verify_jwt` when it is set.

A single function goes to `POST` when the CLI believes it is new and to `PATCH` when it believes it exists. Two or more functions each get a `POST` or a `PATCH`, then one bulk `PUT`.

`POST` on a slug that is live is the CLI's duplicate path: it answers 409 with a message holding `Duplicated function slug`, and the CLI retries that function as a `PATCH`. Answering 200 instead would make the CLI treat the create as done and skip the update, so the version would not move.

### A sources deploy

`--use-api` uploads `multipart/form-data`: first a `metadata` part with `name`, `entrypoint_path`, `import_map_path`, `verify_jwt` and `static_patterns` as JSON, then one `file` part per source whose `filename` is the path relative to the CLI's working directory. The route creates the function when it is new and moves its version either way. `bundleOnly=true` says the metadata is persisted by the bulk `PUT` that follows; the platform applies the metadata on every upload, so the flag changes nothing here.

The bulk `PUT` carries the metadata of the functions just uploaded, never code, and never moves a version. A slug in it that is not stored is 404.

## Limits

These are ours, not the hosted platform's.

- **Size**: a body over 20 MiB is 413. The eszip and the multipart upload are read with that limit, so a client cannot fill the platform database with one request.
- **Slug**: `^[A-Za-z][A-Za-z0-9_-]*$`, the rule the CLI applies to a directory under `supabase/functions` before it sends anything. The API schema narrows it to `^[A-Za-z0-9_-]+$`; the stricter of the two is what a slug has to pass. A slug that is not one is 400 before anything is stored.
- **File names**: an uploaded path is stored as its cleaned, slash-separated name, so `supabase/functions/x/./a.ts` and `supabase/functions/x/a.ts` are one file and one row. A path that is not local after cleaning is 400 before anything is stored: absolute, climbing out with `..`, holding a backslash, or empty. Two parts of one upload that clean to the same name are 400 as well, rather than one silently replacing the other. The CLI itself uploads a `../`-relative name for a file imported from outside its working directory, so a name like that is refused rather than joined onto a directory: the names become the tree the runtime resolves imports against.
- **The bundle**: a body that does not start with `EZBR` is 400.

## The audit log

Every write is audited in the same transaction, as `function.created`, `function.deployed`, `function.updated` or `function.deleted`, with the slug, the version and, for a deploy, the shape it arrived in (`bundle` or `sources`). The code never reaches the audit log, and no route logs a body: the request log has the method, the path and the status, and a function's path carries its slug and nothing else.

## What is not done yet

- Serving a function: no Edge Runtime in a project's values, no path on the tenant host. That is task 030, and decision 0016 pins the image it will run: `EDGE_RUNTIME_IMAGE` in `deploy/versions.env`, kept equal to the tag the pinned CLI bundles with by a test.
- `verify_jwt`: stored, not enforced.
- Secrets as a function's environment: the project's secrets are in `sibilla-secrets` in its namespace (`spec/projects.md`), and nothing passes them to a runtime yet.
- `functions download`, `functions serve`, and `GET .../functions/{slug}/body`: not served.
- Import maps and `static_patterns` beyond storing their paths and their values.

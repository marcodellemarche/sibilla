# Functions

Deploying and serving a project's Edge Functions: the routes `functions deploy`, `list` and `delete` of the official CLI call (decision 0002), and the Edge Runtime in the project's stack that serves what was uploaded (tasks 029 and 030).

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

## How a function is served

The project chart's `EdgeRuntime` component is enabled with three changes through the values, none to the upstream image: the image is `EDGE_RUNTIME_IMAGE` (decision 0016), the main service is ours from a ConfigMap (`sibilla-functions-main`, written by the engine when it creates the project), and a `functions-sync` sidecar runs the platform API's own image (`sibilla-api functions-sync`) sharing an `emptyDir` with the runtime.

A request reaches the project's Envoy, whose `/functions/v1/` route rewrites the prefix and passes the slug to the runtime. The main service (derived from the operator 0.8.4 one: same routing, same JWT checks, same worker options) reads a manifest the sidecar keeps, checks `verify_jwt` for that function (default true, as on the hosted platform), and creates a user worker from the function's local copy: the bundle through `maybeEszip` with the brotli layer of `EZBR` removed, the sources through `servicePath` at the function's own directory in the workdir-relative layout the CLI uploaded. The worker pool key is the slug, the version and a digest of the secrets, so the first request after a deploy or a `secrets set` runs the new code or the fresh environment, and an old worker drains on its own; the digest (not the values) is what the key holds, because a worker's environment is fixed when it starts. The project's secrets are added to the worker's environment. A worker that died is dropped from the pool, so the next request retries a fresh one. An unknown or removed function is 404, and so is everything until the sidecar's first sync finishes.

The sidecar polls the API every 2 seconds. Nothing changed is a cheap answer (a revision header in, an empty `unchanged` answer out); something changed is a download of every live function's code, written into a staging directory next to the old versions and renamed into place, and then a single atomic manifest switch: a request never sees half a deploy. The versions no manifest names are swept after the switch.

## The internal route

`GET /internal/functions-sync?ref=<ref>` (and `GET /internal/functions-sync/{slug}/body?ref=<ref>`) are outside `/v1` and `/platform`, and they take the project's sync token and nothing else. The engine draws the token when the project is installed and writes it into the Secret `sibilla-sync` in the project's namespace; the API stores only its SHA-256, and only after the install that wrote the Secret succeeded. The token names its own project: another ref, an unknown token and a token of a deleted project are all the same 404. A user's access token is refused without a lookup, and a sync token fails every user route by its shape (`sbsync_`, not `sbp_`).

## Limits

- **Poll interval**: 2 seconds (a `--interval` flag overrides it for tests). A deploy, a `secrets set` and a `functions delete` are live within a few seconds of the API storing them.
- **API down**: a failed poll changes nothing: the sidecar keeps serving and retrying with the copy it has, and the first successful poll brings it current.
- **Empty volume**: from an empty `emptyDir` every request answers 404 until the sidecar's first sync completes, seconds after the pod starts.
- **Envoy translates the publishable key**: the operator's Envoy turns a valid `apikey: sb_publishable_...` into the internal asymmetric JWT and injects it as `sb-api-key`, the way the hosted platform's gateway does. A request with no credentials at all is what the per-function `verify_jwt` check rejects with 401.
- **A well-formed but forged token is refused too**: a `Bearer` ES256 JWT whose `kid` the project knows but whose signature no key of the project matches is 401 `UNAUTHORIZED_ASYMMETRIC_JWT` from the main service, the same as a garbage token: `verify_jwt` checks the signature, not the shape.

## What is not done yet

- Import maps and `static_patterns` beyond storing their paths and their values.
- `functions download`, `functions serve`, function logs.
- A per-function import map: the runtime gets none, so imports resolve against the uploaded files only.
- Network isolation: every project pod can reach the platform API; the sync token is what keeps one project from reading another's functions.
- A limit on functions per project.

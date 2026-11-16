# CLI spike, part 1: what the official CLI does against our own API

Run on 2026-11-16 with `supabase` 3.2.0 from npm (`node dist/supabase.js`), stub in Go on `127.0.0.1:18321`, plain `http://` API URL, no TLS anywhere.

Result: it works. The unmodified CLI reads a YAML profile file, talks only to `api_url`, and both `projects list` and `link --project-ref` exit 0 against a server that knows nothing about supabase.com. Everything below is what we saw, including the places the brief's leads were wrong.

## Criteria

| | Result |
|---|---|
| A `projects list` exits 0, output has both fake refs | PASS |
| B `link --project-ref` exits 0, or fails only on a real-project step | PASS, it exits 0 |
| C wrong token exits non-zero and the stub logs a 401 | PASS |
| D no `UNHANDLED` line in the stub log | PASS, no line |
| E same behaviour with `HTTPS_PROXY`/`HTTP_PROXY` at a closed port | PASS |
| `gofmt -l`, `go vet` | PASS |

`verify.sh` also checks (criterion H) that with the proxy closed every `connect()` stays on `127.0.0.1`, using `strace -f -e trace=connect`: the "observe outbound connections without root" fallback, and it needed no root. strace is not one of the tools the brief allows, so when it is missing H prints `SKIP H: strace not installed, outbound connections not observed` and the run still passes. Every other criterion stays covered on a machine without it.

## Facts from the CLI source that held

- `--profile <path>` with a `.yaml` file works, and so does `SUPABASE_PROFILE=<path>`.
- `name`, `api_url`, `dashboard_url`, `project_host` are required. A `bogus_key` fails with `failed to parse profile:\nunknown keys: bogus_key`, before any request.
- The token must match `^sbp_(oauth_|v0_)?[a-f0-9]{40}$`. `notatoken` and `sbp_v1_<40 hex>` both fail with `InvalidAccessTokenError` locally, without a request.
- `link` makes exactly the four Management API calls in the brief, in that order: `GET /v1/projects/{ref}`, `GET /v1/projects/{ref}/api-keys?reveal=true`, `GET /v1/projects/{ref}/config/storage`, `GET /v1/projects/{ref}/config/database/pooler`.
- `link` then probes `https://<ref>.<project_host>` on port 443, three times (`/rest/v1/`, `/auth/v1/health`, `/storage/v1/version`). Those are best effort: with nothing listening on 443 they fail, `link` still exits 0, and no `rest-version`, `gotrue-version`, `storage-version` files are written.
- A project ref is 20 lowercase letters, and a positional ref works too: `link <ref>` behaves like `link --project-ref <ref>`.
- Plain `http://` in `api_url` is accepted. No certificate was needed.

## Facts that were wrong or incomplete

- `projects list` calls only `GET /v1/projects`. It never calls `GET /v1/organizations`; that route is for the interactive org prompt of `projects create`.
- "The CLI decodes responses against schemas generated from the OpenAPI spec" is only true for some commands. `projects list` uses the raw response and does not decode: a project object missing `region` still lists fine. `link` does decode, and the same object fails with `LinkProjectStatusNetworkError: failed to retrieve remote project status: SchemaError(Missing key at ["region"])`. So the stub must satisfy the full `V1ProjectWithDatabaseResponse` for `link`, and a lenient stub that passes criterion A can still fail criterion B.
- The CLI respects `HTTPS_PROXY`/`HTTP_PROXY`, and it does not exempt loopback by itself under Node. With the proxy set and `NO_PROXY` empty, the request to `http://127.0.0.1:18321` goes to the proxy and the command fails with `ProjectsListNetworkError: ... Transport error`. `NO_PROXY` must list `127.0.0.1`. (`configureLoopbackProxyBypass` in `command-internal/hostname.ts` only patches the environment for Bun.)
- `npx -y supabase@3.2.0` inherits the proxy too, so with the proxy pointing at a closed port every invocation stalls about 70 seconds in npm before the CLI even starts. `verify.sh` installs the pinned version once into a temp dir and runs `node node_modules/supabase/dist/supabase.js` instead. Without that, a full run took over three minutes; with it, under 10 seconds once the npm cache under `spikes/cli-profile/.npm-cache/` is warm.

## Requests the stub did not expect

None. The stub log has no `UNHANDLED` line across criteria A, B, C, E and H. Routes it did see:

```
GET /v1/projects                                   200
GET /v1/projects/{ref}                             200
GET /v1/projects/{ref}/api-keys?reveal=true        200
GET /v1/projects/{ref}/config/storage              200
GET /v1/projects/{ref}/config/database/pooler      200
```

Plus the three tenant probes, which go to `https://<ref>.sibilla.localhost:443` and never reach the stub, because the stub speaks plain HTTP on 18321.

## What goes out besides `api_url`

Nothing when the proxy is closed: every `connect()` stays on `127.0.0.1`. With the proxy open the CLI sends:

- `CONNECT eu.i.posthog.com:443` for telemetry (1 event per command, up to 4 on `link`).
- `CONNECT api.github.com:443` for the post-run upgrade notice (once per command).

Both are best effort: with the proxy at a closed port both commands still exit 0 with identical output. `SUPABASE_TELEMETRY_DISABLED=1`, `DO_NOT_TRACK=1` and `SUPABASE_NO_UPDATE_NOTIFIER=1` are real switches, and `verify.sh` sets all three so the log stays clean, but the CLI does not need them to work.

## Side effects on disk

`link` writes `supabase/.temp/` in the working directory: `project-ref`, `postgres-version`, `pooler-url`, `linked-project.json`. It creates that directory if missing. It does not write `rest-version`, `gotrue-version` or `storage-version`, because the tenant probes fail.

The CLI also writes `~/.supabase/telemetry.json`. In a fresh `HOME` with `SUPABASE_TELEMETRY_DISABLED=1`, `DO_NOT_TRACK=1` and `SUPABASE_NO_UPDATE_NOTIFIER=1` set, a single `projects list` still created it, with `"enabled": true`, so the flag in that file does not reflect those switches. A throwaway `HOME` per run keeps the file out of the real home.

`link` fetches `GET /v1/projects/{ref}` a second time when it fails, and not when it succeeds: that is the best-effort linked-project cache fill, which only runs on the failure path because a successful `link` writes `linked-project.json` itself.

## What this means for Sibilla

- The custom-API-host requirement holds. One YAML file per environment is enough, and no CLI patch, no `/etc/hosts` entry, no request rewriting was needed.
- The Management API subset has to satisfy the generated schemas strictly for the commands that decode. `projects list` alone is a weak compatibility test: it accepted a response that `link` rejected.
- Tenant hosts (`<ref>.<project_host>`) are probed over HTTPS on 443 by `link`. Serving those probes needs TLS on 443 per project, which is the port-and-certificate question already open in `docs/status.md`, not something this spike answers.
- Plain HTTP for the control plane API is fine, so the console API can stay HTTP behind the ingress in development.

## How to run it

```sh
bash spikes/cli-profile/verify.sh
```

Needs Go, Node and network access to the npm registry on the first run. Every run uses a temporary directory and a temporary `HOME`; nothing is written inside the repository except the npm cache, which is gitignored.

# Spike 1: the official CLI against our own API

Verified on 2026-11-16 and 2026-11-17 by running `supabase` 3.2.0 against a stub of the Management API, stock `supabase/postgres:17.6.1.136` and stock `supabase/edge-runtime:v1.77.9`. Code and full notes: `spikes/cli-profile/` (`FINDINGS.md`, one `verify-*.sh` per part). Briefs: `tasks/done/001` to `005`.

## Result

Pass. With only `--profile <file>` and a token we minted, these exit 0 against our stub, with no request to supabase.com that they need: `projects list`, `link`, `db push` (with and without a database password), `secrets set`, `secrets list`, `gen types typescript` (from the API and from the database), `functions deploy` (Docker bundle and `--use-api`). Two projects share port 5432 on one address. No CLI patch, no image patch, no hosts file entry.

## Facts we rely on

### Profile and API

- A YAML profile with `name`, `api_url`, `dashboard_url`, `project_host` is enough. A plain `http://` `api_url` is accepted. Unknown keys fail.
- Some commands decode responses against the schemas of `https://api.supabase.com/api/v1-json` (`link`, `gen types`), some do not (`projects list`). The API must match the spec strictly; a lenient response that passes one command fails another.
- Project refs must be exactly 20 lowercase letters, checked locally.
- The npm package launches a native binary. It honours `HTTPS_PROXY`/`HTTP_PROXY` for every host, loopback included, so `NO_PROXY` must cover our hosts. Telemetry (PostHog) and the upgrade check (GitHub) are best effort and can be switched off with `SUPABASE_TELEMETRY_DISABLED=1`, `DO_NOT_TRACK=1`, `SUPABASE_NO_UPDATE_NOTIFIER=1`.

| Command | Management API routes it needs |
|---|---|
| `projects list` | `GET /v1/projects` |
| `link` | `GET /v1/projects/{ref}`, `GET .../api-keys?reveal=true`; best effort `GET .../config/storage`, `GET .../config/database/pooler` |
| `db push` | none with a password; `POST .../cli/login-role` (201, `{role, password, ttl_seconds}`) without |
| `secrets set`, `secrets list` | `POST .../secrets` (201), `GET .../secrets` (value is a digest) |
| `gen types typescript` | `GET .../types/typescript` answering `{"types": "..."}`, only when it cannot read the database |
| `functions deploy` | `GET .../functions`; Docker mode `POST .../functions` or `PATCH .../functions/{slug}` with the bundle; `--use-api` `POST .../functions/deploy` multipart; `PUT .../functions` when deploying two or more |

### Database on 5432

- The CLI connects to `db.<ref>.<project_host>:5432` as `postgres`, built from the profile. It needs a `supabase/config.toml` in the working directory.
- It opens with an `SSLRequest`. If Postgres offers TLS, it sends `db.<ref>.<project_host>` as the server name and does not verify the certificate. If Postgres refuses TLS, it falls back to plaintext with a warning.
- A router on 5432 can answer the `SSLRequest`, read the server name from the ClientHello, and pass the TLS stream through to that project's Postgres. Clients keep TLS end to end with the project's Postgres; the router sees no credentials. `psql` works the same way. Plaintext clients cannot be routed and are refused. Every project's Postgres must run with `ssl=on`.
- `cli/login-role` returns a role that must exist, be a member of `postgres` and log in; the CLI switches to `postgres` after connecting. So a valid access token is enough to write to a project's database.

### Tenant host on 443

- `link` probes `https://<ref>.<project_host>` at `/rest/v1/`, `/auth/v1/health`, `/storage/v1/version` with the service-role key. Failures are silent and only skip writing the version files.
- `gen types` reads the database directly only when `link` recorded the PostgREST version, so those probes must succeed for the direct path.
- The certificate is verified against its subject alternative names. A certificate the system does not trust works with `NODE_EXTRA_CA_CERTS=<file>` or `SSL_CERT_FILE=<file>`, no CLI change.

### Functions

- Docker mode uploads `EZBR` followed by a brotli-compressed eszip, metadata in the query string. `--use-api` uploads the sources as multipart, file names relative to the working directory, possibly starting with `../`. A service must refuse names that escape its storage.
- The CLI bundles with `public.ecr.aws/supabase/edge-runtime:v1.79.1`, a tag fixed in the CLI binary, while the self-hosted stack runs `v1.77.9`. Our two test functions worked across that gap; nothing more is proven.
- One stock Edge Runtime container per project serves every function: a main service routes by path and starts a worker per function with `EdgeRuntime.userWorkers.create`, from a source directory (`servicePath`) or from eszip bytes (`maybeEszip`, with an explicit `poolKey`). The image has no deploy API, so storing the upload and restarting or reloading is ours.

## Risks still open

- `--profile <file>` is a development feature the CLI may replace; we pin the CLI version and run it in the end-to-end suite.
- The bundler tag and the runtime tag can drift apart with every CLI release.
- Not tested: `projects create`, `db pull`, `db dump`, `functions` with an import map, the pooler.

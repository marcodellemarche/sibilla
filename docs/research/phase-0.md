# Phase 0 research, 2026-11-16

Upstream facts we rely on, read from source on that date. Recheck before trusting them later.

## Official self-hosted stack (release 0.8.4, 2026-11-05)

| Component | Image |
|---|---|
| Studio | `supabase/studio:2026.11.02-sha-a05e7ec` |
| Gateway | `envoyproxy/envoy:v1.39.6` (replaced Kong in 0.8.0) |
| Auth | `supabase/gotrue:v2.197.0` |
| REST | `postgrest/postgrest:v14.18` |
| Realtime | `supabase/realtime:v2.148.3` |
| Storage | `supabase/storage-api:v1.89.12`, `darthsim/imgproxy:v4.0.21` |
| Edge Runtime | `supabase/edge-runtime:v1.77.9` |
| postgres-meta | `supabase/postgres-meta:v0.100.0` |
| Pooler | `supabase/supavisor:2.9.13` |
| Postgres | `supabase/postgres:17.6.1.136` (Postgres 15 only through `docker-compose.pg15.yml`) |
| Logs (optional file) | `supabase/logflare:1.50.15`, `timberio/vector:0.53.0-alpine` |

Source: `docker/docker-compose.yml` and `docker/CHANGELOG.md` in `supabase/supabase` at tag `self-hosted/v0.8.4`.

## The CLI (v3.2.0, TypeScript since v3.0.0)

- `--profile <value>`: built-in names, or a path to a file parsed as YAML. Also `SUPABASE_PROFILE`.
- Profile fields. Required: `name`, `api_url`, `dashboard_url`, `project_host`. Optional: `pooler_host`, `docs_url`, `client_id`, `studio_image`, `regions`. Unknown keys fail.
- Tokens must match `^sbp_(oauth_|v0_)?[a-f0-9]{40}$`. Non-interactive: `SUPABASE_ACCESS_TOKEN`.
- The database host is built as `db.<ref>.<project_host>:5432`, user `postgres`.
- TLS pinning applies only to built-in profiles.
- Responses are decoded against schemas generated from the OpenAPI spec.
- Each command documents its calls in `apps/cli/src/commands/<command>/SIDE_EFFECTS.md`.

| Flow | Management API calls |
|---|---|
| `projects list` / `create` | `GET /v1/projects`, `GET /v1/organizations`, `POST /v1/projects` |
| `link` | `GET /v1/projects/{ref}`, `GET /v1/projects/{ref}/api-keys?reveal=true`; best effort: `config/storage`, `config/database/pooler` |
| `db push`, `db pull` | `POST /v1/projects/{ref}/cli/login-role` only without a password; then direct Postgres |
| `functions deploy` | `GET`, `POST`, `PATCH`, `PUT` on `/v1/projects/{ref}/functions`; with `--use-api`, `POST .../functions/deploy` |
| `secrets set` | `POST /v1/projects/{ref}/secrets` |
| `gen types` | direct Postgres first, `GET .../types/typescript` as fallback |

Source: `supabase/cli` at commit `4606333`. Spec: `https://api.supabase.com/api/v1-json` (116 paths).

## Functions

- Edge Runtime has `start`, `bundle`, `unbundle`. No deploy API.
- Default CLI upload: `application/vnd.denoland.eszip`, the bytes `EZBR` followed by a brotli-compressed eszip. The runtime does not read that wrapper.
- `--use-api`: multipart with a `metadata` JSON and `file[]` sources.

## Other projects

- `supabase-community/supabase-kubernetes`: an operator with `Project`, `SingleDatabase` and related resources, Apache-2.0, v0.8.4 (2026-11-12), API `v1alpha1`. Postgres is a single-replica StatefulSet on the stock image.
- No surveyed project exposes a Management API compatible endpoint.
- Full idle stack: about 1.6 GiB and 11 containers, measured by the `supabase-multitenant` project, not by us.

## Not verified

- The file form of `--profile` was read, not run.
- Memory figures other than the one above are estimates.
- The numeric user ID of `postgres` in the current image.

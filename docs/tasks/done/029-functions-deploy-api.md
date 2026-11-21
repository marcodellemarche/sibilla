# 029: `functions deploy` stores functions through the platform API

## Goal

With only a platform token, the pinned CLI deploys, lists and deletes Edge Functions of a project created through the API, in both upload modes (Docker bundle and `--use-api`). The platform keeps exactly what was uploaded, so the next task can serve it. Nothing runs the functions yet.

## Context

- Read `AGENTS.md`, `docs/testing.md`, `docs/spec/projects.md`, `docs/decisions/0002-management-api-compatibility-is-the-product.md`, `docs/decisions/0010-platform-state-in-postgres.md`, `docs/decisions/0016-edge-runtime-version.md`, `docs/research/spike-1-cli.md`, and `spikes/cli-profile/FINDINGS.md` part 5 in full. The spike's stub implements every route this task needs, in memory: `spikes/cli-profile/stub/functions.go` and the routing in `spikes/cli-profile/stub/main.go`. Use it as the reference for what the CLI sends and expects, not as code to copy blindly (it is a spike).
- What the CLI 3.2.0 does (from the spike, verified by running it):
- Default mode bundles each function with Docker (image `public.ecr.aws/supabase/edge-runtime:v1.79.1`, a tag fixed in the CLI binary) and uploads the bundle as the whole request body, `Content-Type: application/vnd.denoland.eszip`, first four bytes `EZBR` followed by a brotli stream. Metadata is in the query string: `slug`, `name`, `entrypoint_path` (a `file:///` URL on the user's machine), `ezbr_sha256` (SHA-256 of the body including the magic), `import_map_path` when there is one.
- One function: `GET .../functions`, then `POST .../functions?slug=...` (new) or `PATCH .../functions/{slug}?...` (existing), no `PUT`. Two or more: each `POST` or `PATCH`, then one bulk `PUT .../functions`. `POST` on an existing slug is the CLI's duplicate path; read the stub for the status it expects.
- `--use-api` uploads sources as `multipart/form-data`: first a `metadata` part (JSON: `name`, `entrypoint_path`, `import_map_path`, `verify_jwt`, `static_patterns`), then one `file` part per source whose `filename` is the path relative to the CLI's working directory (`supabase/functions/withlib/index.ts`). Go's `Part.FileName()` drops the directory: read the `Content-Disposition` header directly. `POST .../functions/deploy?slug=...`, with `bundleOnly=true` when deploying two or more, then the bulk `PUT`.
- A second default-mode deploy of unchanged code is only the `GET`: the CLI compares its own `ezbr_sha256` with the list's. The list must echo it.
- Without Docker on the `PATH` the CLI falls back to `--use-api`.
- Uploaded names are untrusted. The CLI uploads a file imported from outside the working directory with a name starting with `../`. A name that is not local after cleaning (absolute, `..`, backslashes, empty segments that escape) and a slug that is not a valid slug are refused with 400 before anything is stored. Find the slug rule the CLI itself applies (in the CLI binary or its OpenAPI types) and use the same one.
- The platform state is Postgres (`internal/store`, migrations in `internal/store/migrations/`, audit written in the same transaction as the change, tests on a throwaway container through `internal/pgtest`). Every project route checks the token's user belongs to the project's organization and answers 404 otherwise (`docs/spec/projects.md`).
- The e2e suite runs the pinned CLI from `e2e/node_modules` (`e2e/src/cli.ts`) against a project the fixture creates through the API, in a temporary copy of `e2e/supabase` that it links. The host has Docker, so default mode works in the suite; on CI the bundler image has to be there too (see how `.github/workflows/` caches the CLI's shadow Postgres image, `CLI_SHADOW_POSTGRES_IMAGE` in `deploy/versions.env`, and how `scripts/env.sh` preloads it).
- This host is arm64 (2 cores, 11 GB). `make e2e` passes here. The bundler image is multi-arch.

## Scope

1. Store: a migration with the project's functions and what each deploy uploaded. Keep the eszip body byte for byte; keep a source upload as its files (workdir-relative path and bytes) plus `entrypoint_path` and `import_map_path`. Each function has a slug, name, version (bumped on each upload), status, `verify_jwt`, `ezbr_sha256` when there is one, `created_at`, `updated_at`. A deleted project's functions are gone or unreachable. Deploys and deletes go in the audit log in the same transaction, with the slug and the version, never the code.
2. API routes, behind the token and the organization check, only on a `healthy` project (409 otherwise, like `api-keys`): `GET /v1/projects/{ref}/functions`, `GET /v1/projects/{ref}/functions/{slug}`, `POST /v1/projects/{ref}/functions` (eszip body), `PATCH /v1/projects/{ref}/functions/{slug}`, `POST /v1/projects/{ref}/functions/deploy` (multipart, with and without `bundleOnly`), `PUT /v1/projects/{ref}/functions` (bulk) and `DELETE /v1/projects/{ref}/functions/{slug}` (what `functions delete` calls; check it). Answer shapes as the CLI decodes them (the stub has them). A body over 20 MiB is refused with 413 (our own limit, say so in the spec); an eszip body that does not start with `EZBR` gets 400.
3. Unit tests in `cmd/sibilla-api` for each route: authorization (another organization gets 404), the 400 cases (bad slug, `../` and absolute file names, missing magic), 413, 409 on a project that is not healthy, the duplicate-slug path, the version bump, and that `ezbr_sha256` is echoed.
4. `deploy/versions.env`: `EDGE_RUNTIME_IMAGE=supabase/edge-runtime:v1.79.1` (the runtime pin of decision 0016, used by the next task) and the CLI's bundler image pinned by digest, preloaded on the host for the suite like the shadow Postgres and cached in CI. A check in `make check` (a Go test is fine) fails when the tag of `EDGE_RUNTIME_IMAGE` differs from the `edge-runtime` tag inside the pinned CLI binary in `e2e/node_modules`; skip it with a clear message when the binary is not installed.
5. e2e: `e2e/supabase/functions/` with two small functions, one importing a sibling module and one importing a shared module under `supabase/functions/_shared/`. A new test file `e2e/test/functions.test.ts` checks that `functions deploy --yes` (default mode) exits 0 and `functions list` shows both functions with a version; that a second default-mode deploy of the same code uploads nothing (the versions do not move); that `functions deploy --use-api --yes` exits 0 and bumps the versions; that `functions deploy <one> --yes` after a change bumps only that function; that `functions delete <one>` removes it from the list; and that another user's token cannot list or deploy the project's functions (use the second user the console tests already create, or create one the same way).
6. `docs/spec/functions.md`: the routes, what is stored, the limits (size, names, the slug rule), what is not done yet (serving, JWT, secrets, `functions download`). `docs/testing.md`: the new tests and the bundler image.

## Out of scope

- Running or serving functions: no Edge Runtime in the project values, no change to the engine or the chart values. That is task 030.
- `functions download`, `functions serve`, import maps beyond storing their path, `static_patterns` beyond storing them.
- The console. HTTPS. The VM targets (`make vm-*`): this host is arm64 and has no KVM for the amd64 VM.
- `docs/vision.md`, `docs/roadmap.md`, `AGENTS.md`, decisions 0002, 0003 and 0014: do not edit them. If something there is wrong, say it in the report.

## Acceptance criteria

- [ ] `make e2e` passes twice in a row on this host with the new tests, the second on the running environment.
- [ ] Prove the no-op check can fail: one run where the list does not echo `ezbr_sha256` makes the second-deploy test fail; report the output.
- [ ] Prove the traversal refusal: a `curl` multipart upload with a file named `../../etc/x.ts` and one with a slug `../x` both get 400 and store nothing; show the commands and the answers.
- [ ] The stored eszip bytes of one function have the SHA-256 the CLI sent (show the query through `make env-*` tooling or a Go test against a real upload, your choice, and its output).
- [ ] No function source or bundle bytes appear in the API's logs or the audit log (show the check).
- [ ] `make check`, `make check-selftest`, `make platform-smoke` and `make env-smoke` pass; `git status --porcelain` is empty; `make env-down` leaves nothing behind.

## Verification

```sh
make check
make env-down; make env-up
make env-smoke
make e2e
make e2e
make platform-smoke
make check-selftest
make env-down
git status --porcelain
```

Commit as soon as `make e2e` passes once with the new tests, then keep committing as you fix things. Do not explore by hand in a kept cluster for long: write it into a script or a test. Before you stop, run `make env-down`. Keep at least 5 GB free on `/` (`df -h /` before pulling images). Never prune Docker globally (`docker builder prune`, `docker system prune`, removing images you did not pull in this task). Never touch the containers `app-server-1`, `app-postgres-1`, `app-caddy-1`, their images and volumes, or the GitHub Actions runner service on this host. If you are blocked (a decision only Marco can take, a broken host), stop and write it in the report: nobody can answer questions during the run.

## Report

In your final message: the output of both `make e2e` runs (the summary lines), the slug rule and where you read it, the status the CLI wants on a duplicate `POST`, the no-op proof, the traversal proof, the SHA-256 check, the log check, anything in this brief that was wrong, and anything surprising. Commit your work on the current branch with a short English subject. Do not push.

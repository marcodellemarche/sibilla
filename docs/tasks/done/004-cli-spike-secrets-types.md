# 004: CLI spike, part 4: `secrets`, `gen types` and the tenant probes on 443

## Goal

Prove or disprove that the unmodified official `supabase` command-line tool (CLI) 3.2.0 runs `secrets set`, `secrets list` and `gen types typescript --linked` against our stub, and find out what it needs from the per-project HTTPS host `https://<ref>.<project_host>` that `link` probes. When this is done, `spikes/cli-profile/verify-secrets-types.sh` runs all of it and reports per criterion.

This is a spike. A clear "it does not work, and here is exactly why" is a valid result.

## Context

Parts 1 to 3 live in `spikes/cli-profile/`. Read `FINDINGS.md` first. In short: the CLI works against our stub through `profile.yaml`; `link` and `db push` pass; a router on 5432 picks the project from the TLS server name; `relay -gen-cert` writes a self-signed certificate; `verify-db.sh` and `verify-routing.sh` show how to start `supabase/postgres:17.6.1.136` with TLS on.

The npm package `supabase@3.2.0` is a small launcher (`dist/supabase.js`) that starts a native binary from the platform package `@supabase/cli-linux-x64`. HTTP and TLS behaviour is the native binary's, not Node's. If `FINDINGS.md` says otherwise anywhere, correct it.

Facts read from the CLI source (`supabase/cli`, commit `4606333`, `apps/cli/src/commands/<command>/SIDE_EFFECTS.md`), never run by us. Treat them as leads and report any that are wrong:

- `secrets set NAME=VALUE ...` sends `POST /v1/projects/{ref}/secrets` with `[{name, value}]` and expects 201. It asks for consent (default No) before posting; `--yes` should cover it. Names starting with `SUPABASE_` are skipped with a warning.
- `secrets list` sends `GET /v1/projects/{ref}/secrets` and expects `[{name, value, updated_at?}]` where `value` is a digest, not the secret.
- `link` probes the tenant host `https://<ref>.<project_host>` with the service-role key as `apikey` and as `Authorization: Bearer`: `GET /rest/v1/` (it records the PostgREST OpenAPI `info.version` into `supabase/.temp/rest-version`), `GET /auth/v1/health` (GoTrue `version` into `gotrue-version`), `GET /storage/v1/version` (body into `storage-version`). Each probe is best effort, and a redirect counts as a failure.
- `gen types typescript --linked` generates types directly from the database only when `.temp/rest-version` exists and a database password resolves (`SUPABASE_DB_PASSWORD`). Otherwise it prints the body of `GET /v1/projects/{ref}/types/typescript` as is. If the direct path fails before introspection, it warns and falls back to that endpoint.

Upstream versions to report from the tenant stub, from the self-hosted stack `self-hosted/v0.8.4`: PostgREST `v14.18`, GoTrue `v2.197.0`, Storage `v1.89.12`.

Local facts: Docker 29.9.3, Go 1.27, Node 24. Ports below 1024 need root on this machine (`ip_unprivileged_port_start` is 1024), so serve 443 from a container that Docker publishes on `127.0.0.1:443`: a static Go binary (`CGO_ENABLED=0`) inside `busybox:1.37.0` is enough. `<anything>.sibilla.localhost` resolves to `127.0.0.1` on the host.

## Scope

Everything goes under `spikes/cli-profile/`.

1. Stub: `secrets` routes (in memory, per project) and `GET /v1/projects/{ref}/types/typescript` with a small fixed body, shaped from `https://api.supabase.com/api/v1-json`. A tenant mode, served over TLS, answering the three probes with the versions above and rejecting a wrong service-role key with 401.
2. `relay -gen-cert`: add the names given as DNS subject alternative names, since TLS clients check those and not the common name. A wildcard such as `*.sibilla.localhost` must work.
3. `verify-secrets-types.sh`: starts the stub, the tenant stub on `127.0.0.1:443`, one TLS-on Postgres container reached through the 5432 router from part 3; runs the criteria below in temporary directories with a temporary `HOME`; removes everything on exit, also on failure; prints one `PASS`, `FAIL` or `SKIP` line per criterion; exits non-zero if any failed.
4. `FINDINGS.md`: a part 4 section with what worked, what did not, every lead above that was wrong, and what the tenant host on 443 must offer for the CLI.

## Out of scope

- A real PostgREST, GoTrue or Storage; any other Supabase service.
- `functions deploy`: the next task.
- Editing `/etc/hosts`, installing a certificate into the system trust store, patching the CLI. If the CLI can only trust our certificate through one of these, that is a finding: leave the criterion failing and explain it.
- Any file outside `spikes/cli-profile/`.

## Acceptance criteria

- [ ] `verify-secrets-types.sh` runs from a clean checkout with only Go, Node, Docker and network access to the npm registry and Docker Hub.
- [ ] Criterion A: `secrets set FOO=bar BAZ=qux --yes` exits 0, and the stub received both names and values. `secrets list` then exits 0 and shows both names.
- [ ] Criterion B: before any successful probe, `gen types typescript --linked` exits 0 and prints the stub's fixed body, and the stub logged `GET .../types/typescript`.
- [ ] Criterion C: `link` with the tenant host serving an untrusted self-signed certificate exits 0. `verify-secrets-types.sh` prints whether each of the three version files was written.
- [ ] Criterion D: with the same certificate trusted through a mechanism the CLI itself honours (an environment variable, a flag or a config entry; find out which), `link` writes the three version files with the stub's versions.
- [ ] Criterion E: after D, `gen types typescript --linked` with `SUPABASE_DB_PASSWORD` exits 0, its output contains a table created by a migration, and the stub logged no `GET .../types/typescript` for that run.
- [ ] Criterion F: the stub logs have no `UNHANDLED` line, or each one is listed and explained in `FINDINGS.md`.
- [ ] `verify.sh`, `verify-db.sh` and `verify-routing.sh` still pass.
- [ ] No container is left after any script, pass or fail.
- [ ] No secrets, certificates, `node_modules` or build output committed.
- [ ] `gofmt -l spikes/cli-profile` prints nothing; `go vet ./...` passes in `stub/` and `relay/`; `go test -race ./...` passes in `relay/`.

If a criterion cannot be met, do not weaken it or work around it. Leave it failing and explain it in `FINDINGS.md`.

## Verification

```sh
gofmt -l spikes/cli-profile
(cd spikes/cli-profile/stub && go vet ./...)
(cd spikes/cli-profile/relay && go vet ./... && go test -race ./...)
bash spikes/cli-profile/verify.sh
bash spikes/cli-profile/verify-db.sh
bash spikes/cli-profile/verify-routing.sh
bash spikes/cli-profile/verify-secrets-types.sh
docker ps -a --filter name=sibilla-spike- --format '{{.Names}}'   # prints nothing
```

## Report

In your final message: the line for each criterion, how the CLI can be made to trust our certificate (or why it cannot), and the three most important things added to `FINDINGS.md`. Commit your work on the current branch with a short English subject. Do not push.

# 002: CLI spike, part 2: `db push` against a real Postgres

## Goal

Prove or disprove that the unmodified official `supabase` command-line tool (CLI), version 3.2.0, can run `db push` against a stock Postgres container that it reaches as `db.<ref>.sibilla.localhost:5432`, using only a profile file and the stub Management API from part 1. Find out exactly how it connects: TLS or plain, which server name it sends, which user, and which Management API calls it makes. When this is done, `spikes/cli-profile/verify-db.sh` runs all of it and reports per criterion.

This is a spike. A clear "it does not work, and here is exactly why" is a valid result.

## Context

Part 1 is done and lives in `spikes/cli-profile/`: a Go stub of the Management API (`stub/`), `profile.yaml`, `verify.sh` and `FINDINGS.md`. Read `FINDINGS.md` first. What it established:

- The CLI accepts a YAML profile with a plain `http://` `api_url` and talks only to it. `projects list` and `link --project-ref <ref>` exit 0 against the stub.
- `link` decodes responses against the schemas of `https://api.supabase.com/api/v1-json`; a missing required field fails it. Shape every new stub response from that spec.
- Node's fetch honours `HTTPS_PROXY`/`HTTP_PROXY` even for loopback, so `NO_PROXY` must list `127.0.0.1`. `npx -y` stalls behind a closed proxy, so `verify.sh` installs the pinned CLI once with npm and runs `node .../dist/supabase.js`.
- `link` writes `supabase/.temp/` including `pooler-url`, built from the stub's pooler response.

Facts read from the CLI source (`supabase/cli`, commit `4606333`), never run by us. Treat them as leads and report any that are wrong:

- The database host is built from the profile as `db.<ref>.<project_host>`, port 5432, user `postgres`. It is not taken from an API response.
- `db push` calls `POST /v1/projects/{ref}/cli/login-role` only when no database password is given, then connects to Postgres directly. A password can be given with `--password` or `SUPABASE_DB_PASSWORD`.
- `db push` records applied migrations in `supabase_migrations.schema_migrations`, so a second push with no new file changes nothing.
- The CLI may use the pooler connection string saved by `link` instead of the direct host. If it does, that is a finding.

Upstream image: `supabase/postgres:17.12.0.000` (from the official self-hosted stack, release 0.8.4). Run it unmodified, through its own entrypoint, with `POSTGRES_PASSWORD` set. Whether `db push` needs anything the upstream compose file mounts next to it (role or schema init scripts) is part of what you find out; take those files from `supabase/supabase` at tag or commit you name in `FINDINGS.md`, never edit the image.

Local facts: Docker 29.9.3, Go 1.27 and Node 24 are installed. Port 5432 is free on this machine. `<anything>.sibilla.localhost` resolves to `127.0.0.1` without configuration.

## Scope

Everything goes under `spikes/cli-profile/`, next to part 1.

1. `relay/`: a Go program, standard library only, listening on `127.0.0.1:5432` and forwarding every connection byte for byte to the Postgres container's published port. It never changes the bytes. For each connection it logs whether the client opened with an `SSLRequest`, a GSSAPI request or a plain startup message, and, if a TLS ClientHello follows, the server name (SNI) it carries, or `no SNI`. It exists to observe what the CLI sends; it also tells us whether routing port 5432 by server name is possible later.
2. Stub: add `POST /v1/projects/{ref}/cli/login-role` (and only what `db push` turns out to need), shaped from the spec. The login role it returns must really exist in the container: `verify-db.sh` creates it.
3. `verify-db.sh`: starts the Postgres container (a unique name starting with `sibilla-spike-`, published on a random or fixed high port on `127.0.0.1`), the relay and the stub; runs the CLI in a temporary directory with a temporary `HOME`; removes the container and stops everything on exit, also on failure; prints one line per criterion (`PASS`, `FAIL` or `SKIP` plus the reason) and exits non-zero if any failed. It must not change `verify.sh`'s behaviour; both scripts must pass.
4. `FINDINGS.md`: add a section for part 2 with what worked, what did not, every lead above that was wrong, the relay's observations, and any request the stub did not expect.

If the CLI refuses to connect without TLS, enable TLS in Postgres through configuration only (a self-signed certificate generated at run time into the temporary directory, never committed) and report it. Do not change the CLI's TLS settings.

## Out of scope

- Two projects and routing between them on one 5432: the next task. This one uses one project.
- The pooler (Supavisor), `gen types`, `secrets set`, `functions deploy`, Studio, any other Supabase service.
- Editing `/etc/hosts`, patching the CLI or the image, or rewriting traffic. Needing one is a finding, not a step.
- Any file outside `spikes/cli-profile/`.

## Acceptance criteria

- [ ] `verify-db.sh` runs from a clean checkout with only Go, Node, Docker and network access to the npm registry and Docker Hub.
- [ ] Criterion A: after `link`, `db push` with `SUPABASE_DB_PASSWORD` set and one migration that creates a table exits 0, and the table exists (checked with `psql` inside the container).
- [ ] Criterion B: a second `db push` with no new migration exits 0 and applies nothing.
- [ ] Criterion C: the relay logged the CLI's connections; `verify-db.sh` prints the first-message type and the SNI it saw.
- [ ] Criterion D: without a password, `db push` with a second migration exits 0 through `cli/login-role`, and the stub logged that call. If the CLI never calls it, the criterion fails and `FINDINGS.md` says what it did instead.
- [ ] Criterion E: the stub log has no `UNHANDLED` line, or each one is listed and explained in `FINDINGS.md`.
- [ ] Criterion F: A behaves the same with `HTTPS_PROXY`/`HTTP_PROXY` pointing at a closed port and `NO_PROXY` covering `localhost`, `127.0.0.1` and `.sibilla.localhost`.
- [ ] `bash spikes/cli-profile/verify.sh` still passes.
- [ ] No container is left running after either script, pass or fail.
- [ ] No secrets, certificates, `node_modules` or build output committed.
- [ ] `gofmt -l spikes/cli-profile` prints nothing; `go vet ./...` passes in `stub/` and `relay/`.

If a criterion cannot be met, do not weaken it or work around it. Leave it failing and explain it in `FINDINGS.md`.

## Verification

```sh
gofmt -l spikes/cli-profile
(cd spikes/cli-profile/stub && go vet ./...)
(cd spikes/cli-profile/relay && go vet ./...)
bash spikes/cli-profile/verify.sh
bash spikes/cli-profile/verify-db.sh
docker ps -a --filter name=sibilla-spike- --format '{{.Names}}'   # prints nothing
```

## Report

In your final message: the line for each criterion, whether the CLI used TLS and which SNI it sent, the three most important things added to `FINDINGS.md`. Commit your work on the current branch with a short English subject. Do not push.

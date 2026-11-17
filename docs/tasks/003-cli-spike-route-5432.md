# 003: CLI spike, part 3: two projects on one port 5432, routed by server name

## Goal

Prove or disprove that one listener on port 5432 can serve the databases of two projects, choosing the project from the TLS server name (SNI) the client sends, while TLS stays end to end between the client and each project's Postgres. When this is done, `spikes/cli-profile/verify-routing.sh` runs the unmodified `supabase` command-line tool (CLI) 3.2.0 and `psql` against two Postgres containers behind that listener and reports per criterion.

This is a spike. A clear "it does not work, and here is exactly why" is a valid result.

## Context

Parts 1 and 2 live in `spikes/cli-profile/`. Read `FINDINGS.md` first. What they established:

- The CLI talks to our stub Management API through `profile.yaml` (`project_host: sibilla.localhost`). `link` and `db push` work against it.
- `db push` dials `db.<ref>.<project_host>:5432` as `postgres`; the host comes from the profile, not the API. `SUPABASE_DB_PASSWORD` skips `cli/login-role`. A `supabase/config.toml` must exist.
- The CLI opens with a PostgreSQL `SSLRequest`. If the server answers `S`, it sends a TLS ClientHello whose SNI is `db.<ref>.<project_host>` and does not verify the certificate. If the server answers `N`, it falls back to plaintext with a warning.
- `relay/` forwards one listener to one upstream, logs the first message and the SNI, and can write a self-signed certificate (`-gen-cert`). `verify-db.sh` shows how to start `supabase/postgres:17.6.1.136` with TLS on through server settings only.

What the router must do with a connection, as we expect it to work (part of the spike is checking it):

1. Read the first 8 bytes. If they are an `SSLRequest`, answer `S` to the client itself.
2. Read the ClientHello and take the SNI from it. Find the project whose database host is that name. No SNI or an unknown name: log it and close.
3. Connect to that project's Postgres, send it an `SSLRequest`, expect `S`, forward the ClientHello unchanged, then copy bytes both ways. The router never terminates TLS and never sees credentials or queries.
4. A plain startup message (no TLS): answer with a PostgreSQL `ErrorResponse` saying that TLS with a server name is required, then close. Never hang.

`psql` from the same image sends SNI by default (`sslsni=1` in libpq) when given a host name. Run it from the image with `--network host`, with `host=db.<ref>.sibilla.localhost hostaddr=127.0.0.1`, so the name is sent without relying on name resolution inside the container.

Local facts: Docker 29.9.3, Go 1.27 and Node 24 are installed. Port 5432 is free. `<anything>.sibilla.localhost` resolves to `127.0.0.1` on the host.

## Scope

Everything goes under `spikes/cli-profile/`.

1. `relay/`: add a routing mode instead of a second program, so the protocol parsing stays in one place. With one or more `-route <server name>=<host:port>` flags it routes by SNI as described above; without them it behaves exactly as today. Tests over real sockets for: routing two names to two fake upstreams, unknown name, missing SNI, plain startup getting an `ErrorResponse`.
2. Stub: a third project whose ref has no route, for criterion C. Nothing else unless the CLI needs it.
3. `verify-routing.sh`: starts two TLS-on Postgres containers (names starting with `sibilla-spike-`, each with its own password and its own certificate for its own host name), the stub and the router on `127.0.0.1:5432`; runs the criteria below in temporary directories with a temporary `HOME`; removes everything on exit, also on failure; prints one `PASS`, `FAIL` or `SKIP` line per criterion and exits non-zero if any failed.
4. `FINDINGS.md`: a part 3 section with what worked, what did not, every expectation above that was wrong, and what this means for Sibilla's front door on 5432.

## Out of scope

- Terminating TLS in the router, or any certificate a client must trust.
- PostgreSQL direct TLS (`sslnegotiation=direct`, a ClientHello as the very first bytes): log it as such and close. Note in `FINDINGS.md` whether anything we ran tried it.
- The pooler, `gen types`, `secrets set`, `functions deploy`, any other Supabase service.
- Editing `/etc/hosts`, patching the CLI or the image. Needing one is a finding, not a step.
- Any file outside `spikes/cli-profile/`.

## Acceptance criteria

- [ ] `verify-routing.sh` runs from a clean checkout with only Go, Node, Docker and network access to the npm registry and Docker Hub.
- [ ] Criterion A: with each project linked in its own working directory, `db push` with that project's `SUPABASE_DB_PASSWORD` exits 0 for both, and each migration's table exists only in its own project's container.
- [ ] Criterion B: the router logged, for every CLI connection, the SNI and the upstream it chose, and no connection went to the wrong upstream.
- [ ] Criterion C: `link` and `db push` for the project with no route: `db push` exits non-zero within 30 seconds and the router logged the unknown name. `FINDINGS.md` quotes the CLI's error.
- [ ] Criterion D: `psql` with `sslmode=disable` gets the router's `ErrorResponse` text and exits non-zero within 10 seconds.
- [ ] Criterion E: `psql` with default settings reaches each project through the router and reads a value that only that project has.
- [ ] `verify.sh` and `verify-db.sh` still pass.
- [ ] No container is left after any of the three scripts, pass or fail.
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
docker ps -a --filter name=sibilla-spike- --format '{{.Names}}'   # prints nothing
```

## Report

In your final message: the line for each criterion, the three most important things added to `FINDINGS.md`, and anything in the expected router behaviour above that turned out wrong. Commit your work on the current branch with a short English subject. Do not push.

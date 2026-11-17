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

## Part 2: `db push` against a real Postgres

Run on 2026-11-16 with `supabase` 3.2.0, `supabase/postgres:17.6.1.136` unmodified (the image the self-hosted stack release `self-hosted/v0.8.4` actually pins; the `17.12.0.000` in our earlier research was wrong), stub on 127.0.0.1:18321, relay on 127.0.0.1:5432 forwarding to the container published on 127.0.0.1:45432, the container's own default init (`POSTGRES_PASSWORD` only, no compose-adjacent mounts). `bash spikes/cli-profile/verify-db.sh` covers everything below, including a second run against a TLS-enabled container.

Result: it works. `db push` dials `db.sibillafirstprojecta.sibilla.localhost:5432` as user `postgres`, applies migrations into `supabase_migrations.schema_migrations`, and a second push reports the database as up to date. Against the container as it ships (TLS off) the CLI silently falls back to plaintext after the server refuses TLS; with TLS on (criterion C2) it connects with TLS, sends the host name as SNI, and does not verify the server certificate.

### Criteria

| | Result |
|---|---|
| A `db push` with `SUPABASE_DB_PASSWORD`, one migration, exits 0, table exists | PASS |
| B second push exits 0, applies nothing, "up to date" | PASS |
| C relay logged first message and SNI | PASS, see below |
| C2 push against TLS-enabled Postgres, SNI logged | PASS, SNI: db.sibillafirstprojecta.sibilla.localhost |
| D no password: `cli/login-role` minted and used | PASS |
| E no `UNHANDLED` line in the stub log | PASS |
| F same with `HTTPS_PROXY`/`HTTP_PROXY` at a closed port and full `NO_PROXY` | PASS |
| `gofmt -l`, `go vet` (stub and relay) | PASS |
| no `sibilla-spike-` container left running | PASS, removed on exit |

### What the relay saw

The CLI's connections (one TCP probe, then the pool: several per push) open with `SSLRequest`, the Postgres container answers `N` (it ships with `ssl = off`), and the CLI downgrades to a `plain startup (protocol 3.0)` message, i.e. it connects in plaintext, printing the stderr warning `Connected to db.sibillafirstprojecta.sibilla.localhost without TLS: the TLS connection failed or was rejected. Set PGSSLMODE=require (or verify-full) to refuse unencrypted connections.` (CLI source `db-connection.sql-pg.layer.ts`: prefer = try TLS, then plaintext; warning printed on the downgrade, exit code still 0).

Criterion C2 settles the server-name question with a TLS-enabled container (self-signed certificate generated at run time, `ssl=on` plus the cert and key paths as server settings, the CLI's TLS settings untouched). With TLS offered, the CLI sends `db.sibillafirstprojecta.sibilla.localhost` as the ClientHello SNI, exactly the host it dialed. It does not verify the server certificate: the certificate is self-signed and nothing anywhere is told to trust it, yet `db push` connects and exits 0, because with no `sslmode` configured the CLI's `sslConfigsFor` uses TLS without verification (its comment in `db-connection.sql-pg.layer.ts` spells out that `prefer`/`require`/unset never verify).

Consequences for routing 5432: with TLS on, per-project routing by server name works, because the SNI arrives before any authentication and names the project (`db.<ref>.<host>`). On plaintext there is nothing to route by: the first payload is a startup message that names no host. And on the default settings the CLI never insists on either: when the server refuses TLS it silently falls back to plaintext (the warning above), so a plaintext front door keeps working.

### Fact-check of the brief's leads

- Right: the database host is `db.<ref>.<project_host>`, port 5432, user `postgres`, from the profile, not from an API response.
- Right: `db push` calls `POST /v1/projects/{ref}/cli/login-role` only without a password (`SUPABASE_DB_PASSWORD` or `--password` skips it entirely: the stub saw the call exactly once, on criterion D only), and the stub's `loginRoleResponse` shape follows the v1-json spec (`role`, `password`, `ttl_seconds` all required at 201).
- Corrected: the lead said `db push` calls `cli/login-role` and then connects "to Postgres directly", which reads as a direct-host-only flow. What actually happens: with a password the CLI connects as `postgres` on the direct host with no Management-API help at all; without one it mints the login role and connects with that, and the whole flow works over the plain direct host (the pooler is never involved while the direct host answers the TCP probe).
- Right in spirit: with a password it never calls login-role, it just authenticates as `postgres`.
- Right: migrations are recorded in `supabase_migrations.schema_migrations`, so the second push is a no-op.
- Extra requirement the brief did not mention: since the connector resolves the remote target to "linked" (via `supabase link`), the CLI runs `checkDbConfig` over `config.toml` before any connection, so a `supabase/config.toml` must exist even for `db push --remote` alone. We ship an inline two-liner `[db.migrations] schema_paths = []` (and `enabled = true` by default: an empty `schema_paths` does not affect the classic-migrations flow either way).
- The pooler URL saved by `link` is never used by `db push` when the direct host is reachable: the `tcpReachable` probe answers first and the CLI never fetches `config/database/pooler` on this path, confirming the brief's "if it does, that is a finding" stays negative.
- The remote mutation consent (`applying migrations to a hosted project`) is printed (e.g. `Confirmed by --yes: Apply 1 migration on project first ...`); `--yes` covers it, as the brief's criteria assume.

Migration application flow is driven by migration files under `supabase/migrations/` with a strict filename convention `YYYYMMDDHHMMSS_name.sql`; a fresh directory linked to a database that already has applied versions must contain those same files or the CLI refuses with `DbPushMissingLocalError` ("local migrations directory does not contain all remote versions"), which the F criterion initially hit by reusing a fresh workdir against the shared container with already-pushed versions. Keeping the local directory in sync with what was pushed matters.

### What `db push` runs end-to-end (requests to the stub)

```
POST /v1/projects/{ref}/cli/login-role     201   (only without a password)
```

No other new route. The rest of the push is between the CLI and Postgres, plus (outside the stub) `link` writes `supabase/.temp/pooler-url` etc., unchanged from part 1. Two `db push` calls (with, without password), each opening a probe plus pool connections, logged by the relay as `SSLRequest` → `server refused TLS` → `plain startup`. `psql` inside the container confirms both tables and the two rows in `supabase_migrations.schema_migrations`.

### Security-relevant behaviour worth keeping

- A `POST /v1/.../cli/login-role` response returns a role and a plaintext password: on the real platform it mints a temporary Postgres role. Our control plane gets to decide whether this is acceptable for its own database. In the spike, the role the server mints must match an existing Postgres role, since we hand the CLI a password and expect authentication to succeed; a real implementation would create (and schema-wise: reset) that role itself.
- `db push` applies SQL files to the linked project's database using only `SUPABASE_ACCESS_TOKEN` and `db.<ref>.<host>:5432` reachability (no password needed once `cli/login-role` is implemented): in other words, control-plane access grants database write access, matching the hosted platform's model, but worth calling out for our threat model.
- The CLI warns on plaintext but does not refuse (`PGSSLMODE=require` would). Proxy rules from part 1 hold identically on the DB path (criterion F).

### What this means for Sibilla

- A single Postgres container per project, reachable as `db.<ref>.<project host>:5432`, is enough for `db push`, with zero changes to the image or the CLI. No TLS needed to start; TLS is only needed if we ever want per-project routing by SNI.
- The Management API for `db push` is two routes more than part 1's four (`cli/login-role` when the user has no password, `config/database/pooler` never on the direct path).
- Port 5432 must be the front door per project (or today: for the one project); routing by server name needs TLS on that port, which C2 shows the CLI supports without any TLS configuration of its own.
- The login-role contract is minimal and stateless enough (`role` + `password` + `ttl_seconds`) that a real control plane can implement it per request.

```sh
bash spikes/cli-profile/verify.sh    # part 1 criteria
bash spikes/cli-profile/verify-db.sh # part 2 criteria
```

`verify-db.sh` prints one PASS/FAIL line per criterion, removes its container and relay/stub on exit (also on failure), and leaves nothing behind. `SIBILLA_SPIKE_KEEP=1` keeps the temporary workdir for inspection. Needs Docker, Go, Node and npm registry access on the first run; it reuses the same pinned CLI and stub build.

## Part 3: two projects on one port 5432, routed by server name

Run on 2026-11-16 with `supabase` 3.2.0, two `supabase/postgres:17.6.1.136` containers with TLS on (one self-signed certificate each, for `db.sibillafirstprojecta.sibilla.localhost` and `db.sibillasecondproject.sibilla.localhost`), stub on 127.0.0.1:18321, and the relay in routing mode on 127.0.0.1:5432. `bash spikes/cli-profile/verify-routing.sh` covers everything below.

Result: it works. One listener on 5432 serves both projects, picks the project from the TLS server name, and TLS stays end to end: the router answers the `SSLRequest` itself, then hands the ClientHello to the upstream untouched, so it never holds a key and never sees credentials or queries. `db push` and `psql` both reach the right database without any TLS configuration of their own and without trusting anything.

### Criteria

| | Result |
|---|---|
| A `db push` with each project's password exits 0 for both, each migration table only in its own container | PASS |
| B the router logged the SNI and the chosen upstream for every CLI connection, none to the wrong one | PASS, 2 routed connections |
| C `link` works for the unrouted project, `db push` exits non-zero within 30s, the router logged the unknown name | PASS, exits 1 in 0s |
| D `psql` with `sslmode=disable` gets the router's `ErrorResponse` and exits non-zero within 10s | PASS, exits 2 in about 1s |
| E `psql` with default settings reads each project's own value through the router | PASS |
| `gofmt -l`, `go vet` (stub and relay), `go test -race` (relay) | PASS |
| `verify.sh` and `verify-db.sh` still pass | PASS |
| no `sibilla-spike-` container left after any script | PASS |

### What the router log shows

```
conn 2 from 127.0.0.1: first message: SSLRequest, ClientHello SNI: db.sibillafirstprojecta.sibilla.localhost, upstream 127.0.0.1:47432
conn 4 from 127.0.0.1: first message: SSLRequest, ClientHello SNI: db.sibillasecondproject.sibilla.localhost, upstream 127.0.0.1:47433
conn 6 from 127.0.0.1: first message: SSLRequest, ClientHello SNI: db.sibillathirdprojecta.sibilla.localhost, no route for this server name, closing
conn 7 from 127.0.0.1: first message: plain startup (protocol 3.0), closing: this port needs TLS and the server name of a known project
```

The CLI's probe connection opens and closes without sending anything (logged as `no first message: EOF`); the pooled connections are the two routed lines.

### The CLI error for an unknown server name (criterion C)

```
{"target":{"kind":"linked","project_ref":"sibillathirdprojecta","project_name":"third","environment":"production"},
 "_tag":"Error","error":{"code":"DbConnectError","message":"failed to connect to postgres: failed to connect to `host=db.sibillathirdprojecta.sibilla.localhost user=postgres database=postgres`: server error (FATAL: this port needs TLS and the server name of a known project (SQLSTATE 28000))"}}
```

Note what happened there: the router closed on the unknown name right after the ClientHello, so the CLI's TLS stack never got a handshake. The CLI retried in plaintext (`prefer` semantics from part 2), the router answered that with the `ErrorResponse`, and the CLI reported the `ErrorResponse` text. So the "no route" and "TLS required" paths are not separately visible from the CLI, only in the router log. Exit code 1, well under the 30 second limit.

That is why the refusal text is `this port needs TLS and the server name of a known project` rather than something about TLS alone: the user reading it may have sent a perfectly good TLS handshake with a name that has no route, and a message that only mentions TLS points them at the wrong problem.

### What was wrong or incomplete in the brief's expectations

- Step 3 of the expected flow says the router connects to the upstream after reading the SNI. It has to read the whole ClientHello first, not only the SNI: the hello is forwarded unchanged, so it must be buffered in full before the upstream connection is opened. The router therefore buffers up to 128 KiB, and it reads TLS records until the first handshake message is complete.
- The brief says "no SNI or an unknown name: log it and close". Closing is not enough on its own: the client has already been told `S`, so it sends a ClientHello into a closed socket and falls back to plaintext. That is what criterion C sees, and it costs the client a second round trip. It works, but it means an unrouted name reaches the router twice per `db push`. Answering the ClientHello with a TLS alert (`unrecognized_name`) would be cleaner and would keep the CLI on the TLS path; the spike does not do it, and it is not needed to pass.
- Plain startup needs the ErrorResponse, but closing with unread bytes in the socket turned the close into a TCP reset and the `ErrorResponse` was sometimes discarded before the client read it. The router now drains the rest of the startup message (up to 64 KiB) before writing the error and closing.
- A read with no deadline let a client hold a socket and a goroutine forever by sending nothing, or an `SSLRequest` and then nothing. Everything before the byte pump now shares one 10 second deadline on the client and on the upstream, cleared just before piping so a long query is not mistaken for a stall. Both stalls are unit tests with a shortened deadline.
- Server names are compared case-insensitively and without a trailing root dot, on both sides: the `-route` flag is normalized when it is parsed and the SNI when it is looked up. `DB.One.Sibilla.LocalHost.` routes the same as `db.one.sibilla.localhost`.
- The `ErrorResponse` length field covers the message including its own 4 bytes but not the type byte; the first version was one byte long and every client rejected the message.
- `psql` from the image with `sslmode=disable` sends no SNI at all, as expected, so it cannot reach the `ErrorResponse` through the SNI path. Criterion D passes because a plaintext startup is refused before any routing happens.
- A project ref must be exactly 20 lowercase letters. The first third-project ref was 21 and `link` failed locally with `LinkBranchNotLinkedError` ("refs are exactly 20 lowercase letters"), before any request. Worth knowing for the stub and for the real API.
- Direct TLS (`sslnegotiation=direct`) was not attempted by anything we ran: neither the CLI nor `psql` with `sslmode=require` uses it. The router detects it (first byte `22`, TLS record type handshake) and logs it as such, then closes. The unit tests cover that path with a synthetic ClientHello.

### What this means for Sibilla's front door on 5432

- Routing by server name on a shared 5432 is viable and needs no certificate a client must trust, because nothing terminates TLS: the client's own TLS session is with the project's Postgres. The router is a byte pump with a parser for the first two messages.
- The router still has to answer `SSLRequest` itself, which means it owns the first two messages of every connection. That is the whole cost: it must parse a ClientHello (we need the SNI extension only) and buffer it before forwarding.
- Plaintext on 5432 is refused rather than downgraded. Part 2 showed the CLI silently falls back to plaintext when TLS is refused; here it cannot, because a startup message names no project. A plaintext front door per project would need a port per project, or a pooler-style protocol that carries the project in the user name.
- `psql` works through it unchanged (`host=` plus `hostaddr=` sends the name without needing DNS inside the container), so the console can hand out one connection string per project that differs only in the host name.
- The upstream must itself offer TLS. The router refuses to continue when an upstream answers `N`, rather than downgrading, so a project's Postgres has to run with `ssl=on` behind this listener.
- Unknown names are a routing decision, not an authentication one: the router knows every project's database host name, and nothing else about the projects. Names arrive from the client, so the comparison has to be case-insensitive and dot-tolerant, as DNS itself is.

```sh
bash spikes/cli-profile/verify-routing.sh
```

Same shape as the other two: one PASS/FAIL line per criterion, temporary directory and temporary `HOME`, both containers and both processes removed on exit (also on failure), non-zero exit on any failure. `SIBILLA_SPIKE_KEEP=1` keeps the workdir.

## Part 4: `secrets`, `gen types` and the tenant probes on 443

Run on 2026-11-17 with `supabase` 3.2.0, stub on 127.0.0.1:18321 (plain HTTP), tenant stub over TLS published on `127.0.0.1:443` from a `busybox:1.37.0` container (the host cannot bind below 1024 without root), and one TLS-on Postgres behind the part 3 router on 5432. `bash spikes/cli-profile/verify-secrets-types.sh` covers everything below.

Result: it works. `secrets set`, `secrets list` and the fixed-body `gen types` path need only Management API routes. The tenant probes on 443 fail silently against an untrusted certificate and succeed with `NODE_EXTRA_CA_CERTS`, which is the mechanism the CLI itself honours (zero CLI-side TLS flags exist). With the versions on disk and a database password, `gen types` introspects the database directly and never calls the types endpoint.

### Criteria

| | Result |
|---|---|
| A `secrets set FOO=bar BAZ=qux --yes`, then `secrets list`, both exit 0 and both names show up | PASS |
| B `gen types typescript --linked` prints the stub's fixed body, stub logged the types call | PASS |
| C `link` with an untrusted certificate on 443 exits 0, no version file written | PASS |
| D certificate trusted via `NODE_EXTRA_CA_CERTS`: all three version files with the stub's versions | PASS |
| E after D, `gen types` with `SUPABASE_DB_PASSWORD` introspects the database, no types call | PASS |
| F no `UNHANDLED` line in the stub log | PASS |
| `gofmt -l`, `go vet` (stub, relay), `go test -race` (relay) | PASS |
| `verify.sh`, `verify-db.sh`, `verify-routing.sh` still pass | PASS |
| no `sibilla-spike-` container left after any script | PASS |

### How the CLI can trust our certificate

`NODE_EXTRA_CA_CERTS=<cert.pem>` is the mechanism the CLI honours, and it needs nothing outside its own environment: the native binary is Bun compiled, and Bun's runtime loads that variable into its CA set at startup, so every CLI HTTP call, including the tenant probes, trusts it. There is no flag and no `profile.yaml` entry for extra CAs. The verify script also runs the same trust through `SSL_CERT_FILE` alone (extra line D2, not a criterion): it works too, and it replaces the whole trust set rather than adding to it, so `NODE_EXTRA_CA_CERTS` stays the better answer. Installing the certificate into the system trust store is out of scope, per the brief.

With no trust at all the probes are best effort, each one fails, and `link` still exits 0: it prints nothing about it.

### Fact-check of the brief's leads

- Right: `secrets set` sends `POST /v1/projects/{ref}/secrets` with `[{name, value}]` and expects 201, and the consent prompt is covered by `--yes` (it prints `Confirmed by --yes: Set 2 secrets on project ...`).
- Wrong in one detail: the spec, not the CLI, allows `updated_at` to be optional in the list response; the CLI decodes only `name` and `value`. Our stub sends all three, and the list shows `value` as a digest with `name` sorted alphabetically.
- Right: names starting with `SUPABASE_` never leave the client. `secrets set SUPABASE_SKIPPED=1 OK=2 --yes` prints `Env name cannot start with SUPABASE_, skipping: SUPABASE_SKIPPED` on stderr, exits 0, and the stub receives one POST with only `OK`. The v1-json spec also rejects the prefix server-side (`pattern: "^(?!SUPABASE_).*"`), so both layers enforce it.
- Right: `secrets list` sends `GET /v1/projects/{ref}/secrets` and expects `[{name, value, updated_at?}]`, `value` is a digest. The CLI prints the digest digest as received, no client-side hashing.
- Right: `link` probes the tenant host three times with the service-role key as `apikey` and as `Authorization: Bearer`, and each probe is best effort.
- Right: each probe parses one field, `info.version` from the PostgREST OpenAPI body, `version` from the GoTrue health JSON, and the whole raw text body for Storage. Our stub returns JSON for the first two and plain text for Storage.
- Extra detail: the CLI adds the `v` prefix to the PostgREST and Storage versions when the probe answer does not start with one (`tagForServiceVersion` in the CLI source), so the stub can serve `14.18` and the file still reads `v14.18`.
- Right: the probes only run when the api-keys call succeeds, since the service key they authenticate with comes from it.
- Right: `gen types typescript --linked` generates types directly from the database only when `.temp/rest-version` exists and `SUPABASE_DB_PASSWORD` resolves, otherwise it prints the body of `GET /v1/projects/{ref}/types/typescript` as is. One inaccuracy in the lead: the types endpoint answer is JSON, not the raw types text. `TypescriptResponse_Output` in the spec is `{"types": string}`, and a plain-text answer is a decode error the CLI reports as `GenTypesUnexpectedStatusError` with the whole body in the message, followed by a non-zero exit. The stub has to wrap the fixed body in a `types` field.
- Right: when the direct path fails before introspection (say the database is unreachable), the CLI warns and falls back to the types endpoint; that fallback is how we first saw the plain-text mistake above.

### Side effects on disk

`link` writes `rest-version`, `gotrue-version` and `storage-version` into `supabase/.temp/` alongside its usual files, only when the probes succeed. `db push` (used by criterion E's setup) applies the migration before the direct type generation.

### What the tenant host on 443 must offer for the CLI

- TLS on 443, since the CLI dials `https://<ref>.<project_host>` with no port. The certificate must match the host name through its subject alternative names (the common name is ignored), so a wildcard such as `*.sibilla.localhost` per project host works; part 2's `-gen-cert` had only the common name, so the router's it-worked-anyway result came from the CLI never verifying that certificate, and here verification is the whole point of criterion D.
- The three probes must accept the service-role key as `apikey` or as `Authorization: Bearer`, and answer exactly: an OpenAPI JSON document with `info.version` at `/rest/v1/` (PostgREST's root), a health JSON with `version` at `/auth/v1/health` (GoTrue), and the raw version text at `/storage/v1/version` (Storage).


### What this means for Sibilla

- The Management API needs two more routes for these commands: `GET/POST/DELETE /v1/projects/{ref}/secrets` and `GET /v1/projects/{ref}/types/typescript`. Both are stateless enough to implement directly (per-project, in-memory or DB-backed for secrets; a forwarded pg-meta introspection for types).
- The types endpoint must return `{"types": <the types text>}` exactly, since the CLI decodes against the official spec.
- A failed probe only means a missing version pin: the CLI treats any non-2xx or TLS error as "skip this version file", and `link` still exits 0.
- Trusting the platform's own wildcard certificate is a user-side one-liner, `NODE_EXTRA_CA_CERTS`, so a self-hosted install can hand out one `.env` line per environment; no CLI patch, no flag, no config entry.

```sh
bash spikes/cli-profile/verify-secrets-types.sh
```

Same shape as the others: one PASS/FAIL line per criterion, temporary directory and temporary `HOME`, the tenant stub, the Postgres container and both local processes removed on exit (also on failure), non-zero exit on any failure. `SIBILLA_SPIKE_KEEP=1` keeps the workdir. The tenant stub runs inside `busybox:1.37.0` publishing `127.0.0.1:443`, since ports below 1024 need root on the host (`ip_unprivileged_port_start` is 1024), and the build uses `CGO_ENABLED=0` because the BusyBox shell cannot exec a glibc-dynamic binary from this host.

## Part 5: `functions deploy` in both modes, and running what it uploads

Run on 2026-11-17 with `supabase` 3.2.0, the stub on 127.0.0.1:18321, and the unmodified `supabase/edge-runtime:v1.77.9` for serving. `bash spikes/cli-profile/verify-functions.sh` covers everything below.

Result: it works in both modes. The CLI bundles two functions with Docker and uploads them as `EZBR` bodies, then `--use-api` uploads the same two as multipart sources, and the upstream Edge Runtime serves all four results with no change to the CLI and no change to the image. A second default-mode deploy makes no upload at all.

### Criteria

| | Result |
|---|---|
| A `functions deploy --yes` default mode exits 0, one upload per function with the logged content type and first bytes | PASS |
| B `functions deploy --use-api --yes` exits 0, multipart upload with both functions' sources, sibling module included | PASS |
| C a second default-mode deploy of unchanged functions exits 0, only the list call, both skipped | PASS |
| D the Edge Runtime serves both functions from the default-mode uploads, each expected text | PASS |
| E the same from the `--use-api` uploads | PASS |
| G one container per project serving both `--use-api` functions by path | PASS |
| G2 the same from the default-mode eszip uploads, through `maybeEszip` | PASS |
| F no `UNHANDLED` line in the stub log | PASS, no line |
| K a `../`-relative upload name and slug are refused with 400 | PASS |
| `gofmt -l`, `go vet` (stub, fnprep), `go test -race` (relay) | PASS |
| `verify.sh`, `verify-db.sh`, `verify-routing.sh`, `verify-secrets-types.sh` still pass | PASS |
| no container or volume left behind, pass or fail | PASS, see below |

### The bundler image the CLI pulls

`public.ecr.aws/supabase/edge-runtime:v1.79.1`, from ECR Public, not Docker Hub and not GHCR. The CLI's registry order is ECR, then `ghcr.io/supabase/edge-runtime`, then `supabase/edge-runtime` on Docker Hub, and the first candidate answers, so the other two are never tried. The tag is baked into the CLI binary: `strings node_modules/@supabase/cli-linux-x64/bin/supabase | grep edge-runtime` prints `supabase/edge-runtime:v1.79.1`, which comes from `FROM supabase/edge-runtime:v1.79.1 AS edgeruntime` in the CLI's own `apps/cli/src/shared/services/Dockerfile`. So the version the CLI bundles with is not the version the self-hosted stack runs (`v1.77.9`), and it is not configurable through `config.toml` in the default (legacy) state mode; `SUPABASE_INTERNAL_IMAGE_REGISTRY=docker.io` is the only override that keeps it on Docker Hub.

That matters for us: a `functions deploy` on a Sibilla install pulls a 731 MB image from a public registry we do not control, at a tag the CLI decides. Sibilla's console or installer can pre-pull it, but it cannot pin it without also pinning the CLI.

### The CLI's own calls, in order

Default mode, two functions:

```
GET  /v1/projects/{ref}/functions                 200   list, to compare ezbr_sha256
POST /v1/projects/{ref}/functions?slug=plain&name=plain&entrypoint_path=file%3A%2F%2F%2F…%2Findex.ts&ezbr_sha256=…
                                                  201   body: the EZBR bytes, whole request body
POST /v1/projects/{ref}/functions?slug=withlib&…  201
PUT  /v1/projects/{ref}/functions                 200   bulk update, only the status is checked
```

`--use-api`, two functions:

```
GET  /v1/projects/{ref}/functions                 200
POST /v1/projects/{ref}/functions/deploy?slug=plain&bundleOnly=true    201   multipart
POST /v1/projects/{ref}/functions/deploy?slug=withlib&bundleOnly=true  201   multipart
PUT  /v1/projects/{ref}/functions                 200
```

A second default-mode deploy of unchanged code is one `GET …/functions` and nothing else.

Single-function deploys differ in a way the brief did not mention:

- `functions deploy plain --yes` (default mode) does `GET`, then `PATCH /v1/projects/{ref}/functions/plain?entrypoint_path=…&ezbr_sha256=…` with the EZBR body, and no `PUT`.
- `functions deploy plain --use-api --yes` does `GET`, then `POST …/functions/deploy?slug=plain` **without** `bundleOnly`, and no `PUT`. With two or more functions every upload carries `bundleOnly=true` and the metadata is persisted by the final `PUT` instead.

So the stub needs both `POST` (create) and `PATCH` (update), the `bundleOnly` query parameter, and the bulk `PUT`, and it has to answer `POST /functions` with 200 rather than 201 when the slug already exists: that is the CLI's duplicate-slug path, which turns a create into an update.

### The two upload shapes

- Default mode: the whole request body is the bundle, `Content-Type: application/vnd.denoland.eszip`, first four bytes `EZBR`, the rest a brotli stream. Every metadata field travels in the query string: `slug`, `name`, `entrypoint_path` (a `file:///` URL on the host), `ezbr_sha256`, and `import_map_path` when there is one. The `ezbr_sha256` is the SHA-256 of the compressed body including the magic, and it is what the up-to-date check compares against the list response.
- `--use-api`: `multipart/form-data` with one `metadata` part (JSON: `name`, `entrypoint_path`, `import_map_path`, `verify_jwt`, `static_patterns`) and one `file` part per source. Part names are the source's path anchored at the workdir, `supabase/functions/withlib/index.ts` and `supabase/functions/withlib/answer.ts`, not the bare file name. That is why the stub reads the `filename` parameter of the `Content-Disposition` header directly: Go's `multipart.Part.FileName()` applies `filepath.Base` and loses the directory, which silently collapsed both files into `index.ts` and `answer.ts` on the first try.

### Serving what was uploaded: one container per project

Upstream does not run one Edge Runtime per function. The self-hosted stack `self-hosted/v0.8.4` runs one container with `start --main-service /home/deno/functions/main`, and that main service (`docker/volumes/functions/main/index.ts` in `supabase/supabase` at that tag) reads the function name from the first path segment and creates a worker for it with `EdgeRuntime.userWorkers.create({ servicePath, ... })`. The spike does the same: `spikes/cli-profile/fnmain/index.ts` is that file trimmed to path routing, with the JWT and JWKS checks out (the brief puts secrets and JWT verification out of scope). One container, one `start`, both functions reachable as `/plain` and `/withlib`.

The runtime needs nothing else from us:

- The router is the `--main-service`, so `start --main-service /service` with no `--main-entrypoint`: the directory holds `index.ts`, which is the entrypoint the runtime looks for. A file named `main.ts` there fails with `could not find an appropriate entrypoint`.
- A source tree works as a worker `servicePath`, one directory per function. The runtime resolves relative imports inside it, so `withlib/index.ts` importing `./answer.ts` just works, provided the directory keeps the workdir-relative layout the CLI uploaded.
- An eszip works as a worker too, through `maybeEszip`: `EdgeRuntime.userWorkers.create({ servicePath: "", maybeEszip: <bytes>, ... })`. That is what makes the default-mode uploads servable without ever unpacking them into a directory.
- `poolKey` is required for the eszip path. Without it the pool key defaults to `servicePath`, which is empty for an eszip worker, so every function reuses whichever worker was created first: the first version of the router answered `/withlib` with `plain`'s text. With `poolKey: <slug>` each function gets its own worker.
- The other options the spike passes: `memoryLimitMb: 256`, `workerTimeoutMs: 400000` (above the 150 s request idle timeout, as upstream comments), and `envVars` with `SUPABASE_FUNCTION_SLUG`. `noModuleCache`, `importMapPath`, `staticPatterns`, `permissions` and `context` exist and the spike does not need them.
- `edge-runtime unbundle --eszip` exists and is not needed: the runtime serves the eszip directly.

`fnprep` is a small Go program under `spikes/cli-profile/fnprep/`, the only place that needs `github.com/andybalholm/brotli` (pinned at `v1.2.0`), because the Go standard library has no brotli decoder. It reads the stub's uploads and writes one prepared project per mode: the main service, `functions/<slug>.eszip` for the bundled mode (magic stripped, brotli decompressed), the uploaded source tree unchanged for the API mode, and a `run.json` naming the mount, the functions root and the mode. `verify-functions.sh` reads `run.json` and starts one container per mode. It picks the last upload per mode and slug, so a redeploy replaces the earlier one.

### Uploaded names are untrusted

The stub writes every uploaded file under its own directory, and those names come from the client. The CLI's own docs say an import outside the workdir but inside the git root still uploads, with a `../`-relative name, so a stub that joins the name naively writes outside the directory it meant to write in. The stub refuses any name that is not local (`filepath.IsLocal` on the cleaned, slash-normalized name) with a 400 and a log line, and does the same check on `slug` before the slug becomes a directory name. `verify-functions.sh` criterion K sends a file named `../../../etc/escaped.ts` and a slug of `../escape` and expects both refused. A real functions service has to do the same, and before it stores or serves anything: the names are what the runtime later resolves imports against, so a traversal is both a write escape and a way to make one function read another function's sources.

### Facts that were wrong or incomplete in the brief

- "It may also call `PUT`" is not conditional: the bulk `PUT` happens on every deploy of two or more functions, in both modes. A single-function deploy never sends it.
- "Then it creates or updates each function with `POST` or `PATCH`, after `GET`" is right for the default mode but not for `--use-api`, which creates and updates through `POST …/functions/deploy` only, in both the single and the multiple case.
- The multipart file part names are workdir-relative paths, not bare names, and the `metadata` part is the first part of the body.
- The Edge Runtime tag the CLI bundles with (`v1.79.1`) is not the tag the self-hosted stack pins (`v1.77.9`), and the CLI's tag is not settable from `config.toml` in legacy state mode.
- The Edge Runtime has no path routing of its own: `start --main-service <dir>` with several subdirectories fails with `could not find an appropriate entrypoint`. Routing is the main service's job, which is what upstream's `main/index.ts` does with `EdgeRuntime.userWorkers.create`.
- `--use-api`, `--use-docker` and `--legacy-bundle` really are mutually exclusive, and the error is local: `if any flags in the group [use-api use-docker legacy-bundle] are set none of the others can be`.
- A stopped Docker daemon does fall back to `--use-api`: with a `PATH` that has `node` but no `docker`, `functions deploy --yes` prints `WARNING: Docker is not running` and uploads the sources, exit 0.
- The bundled body is not only "the bytes `EZBR` followed by a brotli-compressed eszip": it is exactly that, and the `ezbr_sha256` query parameter is the SHA-256 of those bytes including the magic, which the stub has to echo back in the list response for the second deploy to be a no-op.
- `project_id` in `config.toml` decides the names: the Deno cache volume `supabase_edge_runtime_<sanitized project_id>` and the network `supabase_network_<sanitized project_id>`. Both are created and neither is removed by the CLI, so `verify-functions.sh` removes them on exit. `sanitizeProjectId` keeps `[a-zA-Z0-9_.-]`, replaces other runs with `_`, strips leading `_.-`, and caps the result at 40 characters.

### What this means for Sibilla

- A functions service in Sibilla has to be both halves: the five Management API routes above (list, create, update, bulk update, deploy) and a runtime per project that starts the Edge Runtime on what was uploaded. The two halves can share the storage but not the code path: the bundled body and the source tree are different inputs.
- We can accept both upload shapes, and we should, because `--use-api` is the one that works without Docker on the user's machine, and it carries readable sources that we could store and re-serve. The bundled shape carries only the eszip, which we can serve but not inspect.
- The version mismatch is a real decision, not a detail: if we serve `v1.77.9` while the CLI bundles with `v1.79.1`, the eszip format and the runtime's module resolution have to stay compatible across those two versions. The spike only shows it works for two trivial functions. Either we pin the CLI (and then also the bundler tag) or we let the runtime lag the bundler.
- Serving functions is one Edge Runtime container per project, the way upstream does it: a main service that routes by path and creates one worker per function. There is no deploy API in the image, so the "deploy" step is entirely ours: write the bytes where the runtime can read them, then restart or re-point the container.
- Both upload shapes fit that one container. The source tree becomes one worker directory per function; the eszip goes through `maybeEszip` and needs no directory at all, only a `poolKey` per slug. We do not have to choose a storage shape because of the runtime.
- The router is a file we ship, starting from upstream's, so the JWT checks in it are a decision and not a given. The spike removes them; a real functions service needs them back, because otherwise anyone who can reach the tenant host runs any function.
- Because the router decides the path, we also decide the public shape: `/functions/v1/<slug>` on the tenant host, or the bare `/<slug>` the spike uses. Upstream's router takes the first path segment, so a prefix means stripping it in the router.

```sh
bash spikes/cli-profile/verify-functions.sh
```

Same shape as the other four: one PASS/FAIL line per criterion, a temporary directory and a temporary `HOME`, non-zero exit on any failure. It needs Go, Node, Docker and network access to the npm registry and to ECR Public on the first run, since the CLI pulls the bundler image. It removes every container it started, the CLI's Deno cache volume and the CLI's Docker network on exit, also on failure (checked by running it with a deliberately wrong expected text). `SIBILLA_SPIKE_KEEP=1` keeps the workdir.

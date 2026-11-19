# Status

Last updated: 2026-11-19.

## Where we are

Phase 0 (re-analysis) is done and approved. Phase 1 (repository and plan) is done. Spike 1 passed and Marco gave the go on 2026-11-17 (summary in `research/spike-1-cli.md`). Spike 2 (engine) is done, summary in `research/spike-2-engine.md`. Marco chose k3s with the community operator (decision 0008). Images can be pinned per project, so tenants can be upgraded one at a time. Spike 3 (Studio) passed, summary in `research/spike-3-studio.md`. All three spikes are done. The harness is done: `make check` (with a self-test that proves deliberate breaks fail), a local environment, `make e2e` with the CLI, supabase-js and Mailpit, and CI on GitHub Actions running the same two commands. Milestone 1 has started.

| Item | State |
|---|---|
| Phase 0 re-analysis | done |
| Repository, docs, decisions 0001 to 0007 | done |
| Spike 1, part 1: profile, `projects list`, `link` | done, passed, see `spikes/cli-profile/FINDINGS.md` |
| Spike 1, part 2: `db push` against a real Postgres | done, passed, the CLI sends `db.<ref>.<host>` as server name when Postgres offers TLS |
| Spike 1, part 3: two projects on one 5432 | done, passed: a router reads the server name and passes TLS through to each project's Postgres |
| Spike 1, part 4: `secrets`, `gen types`, tenant probes on 443 | done, passed: the CLI trusts our certificate through `NODE_EXTRA_CA_CERTS` (or `SSL_CERT_FILE`) |
| Spike 1, part 5: `functions deploy` in both modes | done, passed: one stock Edge Runtime per project serves both upload shapes |
| Spike 1 go or stop | go, 2026-11-17 |
| Spike 2, part 1: two projects on k3d with the community operator | done: ready in about a minute, unmodified operator, 0.9 to 1.2 GiB per idle project, no network isolation between namespaces, see `spikes/engine/FINDINGS.md` |
| Spike 2, part 2: supabase-js and an upgrade from 0.8.3 to 0.8.4 | done, passed: every supabase-js check before and after, data kept, 32 s not ready |
| Engine choice | k3s with the community operator, decision 0008 (2026-11-17) |
| Spike 2, part 3: images pinned per project, one project upgraded at a time | done, passed: the `pod` overlay pins images per project and survives reconciles; upgrading one project left the other's pods untouched |
| Spike 3: stock Studio per project behind the console | done, passed: one Studio host per project behind our proxy, no second login, no credential in the browser. A path under the console host does not work without rebuilding the image |
| Platform API language | Go, decision 0009 |
| Harness, task 010: `make check` and a Go skeleton | done: gofmt, go vet, staticcheck, shellcheck, go test; `make check-selftest` proves six deliberate breaks fail with the file named |
| Harness, task 011: local environment | done: `make env-up`, `env-status`, `env-project-create`, `env-project-delete`, `env-smoke`, `env-down`; k3d with the operator 0.8.4 and Mailpit, projects on `<name>.sibilla.localhost:18000`, magic link mail through Mailpit |
| Harness, task 012: end-to-end suite | done: `make e2e` creates a project, the CLI pushes migrations (`--remote`, not `--db-url`, in CLI 3.2.0), supabase-js covers magic link through Mailpit, REST with row-level security, storage, Realtime; a permissive policy makes the REST and Realtime tests fail with who saw what |
| Platform state, engine driver, cluster permissions | Postgres (decision 0010), Helm SDK (decision 0011), RBAC plus admission policy (decision 0012) |
| Milestone 1, task 014: platform store | done: `internal/store` in Postgres 17.10 with users, organizations, members, quotas, projects, tokens (hash only), audit in the same transaction; quota holds under concurrency; an explicit `SystemActor`; tests on a throwaway container through `internal/pgtest` |
| Milestone 1, task 015: engine | done: `internal/engine` creates, reads and deletes a project through the Helm SDK 4.3.1; readiness from the `Project` condition, the pods and the Jobs; `Create` refuses a failed or half-done release; pins embedded from `deploy/versions.env` by the `deploy` package; `make engine-test` against the local environment |
| Milestone 1, task 016: platform in the local environment | done: `make env-up` runs the platform Postgres and the `sibilla-api` image (distroless, pinned by digest) in `sibilla-system`, `api.sibilla.localhost`; `admin bootstrap`; `GET /v1/organizations` with tokens; the API's account reads secrets only in project namespaces, enforced by RBAC plus an admission policy (decision 0012) |
| Milestone 1, task 017: project routes and the reconciler | done: `GET`, `POST`, `DELETE /v1/projects`, `GET /v1/projects/{ref}/api-keys` (legacy and new keys, `reveal=true`), the storage and pooler config `link` reads; a reconciler in the API drives `creating` and `deleting` through the engine with a 15 minute deadline; spec in `docs/spec/projects.md` |
| Milestone 1, task 018: the CLI against the platform | done: `deploy/dev/cli-profile.yaml`; the pinned CLI lists and links a project created through the API; every project in the local environment and the e2e suite is created and deleted through `POST` and `DELETE /v1/projects`, no Helm outside the operator; the e2e suite has 10 tests |
| Milestone 1, task 019: the 5432 router and TLS on every project's Postgres | done: `cmd/sibilla-router` computes the project from the TLS server name (`db.<ref>.<domain>`) and passes the TLS stream through, with no cluster access and no state; plaintext gets a Postgres `ErrorResponse`; the engine writes a self-signed certificate per project and the values turn `ssl` on through the `singleDatabase.pod` overlay, no image change; the CLI links, pushes and lists with no `--remote <url>` and no port-forward; 12 e2e tests |
| Milestone 1, task 020: `cli/login-role`, `secrets`, `gen types` | done: `db push` with only a platform token through a five-minute login role the API mints as `supabase_admin`; `secrets set/list/unset` in a Secret in the project's namespace, listed as SHA-256 digests; `gen types typescript` from the project's postgres-meta; no database password left in the e2e suite or the env scripts; 14 e2e tests |
| Milestone 1, task 021: `db pull` | done: `db pull --remote` on a linked project with only a platform token and no new route; the CLI's shadow Postgres image is pinned by digest and preloaded, and so is the platform database image now; 15 e2e tests |
| Milestone 1, task 022: login roles out of pulls | done: the platform mints one fixed role, `cli_login_postgres`, which the CLI's diff engine excludes from pulled migrations by exact name; a mint reuses the role and rotates its password; the e2e pull test checks the migration for `cli_login` and none is there |
| Harness, task 013: CI | done: GitHub Actions on the private `marcodellemarche/sibilla`, `check` on every push (about 30 s), `e2e` on `main`, pull requests and by hand (about 14 min); a gofmt break and an RLS break each fail with the cause in the log |

## Next

1. Task 023: the console, sign-in, organizations, projects and access tokens (decision 0014). In progress (`model-b`).
2. Task 024: each project's Studio behind the console session, on its own host (spike 3).
3. One install command on a fresh server, and the end-to-end suite against it (the milestone 1 exit criterion).

## Open questions

| Question | Who decides | Current lean |
|---|---|---|
| License | Marco | Apache-2.0, same as most of upstream |
| Edge Runtime version: follow the CLI's bundler tag or the self-hosted stack's | planner, before milestone 2 | undecided; they differ today (`v1.79.1` and `v1.77.9`) |

## Implementer comparison

Default is `model-b`; some tasks go to `model-b-pro`. One row per task.

| Task | Model | Review rounds | Checks green on first run | Wall time | Notes |
|---|---|---|---|---|---|
| 001 | `model-b` | 1 | yes | 35 min + 3 min | Solid first pass, added an strace check nobody asked for (useful). Review found 6 small points: a hard strace dependency, two criteria that could not fail, a port clash with `supabase start`. All fixed in one round. |
| 002 | `model-b-pro` | 2 | yes | 40 min + 17 min + 2 min | One more attempt was lost to a network outage (45 min timeout, no changes) and rerun. First pass answered everything except the main question: Postgres refused TLS so no server name was seen, and the relay would have deadlocked on the TLS path. Also flagged that our research had the wrong Postgres pin. |
| 003 | `model-b` | 1 | yes | 5 min + 2 min | Fast and correct on the hard part (protocol details, found and fixed two real bugs on its own). Review asked only for a pre-handshake timeout, case-insensitive names and a clearer refusal message. |
| 004 | `model-b-pro` | 1 | yes | 27 min + 4 min | Good result, but the final message was empty and a few FINDINGS claims came from reading, not running (one was wrong). Review also caught a readiness race in the scripts since task 002 that made `verify-db.sh` fail about half the time. |
| 005 | `model-b` | 1 | yes | 29 min + 17 min | Strong pass. The one wrong conclusion (one runtime per function) came from not checking how upstream runs functions; the review pointed at upstream and Model B proved one runtime per project. Also fixed a path traversal in the stub's upload handling and a cleanup bug nobody asked about. |
| 007 | `model-b` | 1 | no | 90 min (timed out after committing) + 43 min | Committed before the timeout this time. First version had a check that could not fail and a port-forward bug that looked like data loss; both fixed in one round. Planner corrected one untested claim in FINDINGS. |
| 008 | `model-b-pro` | 1 | yes | 58 min + 13 min | Good analysis of the operator code. One check could not fail (a jsonpath that never iterated pods), fixed in one round. |
| 009 | `model-b` | 1 | no | 80 min (model endpoint went down) + 77 min (model error at the end, work committed) + 50 min | Two runs cut by the model service, not by the task. Review found a SQL check that could not fail and a misleading table check; planner added the console cookie scope finding. |
| 010 | `model-b` | 1 | yes | 22 min + 10 min | Clean first pass, the self-test is good. The review round (a checksum mismatch message, a stale comment) ended with no output and no change; planner applied the two fixes. |
| 011 | `model-b-pro` | 1 | yes | 136 min + about 90 min (one hung run, one cut by a reboot) | Good first pass. Review found four real points (stale mail in the smoke, inotify after a reboot, network on every command, saved value lost on a failed restore). The second run spent an hour on a timing theory for a GoTrue `invalid format` error that was a missing `@` in its own address; planner stopped it, fixed that and an image list read only on its first line. |
| 012 | `model-b` | 0 | yes | 66 min | Best run so far: seven tests green on the first full run, proved the RLS and Realtime tests can fail and fixed a Realtime check that could not, caught that the brief's `--db-url` flag does not exist. Planner fixed two minor points (dependencies not reinstalled on a lockfile change, unused exports) instead of a review round. |
| 014 | `model-b` | 1 | yes | 70 min + 45 min (hung, no output) + 3 min | Solid store with real concurrency and audit tests; it proved each named test can fail. Review was about who may act: a zero actor passed every check, a project could skip `deleting`, anyone could revoke a token. All fixed in 3 minutes once the hung run was restarted. |
| 013 | `model-b-pro` | 0 | no | 90 min (timed out after committing) | Found two real problems on the runner (disk full during the image import, the CLI dropping JSON on stdout inside CI) and proved both breaks. Planner replaced hand-written cache hashes, which would have failed CI on every change to the Makefile or the pins, with `hashFiles`, and squashed out a binary committed by mistake. |
| 015 | `model-b` | 1 | yes | 50 min + 21 min (my watchdog stopped it by mistake) + 35 min | Found that the Helm SDK takes the namespace from its settings, not from `Install.Namespace`. Review: a failed pod of a retried Job would mark a project failed forever, and `Create` took a failed install for a created project. The 418 proof caught a bug it had just introduced. Note for the API: the operator deletes finished Jobs after 30 s, so a failed Job is visible only briefly; the API needs its own deadline for creating. |
| 016 | `model-b-pro` | 2 | yes | 75 min + 35 min + 33 min | Good deployment work (generated database secret, registry for fast rebuilds). Round 1: the account could read every secret in the cluster and the negative check used `read`, not a verb, so it could not fail; build tags were invented, with a made-up story. Round 2: the account could bind itself the project role anywhere and delete foreign namespaces; it proved both by reading the real database password, then closed them with an admission policy. |
| 017 | `model-b` | 0 | yes | 105 min | Clean, careful work: the restart test found two real bugs (the engine read Helm history before the RoleBinding existed, and a half-done install stayed in creating until the deadline) and fixed them. Refused `db_pass` rather than accept and ignore it. It also edited `status.md` and `handoff.md`, which are the planner's; the edits were right and kept. |
| 018 | `model-b-pro` | 0 | yes | 100 min (stopped by a session end during its last from-scratch run, after committing) | Good work, all checks green on its own run. Planner fixed four small points instead of a review round: the refused-token test also accepted a network error, so it passed with the API down; `project-delete` said "gone" on any API error; `env-status` did not fail on an unhealthy project; a dead stub function. |
| 019 | `model-b` | 0 | yes | 180 min | Strong work: read the operator source to learn the overlay is a strategic merge whose `args` replace the operator's, found the key permission rule by trying four modes, caught that a bare `--remote` is what targets the linked project (the brief was wrong), proved the routing can fail with a deliberately wrong router, and guarded host port 5432 in CI and `env-up`. One breach: on a 92% full disk it ran `docker builder prune -f`, which clears the build cache of every project on the host. |
| 020 | `model-b` | 0 | yes | 95 min | Very good: tried the brief's plan on the pinned image first and found it wrong (`postgres` is not a superuser and cannot grant itself, so the API connects as `supabase_admin`), read the CLI binary for the exact request body, read postgres-meta's source for the route, proved the push uses the minted role, and wrote the new database reach into decision 0012. Planner fixed one point: `read_only` set only `default_transaction_read_only`, which a session can turn off, so it is now refused with 400. |
| 021 | `model-b-pro` | 0 | yes | 130 min + 40 min (planner stopped it after a network change) | Good investigation: read the CLI for the request body, the diff engine and the shadow image digest, found the migration drift guard before running, and found that the platform database image was never preloaded. It took the 504s of a cluster with stale DNS for load and reran on the same cluster; planner recreated the environment. It reported the `cli_login` roles in the pulled migration as harmless, which they are not for a user. |
| 022 | `model-b-pro` | 0 | yes | 75 min | Precise: found the two exclusion lists in the CLI binary (a glob for the legacy differ, exact names for pg-delta), proved in a probe container that dropping and recreating the role breaks an open session while `alter role` does not, and proved the stricter test fails on the old code. Planner added the one-role race to the spec's limits. |

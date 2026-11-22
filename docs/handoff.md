# Handoff

Written 2026-11-22, at the end of the review of milestone 2 and of task 033 (HTTPS). Milestones 1 and 2 are closed and on `main`, and every public host is HTTPS.

## HTTPS on every public host (task 033, 2026-11-22)

Decision 0018, brief `docs/tasks/done/033-https.md`, built by the planner (Claude Opus) straight on `main`. Every host answers on 443 through k3s's Traefik, port 80 only redirects (a `HelmChartConfig` for Traefik), and the `TLSStore` default serves the Secret `sibilla-tls` in `sibilla-system`. Two sources, exactly one at install: `--tls-cert`/`--tls-key` (a wildcard for `*.<domain>` and `*.studio.<domain>`, checked by `install.sh`, becomes the default certificate) or `--acme-email` (cert-manager v1.21.3, Let's Encrypt production, HTTP-01; one certificate for the platform hosts as the default, and one per project for `<ref>.<domain>` and `<ref>.studio.<domain>` requested by the project's Ingress through `SIBILLA_TLS_ISSUER`). The console cookie is `Secure` (`SIBILLA_CONSOLE_SECURE_COOKIES=true`), the Studio cookies already followed the scheme.

Verified, from scratch each time: on the arm64 server, `make check` all PASS and `make e2e` 47 of 47 on the local environment (cert-manager with the CA issuer); on this amd64 machine, `make vm-e2e` 47 of 47 twice (install with `--tls-cert`/`--tls-key`, the second run on the final scripts) and `make e2e` 47 of 47 on the local environment. By hand: plain HTTP to the console answers 301 to `https://`, and curl without the local CA refuses the certificate.

Not verified: the ACME exchange with Let's Encrypt. It needs a public domain whose records point at a server with ports 80 and 443 open, which is Marco's to provide. The local environment runs the same cert-manager path with a CA issuer instead, so only the issuer differs.

Things to know:

- The local CA is `.cache/local-env/ca.crt`, kept across `env-down`. curl needs `--cacert`, Node and the CLI `NODE_EXTRA_CA_CERTS`; `e2e/run.ts` restarts itself with it.
- The local environment answers on 18443; 18000 only redirects. An environment created before this change fails `env-up`'s health check: `make env-down` first.
- `env.sh` now raises `fs.inotify.max_user_instances` before it creates the cluster, through a throwaway privileged container of the k3s image: with the other project's kind cluster holding root's 128 instances here, k3s died with "too many open files" before the node existed.
- OpenSSL 1.1 (the arm64 server) refuses `-addext basicConstraints` next to its default config's own; the scripts pass a config of their own to `openssl req`.

## Milestone 2 review and merge (2026-11-22)

The planner (Claude Opus) reran the verification of pull request 2 itself and merged it into `main` with a merge commit. On the arm64 server, from scratch on the PR head: `make check` all PASS, `make e2e` 44 of 44. On this amd64 machine, from scratch on the fixed head: the same. The review fixed, on `milestone-2` before the merge:

- `database/query` (behind `execute_sql`) answered a uuid as an array of 16 numbers: pgx decodes it to `[16]byte`. Every value JSON cannot carry (uuid, interval, bytea, ...) is now the text Postgres prints for it, arrays element by element; the MCP e2e checks a uuid.
- The row limit and the 30 s statement timeout answered "cannot run the SQL ...: " with nothing after it; they now say which limit hit (400).
- `GET /internal/functions-sync` read every function's files from the platform database on each 2 s poll before comparing the revision; it now decides "unchanged" from the metadata and the secrets first.
- The functions main service imported `jsr:@panva/jose@6`, a moving range resolved at pod start; pinned to `6.2.15`.
- The MCP e2e claimed the CLI sees the applied migration but only checked that some remote history existed; it now looks for that migration's version, and checks the refused read-only insert left no row.

Not changed, worth knowing: `read_only` on `database/query` is a convenience, not a boundary (the same token can send `read_only: false`); a function's `entrypoint_path` is not validated by the API, so a sidecar could resolve a directory outside its version directory, inside the project's own pod; the sync route is reachable on `api.<domain>` behind its 160-bit token; the functions main service fetches `jose` from JSR when its pod starts, so a server with no outbound network cannot serve functions yet.

## Milestone 2 run (branch `milestone-2`, finished)

The unattended planner run ("longrun m2") that built milestone 2 on `milestone-2`, with Marco's rules in `~/.local/state/longrun/m2/ANSWERS.md`. Tasks 029 to 032, one each, briefs in `docs/tasks/done/`. What it learned and left:

Disk, found in cycle 6: the first `env-up` of pi's run tripped the kubelet's hard eviction (`nodefs.available<5%`) during the image import, which needs about 15 GB more than the steady state while k3d's tarball and containerd's copy coexist; the kubelet then garbage-collected the freshly imported images and left the operator `Pending` on the `disk-pressure` taint. The space had gone into Docker's build cache, about 21 GB, all of it from our own three Dockerfiles: `COPY . .` sends the whole checkout (no `.dockerignore`), about 0.9 GB per API build. The planner removed only those entries, by id (`docker builder prune -f --filter id=<id>` for each `[build 5/6] COPY . .`, `go build -C cmd/sibilla-*`, `COPY --from=build` and `local source for context` record unused for over an hour), never a global prune, and the dangling `sibilla-api` images; free space went from 22 GB to 39 GB. Follow-up worth a small task: a `.dockerignore` (at least `.cache`, `e2e/node_modules`, `dist`, `.git`) so each build stops adding about a gigabyte of cache.

Choices made alone in cycle 5 (reversible): the `database/query` one-statement limit is documented, not fixed (fixing it means the simple protocol when there are no parameters, a small follow-up task if Marco wants it); in the 032 brief, signing-key and API-key ids are version 8 UUIDs from a SHA-256 of the ref and the key's identity, the legacy keys keep `id` equal to their name, and the HS256 key is reported as `previously_used` because it no longer signs but is still accepted.

Choices made alone in cycle 3 (reversible): the worker pool key is slug, version and a digest of the secrets (decision 0017 has an update), because a worker's environment is fixed when it starts; the MCP task covers the `account`, `database`, `development` and `functions` groups only, the rest (`docs`, `debugging`, `branching`, `storage`, `notebooks`, `feedback`) is out.

Follow-ups noticed, not done: the API logs every sync poll (one line per project every 2 s), which will be noisy with many projects; projects created before task 030 have no sync token and no Edge Runtime until something reinstalls them (nothing does today).

Things learned in this run:

- `docker pull repo:tag@digest` stores the image without its tag, and `docker tag` refuses a target that holds a digest. `ensure_host_image` in `scripts/env.sh` handles both: the pin is pulled, and tagged with the reference the client asks for only when that differs.
- `functions delete` needs `--yes` under `--agent yes`.
- An orphaned `tail -f` of the earlier `arm64` longrun's log was spinning a full core since 2026-11-20; the planner killed it. If the host feels slow, look for leftovers like that first (`ps -eo pid,etime,pcpu,args --sort=-pcpu | head`).
- pi tends to rerun the whole verification sequence (about 45 minutes here) more than once. Tell it the planner reruns it, and give it a timeout that leaves room for its report.
- The repository's commits carry no trailers (`AGENTS.md`), whatever a harness suggests.
- `make env-up` on this host spends about 17 minutes importing images into the node; a whole verification sequence takes about 50 minutes.
- A test killed by a timeout leaves `sibilla-pgtest-*` Postgres containers running (they are ours, from `internal/pgtest`); remove them.
- When waiting on pi, do not use `pgrep -f` on a pattern that also appears in the waiting command itself: it matches itself and never ends.

## What happened before (to 2026-11-21)

- Task 027, milestone 1 exit: `make vm-e2e` builds the bundle, boots a fresh Ubuntu VM, installs with `install.sh --domain vm.sibilla.localhost`, runs the whole suite against it (`SIBILLA_E2E_TARGET=vm`, `e2e/src/target.ts`) and destroys the VM. Verified by the planner twice in a row, 26 of 26 each. The pinned Ubuntu image is kept in `.cache/vm-base` of the main checkout. The local `make e2e` rerun failed once in `env-up` (operator not ready in 10 minutes) on a host with load average 26; Marco closed the task on the VM runs. If it fails again on an idle host, look at it.
- Task 026: `make dist` builds `dist/sibilla-<git describe>.tar.gz` (our three images as one archive, the pinned k3s and helm binaries, both charts, the manifests, `SHA256SUMS`); `scripts/install.sh` runs on a fresh Ubuntu 24.04 server and installs k3s with a kubelet resolv.conf that drops the host's search domains, imports the images, installs the operator and the platform, bootstraps the admin and prints the URLs. `make vm-up`/`vm-install`/`vm-smoke`/`vm-down` try it on a throwaway QEMU VM at `sibilla.127.0.0.1.sslip.io` (host ports 2222, 18080, 5432, 6443). `deploy/platform.yaml` and `deploy/mailpit.yaml` moved out of `deploy/dev/` and now carry `__PLACEHOLDER__`s that `scripts/manifests.sh` fills for both the local environment and a server. The operator chart ships in `deploy/charts/` with `OPERATOR_CHART_SHA256`, like the project chart. `docs/install.md` has the install; `docs/testing.md` the VM targets.
- Task 025: Studio per project on `<ref>.studio.sibilla.localhost:18000`, proxied by the API (decision 0014, update) after a one-time ticket from the console. Studio sessions live in the API's memory: an API restart signs everyone out of Studio.
- Task 023: the console (`cmd/sibilla-console`, `console.sibilla.localhost:18000`, decision 0014). `make env-bootstrap` sets a password in `.cache/local-env/platform-password`. Sign-in has no rate limit yet (spec `docs/spec/console.md`, Limits).
- Task 024: the project chart is embedded in the engine (`deploy/charts/`, checksum in `deploy/versions.env`); the API never downloads it. `make env-up` drops the host's DNS search domains from the node: with them, every Go lookup of an in-cluster name from a pod waited on the host's resolvers (8 s per lookup with a home router's `Home` and Tailscale's domain), which showed up as 504s on magic links and router timeouts.
- Task 022: the platform mints one fixed login role per project, `cli_login_postgres`, the exact name the CLI's pg-delta policy excludes, and rotates its password and expiry on each mint; pulled migrations now contain no `cli_login` line.
- Task 021: `db pull --remote` works with only the routes we had; the CLI runs a shadow Postgres container on the host from a digest-pinned image (`CLI_SHADOW_POSTGRES_IMAGE`), now preloaded and cached in CI. The pulled migration contains `CREATE ROLE` lines for our `cli_login_*` roles: that is task 022.
- Task 020: `cli/login-role` (the API mints a five-minute role in the project's database as `supabase_admin`, because `postgres` is not a superuser in the pinned image), `secrets` in a Secret `sibilla-secrets` in the project's namespace, `gen types` from the project's postgres-meta. The e2e suite needs no database password any more. `read_only` login roles are refused with 400.
- Task 019: the platform's 5432 is one front door. `cmd/sibilla-router` reads the TLS server name `db.<ref>.<domain>`, computes the upstream from it (no route table, no Kubernetes client) and passes the TLS stream through; plaintext and unknown names are refused with a Postgres `ErrorResponse`. The engine writes a self-signed certificate per project into `<release>-postgres-tls` and the values turn `ssl` on through the `singleDatabase.pod` overlay (`fsGroup: 101`, `defaultMode: 0640`: Postgres loads a root-owned key only at 0640 or less). The e2e suite links in a temporary copy of `e2e/supabase` and runs `db push --remote --yes` with the password in `SUPABASE_DB_PASSWORD`; there is no port-forward any more. Decision 0013.
- Task 018: the pinned CLI with `deploy/dev/cli-profile.yaml` and a platform token lists and links projects; `make env-project-create`, `env-smoke` and the e2e fixture create and delete projects only through the API. Projects are addressed by their generated ref (`http://<ref>.sibilla.localhost:18000`, `make env-project-delete NAME=<ref>`). The database password for the port-forwarded `db push` still comes from the project secret, until the router and `cli/login-role` exist.
- Task 017: `GET`, `POST`, `DELETE /v1/projects`, `GET /v1/projects/{ref}/api-keys`, the storage and pooler config `link` reads, and a reconciler in the API that drives `creating` and `deleting` through the engine. Spec in `docs/spec/projects.md`; `make platform-smoke` now proves the whole project lifecycle.
- The engine's `Create` now creates the namespace and its RoleBinding *before* reading the release history: reading it needs the secret access the RoleBinding grants, and without the binding the API account could not install anything. `deploy/dev/platform.yaml` also grants `update` and `patch` on secrets and ingresses in a project namespace, which the Helm SDK's server-side apply needs.
- A Helm `pending-install` release (what a process killed mid-install leaves) is removed by the reconciler and installed again on the next pass. Without that, an API restart mid-install left a project in `creating` forever.
- The spikes (tasks 001 to 009) are closed; facts in `research/spike-1-cli.md`, `research/spike-2-engine.md`, `research/spike-3-studio.md`.
- Decision 0009: the platform API and our other servers are Go, one module at the root; the end-to-end suite is TypeScript.
- Task 010: `make check` runs gofmt, go vet, staticcheck, shellcheck, go test and the e2e typecheck; `make check-selftest` applies seven deliberate breaks and checks each fails with the file named. This meets the roadmap's harness exit criterion.
- Task 011: `make env-up`, `env-status`, `env-project-create NAME=`, `env-project-delete NAME=`, `env-smoke`, `env-down`. k3d with the operator 0.8.4 and Mailpit; each project on `http://<name>.sibilla.localhost:18000`; keys in `.cache/local-env/project-<name>.env`. Every pin is in `deploy/versions.env`.
- Task 012: `make e2e` (about 6 minutes from nothing with cached images) creates a project, pushes `e2e/supabase/migrations/` with the CLI, and tests magic link sign-in, REST with row-level security, storage and Realtime with supabase-js.
- All work is merged on `main`. No worktree, no task branch, no cluster is left.

## Do next

1. The product discussion with Marco (2026-11-21): he wants one complete, unified, easy product that covers what Supabase does and also what Vercel and Netlify do (static hosting, functions, and whatever else they offer), used as one app rather than a set of separate products. Review `docs/vision.md`, `docs/roadmap.md` and decision 0003 (our console plus the stock Studio per project, which look different) against that goal, research what Vercel and Netlify offer with sources, and propose how the vision, the roadmap and the user experience change. Marco decides; then update the docs.
2. A first real install with `--acme-email` on a public domain (Marco's server and DNS): the one part of decision 0018 the suite cannot prove.
3. Small follow-ups: a `.dockerignore` (each API build adds about a gigabyte of build cache), quieter logs for the sync polls, a reinstall path for projects created before task 030.
4. Open product questions Marco raised: a rate limit on sign-in, password reset, inviting members, deploying web apps like Vercel or Netlify (not in the roadmap).

## Things to know

- Talk to Marco in Italian. The repository is in English.
- Marco wants the loop driven without stopping, except for big problems or decisions that are his (license, remote, go or stop).
- Implementation goes to `model-b` or `model-b-pro` through pi (decision 0007). A Claude subagent only if Marco asks; he allowed one once, for task 006.
- CLI 3.2.0 takes `--remote <postgres url>` for `db push` and `migration list`; there is no `--db-url`. A bare `--remote` means the linked project, which is what the suite uses; without any `--remote` the CLI targets a local stack on 127.0.0.1:54322.
- GoTrue sends at most one mail per second per project (`GOTRUE_SMTP_MAX_FREQUENCY=1s`); the suite retries a 429 or 503 on the magic link request, nothing else.
- Runs that build a cluster need more than 45 minutes: use `timeout 90m`. Tell the implementer to commit as soon as the script runs end to end once, and not to explore by hand in a kept cluster. When a run times out, save its work with a WIP commit before resuming.
- `.cache/logs/run-pi.sh <worktree> <timeout> <log> <pi args>` runs pi and stops it after 10 minutes without a model answer (not while a tool call runs).
- pi can hang on its first model request with no output. Check that the session file under `~/.pi/agent/sessions/` keeps growing; if it has not changed for a while, stop the run and resume the same session id.
- The VM and the local environment both want host port 5432. `make vm-down` before `make env-up` and the other way round.
- `make dist` names the bundle after `git describe --tags --always --dirty`, and there are no tags, so it is the short commit plus `-dirty` while the tree is dirty. `make vm-install` always copies the newest archive in `dist/`.
- If e2e fails at random with 504s on magic links or router timeouts, time a DNS lookup from a pod first (a static Go binary with `net.LookupIP` copied into the Mailpit pod does it); slow in-cluster lookups mean host search domains reached the pods.
- k3d networks keep the DNS server the host had when they were created. If the host changes network, the node cannot pull anything (`lookup registry-1.docker.io: Try again`); `make env-down` and `make env-up` fix it.
- The Model B model service failed mid-run twice (HTTP 502, then 401). Before resuming, check that `https://models.example.com/v1/models` answers (401 without a key is fine); the `172.16.0.10` address in the error is behind the gateway and not reachable from here.
- Recurring review findings: checks that cannot fail, files outside the brief's scope (root `.gitignore`, downloads in the repo root), claims in FINDINGS from reading code rather than running it. Rerun every verification yourself and read what each PASS line actually compared.
- The engine scripts raise the host's `fs.inotify.max_user_instances` to 512 while they run and restore it; Marco accepted that. Envoy does not start at the default 128.
- The engine images are cached in the host's Docker; a full engine run takes about 15 minutes.
- Kubelet stops starting pods when the host disk is near 90% full (Marco freed space on 2026-11-19, 63% after). Never prune Docker globally (`docker builder prune`, `system prune`): ask Marco to free space instead.
- This machine has containers and volumes from Marco's other projects (`supabase_edge_runtime_notes`, a kind cluster, a minio). Never remove what our scripts did not create.
- The remote is `git@github.com:marcodellemarche/sibilla.git`, private (Marco, 2026-11-19). Push `main` only after a task is closed and verified.
- `link` probes `https://<ref>.<project_host>` on 443; on this machine 443 is bound only on the Tailscale address, so the probes fail and `link` still exits 0.

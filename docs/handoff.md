# Handoff

## Milestone 2 run (branch `milestone-2`)

An unattended planner run ("longrun m2") works on milestone 2 on the branch `milestone-2`, while another planner rewrites the product docs on `main`. Marco's rules for it are in `~/.local/state/longrun/m2/ANSWERS.md`: each task on `task/NNN-slug` from `milestone-2`, merged back after verification, `milestone-2` pushed after each closed task, one draft pull request from `milestone-2` to `main` (PR 2: read its live body before updating it after each task), never push or merge into `main`; do not edit `docs/vision.md`, `docs/roadmap.md`, decisions 0002, 0003, 0014 or `AGENTS.md`; merge `origin/main` at the start of a cycle if it moved. Items 1 (product discussion) and 2 (HTTPS) of "Do next" below are handled elsewhere: skip them.

Plan for milestone 2, one task each, numbered from 029:

1. 029 `functions deploy` stores functions through the API (both modes, list, delete; no serving). Closed, brief in `docs/tasks/done/029-functions-deploy-api.md`.
2. 030 serve them. Closed, brief in `docs/tasks/done/030-serve-functions.md`.
3. 031 the official MCP server against our API (brief `docs/tasks/031-mcp-server.md`): the pinned `@supabase/mcp-server-supabase` 0.19.0 in stdio mode with `--api-url`; new routes `database/query`, `database/migrations`, `api-keys/legacy`, `functions/{slug}/body`, `organizations/{slug}`, `profile`; e2e through an MCP client. Its `get_project_url` returns `https://<ref>.supabase.red` for any non-Supabase API URL (hard-coded upstream): documented as a known limit, not worked around.
4. `sb_publishable_` and `sb_secret_` keys with asymmetric signing.

State (end of cycle 3, 2026-11-21): task 030 is closed, verified by the planner from scratch (`make check`, `env-up`, `env-smoke`, `make e2e` twice at 36 of 36, `platform-smoke`, `check-selftest`, `dist`, `env-down`, clean tree), plus by hand: project A's sync token on project B's route is 404, a user token on the sync route is 404, a sync token on a `/v1` route is 401, no sync token, function text or secret value in the API's logs or in `audit_events`, a deleted Edge Runtime pod comes back serving our main service. Merged into `milestone-2`; CI (amd64) is green on it, `check` and `e2e`. Cycle 2 timed out at 240 minutes while pi was still running; cycle 3 picked up its resumed run. The brief for task 031 is ready: start it next, in a worktree `~/sibilla-031` on `task/031-mcp-server` from `milestone-2`.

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

Written 2026-11-21, at the end of the fifth session. Milestone 1 is closed. The harness is done; milestone 1 is under way.

## What happened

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

1. Before anything else, a product discussion with Marco (2026-11-21): he wants one complete, unified, easy product that covers what Supabase does and also what Vercel and Netlify do (static hosting, functions, and whatever else they offer), used as one app rather than a set of separate products. Review `docs/vision.md`, `docs/roadmap.md` and decision 0003 (our console plus the stock Studio per project, which look different) against that goal, research what Vercel and Netlify offer with sources, and propose how the vision, the roadmap and the user experience change. Marco decides; then update the docs.
2. HTTPS, before milestone 2 (agreed with Marco on 2026-11-20): it needs a brief and a decision (certificates from Let's Encrypt through the ingress, a certificate the operator brings, or both; what happens to the console and Studio cookies, which become `Secure`; how the VM and the local environment test it).
3. Then milestone 2 (`docs/roadmap.md`): functions deploy, the official MCP server, `sb_publishable_` and `sb_secret_` keys with asymmetric signing.
4. Open product questions Marco raised: a rate limit on sign-in, password reset, inviting members, ARM servers (his test machine is aarch64), deploying web apps like Vercel or Netlify (not in the roadmap).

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

# 006: Engine spike, part 1: two projects on k3d with the community operator

## Goal

Find out whether the community Kubernetes operator, unmodified, can run two isolated projects on one k3s cluster, and how much memory an idle project costs. When this is done, `spikes/engine/verify.sh` creates a k3d cluster, installs the operator and two projects, checks them, measures them, deletes the cluster and reports per criterion.

This is a spike. A clear "it does not work, and here is exactly why" is a valid result.

## Context

Sibilla runs one full stack per project (`docs/decisions/0004-one-stack-per-project.md`) and has to pick an engine: k3s with the community operator, or Docker Compose plus a daemon of our own (`docs/roadmap.md`, spike 2). This task is the first half of spike 2. The second half will exercise the projects with supabase-js and try a version upgrade.

Facts from the operator's README at tag `v0.8.4` of `supabase-community/supabase-kubernetes`, not yet run by us:

- Custom resources in `core.supabase.io/v1alpha1`: `Project`, `SingleDatabase`, `Migration`, `Auth`, `Rest`, `Meta`, `Realtime`, `Supavisor`, `Storage`, `Analytics`, `Vector`, `Studio`, `Envoy`, `EdgeRuntime`.
- Two Helm charts from `https://supabase-community.github.io/supabase-kubernetes`: `supabase-operator` (controller and CRDs) and `supabase-project` (a `SingleDatabase`, a `Project` and the enabled components). Both are at `0.8.4`, targeting the upstream self-hosted release `self-hosted/v0.8.4`. Install matching versions.
- The project chart generates secrets: `<fullname>-postgres-auth` (database password), `<fullname>-envoy-auth` (Studio user and password), `<fullname>-jwt` (`publishable-key`, `secret-key`). Envoy listens on port 8000 (`svc/<fullname>-envoy`).
- Chart values used here: `supavisor.enable`, `analytics.enable`, `vector.enable`, `edgeRuntime.enable`, `auth.config` (a list of `name`/`value` pairs, for example `GOTRUE_MAILER_AUTOCONFIRM`), `project.publicUrl`, `singleDatabase.storage`, `storage.storage`.

What Sibilla's default project contains (decision 0004): gateway, Auth, PostgREST, Realtime, Storage, Studio, postgres-meta, Postgres. Off by default: Supavisor, Logflare (`analytics`), Vector. Edge Runtime is opt-in; leave it off for the memory baseline.

Versions to pin: k3d `v5.9.0`, k3s image `rancher/k3s:v1.37.2-k3s1`, both charts `0.8.4`. `kubectl` 1.37.2, `helm` 4.3.1 and `kind` 0.33.0 are installed; `k3d` is not. Download the k3d `v5.9.0` release binary (`k3d-linux-amd64`) into a gitignored directory under `spikes/engine/`, and check it against the release's `checksums.txt` before running it.

Local facts: Docker 29.9.3, 30 GiB of memory with about 13 GiB free, 280 GB of free disk. This machine has containers and volumes from other projects: never remove anything the script did not create. Port 5432 and 18321 may be in use by the CLI spike scripts; do not bind them.

## Scope

Everything goes under `spikes/engine/`.

1. `verify.sh`: downloads and checks k3d; creates the cluster `sibilla-spike-engine`; installs the operator; installs two projects with the default set above, in namespaces `sibilla-a` and `sibilla-b`, with `GOTRUE_MAILER_AUTOCONFIRM=true`; waits for them; runs the criteria; deletes the cluster on exit, also on failure, unless `SIBILLA_SPIKE_KEEP=1`; prints one `PASS`, `FAIL` or `SKIP` line per criterion and the measurements; exits non-zero if any criterion failed.
2. `values-project.yaml`: the chart values for one project, shared by both.
3. `FINDINGS.md`: what worked, what did not, every fact above that was wrong, the measurements, and what this means for choosing the engine.

## Out of scope

- supabase-js, a version upgrade, Studio from a console, Edge Runtime: later tasks.
- Changing the operator, the charts or any image. Needing it is a finding.
- Network policies or any other isolation we add ourselves: report what the operator gives, do not fix it here.
- Any file outside `spikes/engine/`.

## Acceptance criteria

- [ ] `verify.sh` runs from a clean checkout with only Docker, `kubectl`, `helm`, `curl` and network access to GitHub and the container registries.
- [ ] Criterion A: both projects reach ready within 15 minutes of the operator being ready: every pod in both namespaces Ready, and each `Project` resource reporting ready (say which status field you used).
- [ ] Criterion B: through each project's Envoy (port-forward), `GET /auth/v1/health` returns 200 and `GET /rest/v1/` with that project's publishable key returns 200.
- [ ] Criterion C, isolation: project A's publishable key gets 401 from project B's Envoy and the other way round; the two projects have different JWT secrets and database passwords; each project has its own Postgres pod and volume.
- [ ] Criterion D, network: from a pod in `sibilla-a`, try to open a TCP connection to project B's Postgres service. Report the result. This criterion passes either way; it records whether the operator isolates namespaces at the network level.
- [ ] Criterion E, memory: after both projects have been ready and idle for 5 minutes, print memory per pod and per project from the metrics API (k3s ships metrics-server). Also print the memory of the operator and of the k3s node itself. Passes when the numbers are printed.
- [ ] Criterion F: the cluster and everything `verify.sh` created is gone after it exits, pass or fail. Check with `docker ps -a` and `docker volume ls` filtered on `sibilla-spike-engine`.
- [ ] No secrets, keys, kubeconfig or downloaded binaries committed.

If a criterion cannot be met, do not weaken it or work around it. Leave it failing and explain it in `FINDINGS.md`.

## Verification

```sh
bash spikes/engine/verify.sh
docker ps -a --format '{{.Names}}' | grep sibilla-spike-engine    # prints nothing
docker volume ls --format '{{.Name}}' | grep sibilla-spike-engine # prints nothing
```

## Report

In your final message: the line for each criterion, the memory table, whether namespaces are isolated at the network level, and the three most important things in `FINDINGS.md`. Commit your work on the current branch with a short English subject. Do not push.

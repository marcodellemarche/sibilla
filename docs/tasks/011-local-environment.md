# 011: A reproducible local environment

## Goal

One command brings up a local Sibilla environment on a developer machine: a k3d cluster with the pinned community operator, a mail catcher, and HTTP access from the host to every project by host name. One command creates a project in it, one deletes it, one tears everything down. The end-to-end suite (next brief) and later the platform API run against this environment.

## Context

- Read `AGENTS.md`, `docs/testing.md`, `docs/decisions/0008-engine-k3s-with-community-operator.md` and `spikes/engine/FINDINGS.md`.
- `spikes/engine/lib.sh` already does most of the cluster work and was verified in three runs: pinned k3d download with checksum, cluster creation, preloading images into the host's Docker and importing them into the node, the inotify limit, installing the operator chart, readiness of a project (`Project` condition `Ready` plus every non-job pod Ready), secrets. Port what you need into product code under `scripts/`; do not source anything from `spikes/`, and do not change `spikes/`.
- Verified pins: k3d `v5.9.0`, `rancher/k3s:v1.37.2-k3s1`, charts `supabase-operator` and `supabase-project` `0.8.4` from `https://supabase-community.github.io/supabase-kubernetes`. The operator's default images are listed in `spikes/engine/FINDINGS.md` (column 0.8.4).
- Envoy aborts when the host's `fs.inotify.max_user_instances` is below 512. The spike raised it through the privileged node container only when lower, printed `HOST CHANGE`, and restored it on exit. Here the environment outlives the command, so the original value must be saved when raised and restored by the teardown.
- `spikes/engine/values-project.yaml` is the project values file the spikes used. `auth.config` is a list, so setting it replaces the chart's whole default list.
- A `kubectl port-forward` stays bound to one pod and dies with the shell that started it; the spikes hit that twice. This environment must not depend on port-forwards that outlive a command. k3s ships Traefik; k3d can map a host port to its load balancer at cluster creation.
- On this machine `*.sibilla.localhost` resolves to the loopback address (`getent hosts foo.sibilla.localhost` gives `::1`; check IPv4 too). Port 443 on the host is taken; ports 80, 18000 and 18025 are free today.
- `make check` (task 010) runs shellcheck on every tracked `*.sh` outside `spikes/`, so the new scripts must pass it.
- This machine has containers and volumes from other projects (a kind cluster, a minio, `supabase_edge_runtime_*`). Never remove anything the scripts did not create; select by the cluster name.

## Scope

1. `deploy/versions.env`: every pinned version of the environment in one `KEY=value` file (k3d, k3s image, operator chart, project chart, mail catcher image, and the operator's default images to preload). Scripts read it; no version is written anywhere else.
2. `deploy/dev/`: the Kubernetes and Helm files of the environment: the mail catcher (Mailpit, pinned) in a namespace `sibilla-system`, and the project values used by the create command.
3. `scripts/env.sh` with subcommands, and Makefile targets that call them:

| Make target | What it does |
|---|---|
| `env-up` | creates the k3d cluster `sibilla-dev` with host port 18000 mapped to HTTP ingress, raises the inotify limit if needed (saving the original under the gitignored cache), preloads and imports the images, installs the operator and Mailpit, waits until all are ready. If the cluster already exists and is healthy, says so and exits 0 without recreating it. |
| `env-status` | one line per component (cluster, inotify limit, operator, Mailpit, each project with its ready state and URL); exits non-zero if any is not healthy |
| `env-project-create NAME=<name>` | installs a project in namespace `<name>` with the project chart, auth sending mail through Mailpit, an Ingress for `<name>.sibilla.localhost`; waits until ready; prints its URL, publishable key and the path of a file under the cache with its keys and database password for tests |
| `env-project-delete NAME=<name>` | removes the project and its namespace and waits until they are gone |
| `env-down` | deletes the cluster and everything it created, restores the inotify limit if it was raised, removes the cache entries of the environment |

4. Mail: projects send auth mail through Mailpit's SMTP service with `GOTRUE_MAILER_AUTOCONFIRM=false`, so a sign-up or a magic link really produces an email. The links in the mail must point at `http://<name>.sibilla.localhost:18000/auth/v1/verify...`, so a client on the host can follow them. Mailpit's API and UI are reachable from the host at `http://mail.sibilla.localhost:18000`.
5. `scripts/env-smoke.sh` and a target `env-smoke`: against a running environment, creates a project `smoke`, checks `/auth/v1/health` with the publishable key through the ingress, requests a magic link for a new address (`POST /auth/v1/otp`), finds the mail in Mailpit by recipient, follows the link and checks that the redirect carries an `access_token`, then deletes the project. One `PASS` or `FAIL` line per step with the relevant output on failure; deletes the project also on failure; exits non-zero if any step failed.
6. Update `docs/testing.md` with a section on the local environment: prerequisites, the targets, the host change, where the keys of a project are written, how to see the mail.

## Out of scope

- The platform API, the console, the front proxy, TLS, port 5432 from the host. The ingress is a development convenience until the front proxy exists.
- The end-to-end suite and CI (next briefs).
- Network policies, per-project image pins, upgrades.
- Any change under `spikes/`, to the operator, the charts or any image.

## Acceptance criteria

- [ ] From no cluster, `make env-up` ends with every component ready, and `make env-status` exits 0.
- [ ] A second `make env-up` exits 0 without recreating the cluster.
- [ ] `make env-smoke` passes: every step `PASS`, and the magic link from Mailpit leads to a redirect with an `access_token`.
- [ ] `make env-project-create NAME=demo` then `curl -s -o /dev/null -w '%{http_code}' -H "apikey: <publishable key>" http://demo.sibilla.localhost:18000/auth/v1/health` prints `200`; `make env-project-delete NAME=demo` removes the namespace.
- [ ] Two projects created side by side both answer on their own host name with their own key, and each one's key gets 401 on the other.
- [ ] `make env-down` leaves no container, volume or network whose name contains `sibilla-dev`, and `fs.inotify.max_user_instances` is back to the value it had before `env-up`.
- [ ] Every pinned version appears only in `deploy/versions.env`.
- [ ] `make check` passes. Nothing downloaded, no kubeconfig and no key file is committed; `git status --porcelain` is empty after a full up, smoke and down.
- [ ] `docs/testing.md` updated as in scope item 6.

## Verification

```sh
cat /proc/sys/fs/inotify/max_user_instances      # note the value
make env-up
make env-up                                       # exits 0, does not recreate
make env-status
make env-smoke
make env-project-create NAME=demo
make env-project-create NAME=demo2
# health of each with its own key: 200; with the other's key: 401
make env-project-delete NAME=demo
make env-project-delete NAME=demo2
make env-down
docker ps -a --format '{{.Names}}' | grep sibilla-dev          # prints nothing
docker volume ls --format '{{.Name}}' | grep sibilla-dev       # prints nothing
cat /proc/sys/fs/inotify/max_user_instances      # the value noted above
make check
git status --porcelain
```

A full `env-up` takes about 10 minutes with images already in the host's Docker. Commit as soon as `env-up` and `env-smoke` have run end to end once, even with a failing step, then keep improving with further commits. Do not explore by hand in a kept cluster when rerunning the scripts answers the question. Before you stop, run `make env-down`.

## Report

In your final message: the output of `env-status` and `env-smoke`, the Mailpit version and the auth settings you used for mail, anything in this brief that was wrong, and anything surprising. Commit your work on the current branch with a short English subject. Do not push.

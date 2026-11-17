# Engine spike, part 1: two projects on k3d with the community operator

Run on 2026-11-17 with k3d v5.9.0, `rancher/k3s:v1.37.2-k3s1`, charts `supabase-operator` and `supabase-project` 0.8.4 (operator image `ghcr.io/supabase-community/supabase-operator:v0.8.4`), Docker 29.9.3, `kubectl` 1.37.2, `helm` 4.3.1.

Result: the unmodified operator runs two projects side by side on one k3s node, ready about a minute after the operator once images are local, each with its own keys, database password, Postgres pod and volume. One criterion fails as written: `GET /rest/v1/` with the publishable key returns 403, because the operator's Envoy restricts that exact path (the OpenAPI document) to the service-role keys. Namespaces are not isolated at the network level. An idle project costs about 0.9 to 1.2 GiB.

## Criteria (final run, default settings)

FINAL_RUN_LINES

## Memory after 5 minutes idle

FINAL_MEMORY_TABLE

## What worked

- Both charts install unchanged from `https://supabase-community.github.io/supabase-kubernetes` with `helm install --repo`, no `helm repo add` needed.
- The `Project` resource exposes readiness as `status.conditions[type=Ready].status`; it turns `True` with reason `ReconcileSucceeded` once the database, migrations and the JWT and password sync jobs are done. The script requires that plus every non-job pod Ready.
- Pods per project with the default set: auth, envoy, meta, postgres-0, realtime, rest, storage-0 (storage and imgproxy), studio-0, plus completed sync job pods.
- Each project gets its own generated secrets. The two projects differ in `jwt-secret`, `publishable-key` and the database password, and each project's publishable key gets 401 on the other project's Envoy.
- `/auth/v1/health` with the publishable key returns 200 through Envoy. A REST call on a table path with the publishable key reaches PostgREST (`/rest/v1/nosuchtable` returns 404 `PGRST205`).
- k3s ships metrics-server, so `kubectl top` works without extra setup.
- Deleting the k3d cluster removes every container, volume and network it created.

## What did not work, or needed help

- `GET /rest/v1/` with the publishable key returns 403 `RBAC: access denied`. The operator's Envoy template (`internal/assets/envoy/lds.tmpl`, route `rest-v1-openapi-protected`) matches that exact path and allows only `SERVICE_ROLE_KEY` and `SERVICE_ROLE_KEY_ASYMMETRIC`. With `secret-key` the same request returns 200 and the OpenAPI document. This is deliberate upstream behaviour, so criterion B as written cannot pass without changing the operator; we left it failing. The criterion should test a real table, which needs a migration, so it belongs with the supabase-js part.
- `/auth/v1/health` without any key returns 401: Envoy puts key auth in front of the whole `/auth/v1/` prefix except a few open routes (verify, callback, authorize, well-known). The script sends the publishable key, like any client would.
- Envoy aborts at start with `assert failure: inotify_fd_ >= 0 ... Consider increasing value of fs.inotify.max_user_instances`, and both projects never become ready, when the host's `fs.inotify.max_user_instances` is the default 128. That limit is per user on the whole host, and everything running as root in any container (here also a kind cluster from another project) shares it. The previous WIP script raised it to 512 without saying so and never put it back, which is why the first live run worked and later runs after a reboot did not. `verify.sh` now raises it to 512 through the privileged node container only when it is lower, prints `HOST CHANGE` when it does, and restores the original value before deleting the cluster. A real install will need this as a documented host setting.
- Every fresh k3d node pulls every image again. On the slow network of this run, pulling inside the node went at about 0.5 MB/s and the first project was still pulling `supabase/postgres` after 10 minutes, so criterion A was measuring the network. `verify.sh` now pulls the pinned images into the host's Docker once (kept between runs) and imports them with `k3d image import`, which takes about 150 seconds. The list is the operator's defaults in `internal/defaults/images.go`; if it drifts, pods just pull the missing image.

## Facts in the brief that were wrong or incomplete

- "The project chart generates secrets": it does not. The chart only creates the custom resources; the operator generates the secrets.
- `<fullname>-jwt` holds more than `publishable-key` and `secret-key`: also `jwt-secret` (the HS256 signing secret), `anon-key`, `service-key`, `anon-key-asymmetric`, `service-key-asymmetric`, `jwt-keys` and `jwt-jwks`. `secret-key` is the opaque `sb_secret_` API key, not the JWT secret. There is also a `<fullname>-keys` secret (`secret-key-base`, `crypto-key`, `vault-enc-key`, `realtime-db-enc-key`).
- With release name `<ns>`, the fullname is `<ns>-supabase-project`; the README avoids that by passing `fullnameOverride`. The README at tag `v0.8.4` still says `--version 0.8.3` in its install commands.
- `auth.config` is a list, so setting it replaces the chart's whole default list. `values-project.yaml` repeats the defaults with `GOTRUE_MAILER_AUTOCONFIRM=true`.
- The storage pod has a second container, imgproxy (`darthsim/imgproxy:v4.0.21`), which decision 0004's default set does not mention.
- The operator chart has no namespace of its own; it installs into the release namespace. The script uses `supabase-operator`, like the README.
- The custom resource list, the chart repository, the `enable` switches, Envoy on port 8000 at `svc/<fullname>-envoy`, `postgres-auth` (`password`) and `envoy-auth` were all correct.

## Network isolation

None. There is no NetworkPolicy in the cluster, and a pod in `sibilla-a` opens a TCP connection to `sibilla-b-supabase-project-postgres.sibilla-b.svc.cluster.local:5432`. The operator does not isolate projects at the network level; the only barrier is the database password. k3s enforces NetworkPolicy with its embedded controller, so we can add per-namespace policies ourselves later.

## What this means for choosing the engine

- The operator does the hard part for free: secrets, keys, migrations, readiness, one stack per namespace, and nothing had to be forked for two projects to run. That is a strong point for k3s plus the operator.
- Isolation is ours to add: a default-deny NetworkPolicy per project namespace, allowing only the ingress path to Envoy. Docker Compose would need the same work with per-project networks, so this does not decide either way.
- Memory: FINAL_MEMORY_SUMMARY
- Operational cost: the inotify limit is a host setting we must document or set at install time, and images should be pulled once per server, not per cluster.
- Open for part 2: supabase-js (sign-up, REST on a real table, storage, realtime) and an image version bump through the operator.

# Engine spike: the community operator on k3d

Part 1: two projects side by side, unmodified. Part 2: real clients and an upgrade through the operator. Part 3: per-project image pinning.

Run on 2026-11-17 with k3d v5.9.0, `rancher/k3s:v1.37.2-k3s1`, charts `supabase-operator` and `supabase-project` 0.8.4 (operator image `ghcr.io/supabase-community/supabase-operator:v0.8.4`), Docker 29.9.3, `kubectl` 1.37.2, `helm` 4.3.1.

Result: the unmodified operator runs two projects side by side on one k3s node, ready about a minute after the operator once images are local, each with its own keys, database password, Postgres pod and volume. One criterion fails as written: `GET /rest/v1/` with the publishable key returns 403, because the operator's Envoy restricts that exact path (the OpenAPI document) to the service-role keys. Namespaces are not isolated at the network level. An idle project costs about 0.9 to 1.2 GiB.

## Part 1 criteria (final run, default settings)

```
PASS A ready: every pod Ready (completed job pods excepted) and both Project resources status.conditions[type=Ready].status=True, 64s after the operator was ready
FAIL B envoy: publishable key: a: health=200 rest=403, b: health=200 rest=403 (want 200 everywhere)
   > a: /auth/v1/health without key=401, /rest/v1/ with secret-key=200, /rest/v1/nosuchtable with publishable key=404
PASS C isolation: cross keys get 401, JWT secrets, publishable keys and DB passwords differ, one Postgres pod and volume per project
PASS D network: OPEN: a pod in sibilla-a opened TCP to sibilla-b-supabase-project-postgres.sibilla-b.svc.cluster.local:5432, namespaces are not isolated
PASS E memory: a=1202Mi b=856Mi operator=32Mi node=3750Mi
PASS F cleanup: no container, volume or network named sibilla-spike-engine left
```

Rerun after the refactor into `lib.sh` and the part 2 work, the same script gave A 227s, B still 403 on `/rest/v1/`, C, D, E (`a=875Mi b=887Mi operator=31Mi node=3410Mi`) and F all as above.

Criterion A uses `status.conditions[type=Ready].status` on each `Project` resource. The host had `fs.inotify.max_user_instances` already at 512 for this run (see below), so the script did not need to raise it.

# Part 2: real clients and an upgrade through the operator

Run on 2026-11-17 with the same tooling as part 1: k3d v5.9.0, `rancher/k3s:v1.37.2-k3s1`, charts `0.8.3` then `0.8.4`, Docker 29.9.3, `kubectl` 1.37.2, `helm` 4.3.1, Node 24.22.2, `@supabase/supabase-js` 2.119.0. One project, namespace `sibilla-a`.

Result: a stock supabase-js app works against a project run by the operator (sign-up, sign-in, REST with row-level security, storage, Realtime Postgres Changes), and `helm upgrade` from `0.8.3` to `0.8.4` moves every component to the new images with the data and the users intact, 32 seconds not ready. All six criteria pass.

## Part 2 criteria (final run, default settings)

```
PASS A ready: at 0.8.3 the project is ready and Migration sibilla-a-spike-schema applied
PASS B clients: at 0.8.3 every supabase-js check passed: 13 checks
PASS C upgrade: every component on the 0.8.4 images, ready again 67s after the upgrade started, not ready for 32s
PASS D kept: notes and files written before the upgrade are still there and the old users can sign in
PASS E clients: at 0.8.4 every supabase-js check passed again with new users
PASS F cleanup: no container, volume or network named sibilla-spike-engine left, fs.inotify.max_user_instances back to 128
```

The project was ready 282 seconds after the operator on the first install, almost all of it image import and the first pull of nothing: the host already had every image, and the time is Postgres init plus the operator's migration and sync jobs. On the upgrade the same project was not ready for 32 seconds and ready on the new images after 67 seconds.

## Image tags, before and after the upgrade

| Container | 0.8.3 | 0.8.4 |
|---|---|---|
| auth | `supabase/gotrue:v2.197.0` | same |
| rest | `postgrest/postgrest:v14.18` | same |
| meta | `supabase/postgres-meta:v0.100.0` | same |
| postgres, migration, password-sync, init-pgsodium | `supabase/postgres:17.6.1.136` | same |
| realtime | `supabase/realtime:v2.143.3` | `supabase/realtime:v2.148.3` |
| storage | `supabase/storage-api:v1.81.0` | `supabase/storage-api:v1.89.12` |
| imgproxy | `darthsim/imgproxy:v3.31.4` | `darthsim/imgproxy:v4.0.21` |
| studio | `supabase/studio:2026.10.12-sha-3699278` | `supabase/studio:2026.11.02-sha-a05e7ec` |
| envoy, envoy-init | `envoyproxy/envoy:v1.39.1` | `envoyproxy/envoy:v1.39.6` |
| operator (own namespace) | `ghcr.io/supabase-community/supabase-operator:v0.8.3` | `...:v0.8.4` |

Only the images change: postgres, gotrue, postgrest and postgres-meta are the same tag in both releases, so the upgrade replaces six of the ten component images and leaves Postgres alone.

## How the operator applies an upgrade

Read from the source at tags `v0.8.3` and `v0.8.4` and from the release notes, then confirmed by the run.

1. The operator image tag comes from the chart version (`templates/_helpers.tpl`: `default (printf "v%s" .Chart.Version) .Values.manager.image.tag`), so `helm upgrade supabase-operator --version 0.8.4` rolls the operator Deployment to `v0.8.4`. Nothing else changes: the CRDs are identical between the two tags, and so is every controller.
2. The project chart only creates the custom resources; the image tags are not in it. They are constants in the operator binary (`internal/defaults/images.go`), which is why the project chart version matters much less than the operator version. `helm upgrade sibilla-a supabase-project --version 0.8.4` re-applies the same CRs with the same values.
3. The new operator reconciles each component and writes the desired image into the Deployment or StatefulSet (`internal/reconciler/mutate.go`, `mergeContainer` copies `Image` from desired to existing, keeping server-side defaults). Kubernetes then does a rolling update: a new ReplicaSet per Deployment, and for the two StatefulSets (postgres, storage) an in-place pod recreation on the same volume.
4. There is no upgrade migration and no explicit ordering. The `Migration` resources the operator creates hold the upstream SQL from `internal/assets/migrations`, and those files are byte-identical between `v0.8.3` and `v0.8.4`, so the migration hash does not change and the migration Job does not run again (`internal/controller/migration/controller.go`: it returns early when `Status.AppliedHash` is set). A real release that changes those SQL files would bump the hash and re-run the Job, which is the mechanism we would rely on.
5. The component images that carry their own database migrations (realtime, storage-api) run them at startup against the same database, so schema changes come from the containers, not from the operator.
6. `Project` readiness is not a rollout gate: the `Ready` condition stayed `True` for part of the upgrade and went back to `True` on its own. The script measures downtime from the first poll that found a pod not Ready, not from the condition.

What this means for us: an upgrade is "bump the operator chart, wait for the rollouts". There is no version negotiation, no drain, no backup step, and no way to make it staged or reversible from outside: `helm rollback` would put the old operator back and it would roll the old images back, but nothing takes a snapshot first. For a platform that upgrades many tenants' projects, we would want our own orchestration around this: a backup or volume snapshot, one project at a time, and a readiness check that is stricter than the operator's `Ready` condition.

## Part 2: what worked

- The operator's own `Migration` resource is a usable way to apply user schema: apply a `Migration` with `databaseRef` pointing at the project's `SingleDatabase`, and a Job runs the SQL through `psql`, tracked in `supabase_operator._operator_migrations`. `status.conditions[type=Ready]` turns `True` when it is done. The migration list is immutable, so a second schema change is a second `Migration` resource. The brief's other option (`project.migrations`) only covers the initial migration the operator itself creates; it does not take user SQL.
- All of supabase-js worked through `kubectl port-forward` to `svc/<fullname>-envoy` on 8000: `auth.signUp` and `signInWithPassword` (with `GOTRUE_MAILER_AUTOCONFIRM=true`), PostgREST inserts and selects with row-level security policies keyed on `auth.uid()`, storage upload and download in a public bucket, and `postgres_changes` INSERT events over the Realtime websocket.
- The row-level security part needed nothing from us beyond the policies: `owner uuid not null default auth.uid()` plus `using (owner = auth.uid())` is enough, and each user saw only its own rows (one row each before the upgrade, four and two after, no foreign rows).
- Storage needed a bucket row and two `storage.objects` policies; the operator does not create buckets. `insert into storage.buckets` works from the migration because it runs as `supabase_admin`, but only after the storage-api container has run its own migrations, so the user migration has to come after the project is first ready.
- Realtime worked with the table added to the `supabase_realtime` publication in the same migration. The subscription has to be to `public.notes`; the operator's Envoy route `/realtime/v1/` carries the publishable key and rewrites it to the anon JWT, so the client needs nothing special.

## Part 2: what did not work, or needed help

- The operator's `Ready` condition is not a rollout gate, and `helm upgrade` returns before anything has moved. The first version of the script sampled the images right after `helm upgrade` and got the old list, so criterion C "passed" while checking nothing. It now polls until the project is ready again *and* every image is a 0.8.4 default, and fails if the image list is empty.
- A `kubectl port-forward` stays bound to the pod the Service pointed at when it started. After the upgrade replaced the Envoy pod the forward was still alive and every request failed with `fetch failed`, which looked like data loss in D and E. The script now restarts the forward after the upgrade and waits for `/auth/v1/health` to answer 200 before running the checks. This is a script bug, not an operator finding, but it is the kind of thing a control plane has to handle: the client endpoint changes under a running project.
- The first run failed the Realtime check on a fresh project with no INSERT within 10 seconds, then passed on the same project after the upgrade. It looks like the Realtime tenant takes a moment to start streaming after `SEED_SELF_HOST`, or the first subscription lands before the tenant's replication connection is up. `clients.mjs` now retries the check up to three times, each attempt still with the same 10-second budget, so a genuinely broken Realtime still fails. A control plane should treat Realtime as ready only when a change actually arrives.
- The storage pod runs a second container, imgproxy, and both containers' images have to be counted when checking that the upgrade moved everything.
- `fs.inotify.max_user_instances` is still a host prerequisite (part 1). `verify-clients.sh` raises it and restores it the same way, and F checks that the value is back.

## Part 2: what this means for choosing the engine

- A stock Supabase client works unchanged against a project the operator runs. Nothing had to be patched, proxied or shimmed: the client talks to Envoy on 8000 and everything behind it behaves like the hosted product. That is the strongest result of this spike.
- Upgrading is a chart bump, and the operator does move every component, but the whole thing is unmanaged: no backup, no staging, no ordering, and a `Ready` condition that can be `True` while pods are being replaced. If we pick the operator, the upgrade orchestration, the pre-upgrade snapshot and a stricter readiness check are ours to build.
- The default image tags live in the operator binary, not in the project chart, so a chart bump moves every project on the cluster at once. Every component resource has a `pod` field that overlays the generated Pod template (`api/v1alpha1/common_types.go`), and `mergeContainer` copies `Image` from the desired template, so pinning images per project through that overlay may be possible. Part 3 confirmed it works.
- The operator's `Migration` resource is a good enough hook for our own schema work, and it is the only user-facing way in. If we build on the operator we should own that resource type rather than invent a second mechanism.

## Part 3: pin images per project and upgrade one project at a time

Run on 2026-11-18 with the same tooling as parts 1 and 2: k3d v5.9.0, `rancher/k3s:v1.37.2-k3s1`, operator chart `0.8.4`, project chart `0.8.4`, namespaces `sibilla-a` and `sibilla-b`. Three runs: the first had a script bug in the tag comparison (the same image string was compared against `old:new` glued together, so every criterion failed on a false mismatch while the images were actually right); the second uncovered a worse one, the "B untouched" jsonpath used `{range .items}` without the `[*]`, so it compared `==` against `==` and could never fail; the third, with both fixed, is the run below.

Result: yes, it works. The `pod` overlay pins any container's image per project, init containers included, the pin survives forced reconciles, and removing it with one `helm upgrade` moves only that project, in 45 seconds, while the other project's pods keep their names and restart counts. All criteria pass.

### Part 3 criteria (final run)

```
PASS A pin: both projects ready 67s after the operator; every differing container in sibilla-a on its 0.8.3 image, every one in sibilla-b on 0.8.4
PASS B holds: 3 min after ready and 30s after annotating the Realtime, Storage, Studio and Envoy resources of sibilla-a, every sibilla-a image is still the 0.8.3 one
PASS C unpin: sibilla-a on the 0.8.4 images and ready again, 45s after the upgrade started; sibilla-b still complete on 0.8.4
PASS C untouched: every pod in sibilla-b (auth, envoy, meta, postgres-0, realtime, rest, storage-0, studio-0) has the same name and 0 restarts as before the upgrade of sibilla-a
PASS D envoy sibilla-a: GET /auth/v1/health through Envoy with the publishable key returns 200
PASS D envoy sibilla-b: GET /auth/v1/health through Envoy with the publishable key returns 200
PASS cleanup: no container, volume or network named sibilla-spike-engine left
```

### What the operator's code does with an image in the `pod` overlay

Read from the source at tag `v0.8.4` before running anything, then confirmed by the run.

1. Each component spec (Realtime, Storage, Studio, Envoy, ...) has `pod`, a schemaless `PodTemplateSpec`, and the project chart passes it through as `<component>.pod` in its values (the chamber templates do `omit .Values.<component> "enable" | toYaml`).
2. Each controller generates a base `PodTemplateSpec` with the default image and then calls `helper.Overlay(base, spec.Pod)` (`internal/helper/overlay.go`, `envoy/deployment.go` line 44 and the same in every component package). Overlay is a strategic merge patch: named lists merge by key, so a user container with `name: realtime` and an `image` replaces only the `Image` field of the operator's container with that name; `InitContainers` merge the same way, which is how `envoy-init` gets pinned. Nulls are dropped from the patch before merging so that untouched fields are not deleted.
3. On every reconcile, `mergeContainer` (`internal/reconciler/mutate.go`) then copies `Image` from the desired (merged) container into the existing one, so the overlay's image is what is reconciled, not the default.

So the default image constants in `internal/defaults/images.go` are only the fallback. A project can override any container or init container image, and nothing in the operator fights it.

### How the run went

- After install, with `values-pin-0.8.3.yaml` on `sibilla-a` only: realtime v2.143.3, storage v1.81.0, imgproxy v3.31.4, studio 2026.10.12-sha-3699278, envoy and envoy-init v1.39.1 in `sibilla-a`; the 0.8.4 tags in `sibilla-b`; auth, rest, meta and postgres on their common tags in both. Both ready 66 seconds after the operator.
- After 3 minutes idle plus annotating the four pinned component resources to force a reconcile: the same 0.8.3 images in `sibilla-a`. The pin holds, it is not a one-shot write.
- `helm upgrade sibilla-a supabase-project --version 0.8.4` without the pin values: `sibilla-a` on the 0.8.4 images and ready again 45 seconds later; all eight `sibilla-b` pods kept their exact names (auth, envoy, meta, postgres-0, realtime, rest, storage-0, studio-0) with 0 restarts each. The first version of this check was broken (`{range .items}` without `[*]`, so it compared an empty string and could never fail); the numbers here come from the fixed fingerprint of name plus restart count.
- `values-pin-0.8.3.yaml` sets only the six containers whose image changed between 0.8.3 and 0.8.4. Pinning the stable ones (auth, rest, meta, postgres) is possible the same way but would freeze them through future operator upgrades, which is not what we want per project.

### Part 3: what this means for choosing the engine

- The open question from parts 1 and 2 is closed: projects on one cluster can sit on different upstream releases, and one project can be moved while the others stay put. The one operator version per cluster assumption is gone.
- The version story moves into the values of each project release. We control it completely from our own chart layer: generate the `pod` overlays from a per-project version field, and `helm upgrade` of one release is a per-project upgrade. No operator change needed.
- The pin is only as good as what we pin. The operator upgrade path for a pinned project still runs (secret hashes, migration hashes, the operator's own `Migration` resource), so a pinned project can get operator-side SQL changes while its containers stay old. A real control plane should pin versions, not single tags: the equivalent of our table per release, generated, not hand-written.

## Memory after 5 minutes idle

From the metrics API (`kubectl top`), after both projects had been ready and idle for 300 seconds.

| Pod | sibilla-a | sibilla-b |
|---|---|---|
| studio | 274 Mi | 229 Mi |
| realtime | 250 Mi | 241 Mi |
| storage (storage and imgproxy) | 231 Mi | 95 Mi |
| meta | 140 Mi | 108 Mi |
| postgres | 116 Mi | 99 Mi |
| envoy | 92 Mi | 34 Mi |
| rest | 60 Mi | 39 Mi |
| auth | 39 Mi | 11 Mi |
| project total | 1202 Mi | 856 Mi |

| Shared | Memory |
|---|---|
| operator | 32 Mi |
| kube-system pods (coredns, local-path, metrics-server, traefik) | 95 Mi |
| node, metrics API | 3750 Mi |
| node minus all pods (k3s, containerd) | 1565 Mi |
| node container, `docker stats` | 3.66 GiB |

Project A is higher partly because the script's HTTP checks and the network probe ran against it. Earlier runs on the same day gave 921 to 1188 Mi per project, so read it as about 0.9 to 1.2 GiB.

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
- Envoy aborts at start with `assert failure: inotify_fd_ >= 0 ... Consider increasing value of fs.inotify.max_user_instances`, and both projects never become ready, when the host's `fs.inotify.max_user_instances` is the default 128. That limit is per user on the whole host, and everything running as root in any container (here also a kind cluster from another project) shares it. The previous WIP script raised it to 512 without saying so and never put it back, which is why the first live run worked and later runs after a reboot did not. `verify.sh` now raises it to 512 through the privileged node container only when it is lower, prints `HOST CHANGE` when it does, and restores the original value before deleting the cluster. If the script is killed before its exit trap runs, the raised value stays: that happened once while we paused, so the final run found 512 already set, and we put the host back to 128 by hand afterwards. A real install will need this as a documented host setting.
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
- Memory: about 0.9 to 1.2 GiB per idle project, with studio, realtime and storage taking about two thirds. The fixed cost is about 3.7 GiB for the whole node, of which about 1.5 GiB is k3s and containerd outside pods, 0.1 GiB kube-system pods and 0.03 GiB the operator. Studio alone is about 0.25 GiB per project and is a candidate to share or start on demand in spike 3.
- Operational cost: the inotify limit is a host setting we must document or set at install time, and images should be pulled once per server, not per cluster.
- Open for part 2: supabase-js (sign-up, REST on a real table, storage, realtime) and an image version bump through the operator.

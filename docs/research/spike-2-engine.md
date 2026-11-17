# Spike 2: the community operator on k3s as our engine

Verified on 2026-11-17 by running k3d v5.9.0 with `rancher/k3s:v1.37.2-k3s1` and the unmodified `supabase-community/supabase-kubernetes` operator and charts at `0.8.3` and `0.8.4`. Code and full notes: `spikes/engine/` (`FINDINGS.md`, `verify.sh`, `verify-clients.sh`). Briefs: `tasks/done/006`, `007` and `008`.

## Result

The operator, unmodified, runs one full stack per project in its own namespace and does the work an engine needs: generated secrets and keys, database init and migrations, readiness, rolling image updates. A stock supabase-js app works against it (sign-up, sign-in, REST with row-level security, storage, Realtime). `helm upgrade` from `0.8.3` to `0.8.4` moved six of ten images with data and users intact and 32 seconds not ready.

## Facts we rely on

- Charts `supabase-operator` and `supabase-project` from `https://supabase-community.github.io/supabase-kubernetes`. The project chart only creates custom resources; the operator generates the secrets (`<fullname>-jwt` with `jwt-secret`, `publishable-key`, `secret-key`, `anon-key`, `service-key` and more; `<fullname>-postgres-auth`).
- `Project` readiness is `status.conditions[type=Ready].status`. It is not a rollout gate: it can be `True` while pods are being replaced.
- Default image tags are constants in the operator binary (`internal/defaults/images.go`). The operator's own tag follows the chart version. Each component resource has a `pod` overlay of the generated Pod template. Setting a container's `image` there pins it for that project only, init containers included, and the pin survives reconciles. Removing the pin with `helm upgrade` moves that project to the operator's defaults while other projects' pods are not restarted (task 008).
- User schema goes in through the operator's `Migration` resource (a Job running `psql` against the `SingleDatabase`). Migrations are immutable: one resource per change. Buckets are not created by the operator.
- Envoy on port 8000 puts key auth in front of `/auth/v1/` and `/rest/v1/`, and reserves `GET /rest/v1/` (the OpenAPI document) to service-role keys.
- No NetworkPolicy: a pod in one project's namespace reaches another project's Postgres. k3s enforces NetworkPolicy, so we can add per-namespace policies.
- Envoy needs the host's `fs.inotify.max_user_instances` above the default 128 (512 works). This is a host prerequisite.
- Memory, idle: about 0.9 to 1.2 GiB per project (Studio, Realtime and Storage are about two thirds). Fixed cost of the k3s node about 3.4 to 3.7 GiB in k3d, of which about 1.5 GiB is k3s and containerd outside pods.

## Open

- Upgrade orchestration: snapshot before, one project at a time, a readiness check stricter than the `Ready` condition.
- The operator is `v1alpha1` and says its API may change.

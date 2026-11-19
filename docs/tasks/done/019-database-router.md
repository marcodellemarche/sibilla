# 019: The 5432 router, and TLS on every project's Postgres

## Goal

Port 5432 of the platform is one shared front door to every project's Postgres. A router reads the TLS server name `db.<ref>.<domain>` and passes the TLS stream through to that project's Postgres, which runs with TLS on. After `supabase link`, `supabase db push` and `supabase migration list` work against the project with no database URL and no port-forward (CLI 3.2.0 needs a bare `--remote` for the linked project; the brief first said "no `--remote`", which was wrong).

## Context

- Read `AGENTS.md`, `docs/testing.md`, `docs/architecture/overview.md` (the CLI paragraph), `docs/research/spike-1-cli.md` ("Database on 5432"), `spikes/cli-profile/FINDINGS.md` parts 2 and 3, and the spike router in `spikes/cli-profile/relay/` with its tests. The spike router works: it answers the `SSLRequest` with `S`, buffers the whole ClientHello (up to 128 KiB), reads the server name, dials the upstream, forwards the hello untouched and pumps bytes. It refuses a plain startup with a Postgres `ErrorResponse` after draining it, and puts one 10 second deadline on everything before the pump. Its "Where the brief was wrong" notes are facts to keep.
- The CLI dials `db.<ref>.<project_host>:5432` as `postgres`, sends that host as the server name and does not verify the certificate. Without TLS on the server it falls back to plaintext, which a shared port cannot route.
- Projects run from the community chart `supabase-project` (`CHART_VERSION` in `deploy/versions.env`), installed by the engine (`internal/engine`, values in `internal/engine/values-project.yaml.tmpl`). The chart's `singleDatabase` values become the `SingleDatabase` resource's spec, and its `pod` field "overlays the operator-generated Pod template" (`x-kubernetes-preserve-unknown-fields`). The Postgres image (`supabase/postgres`, `PROJECT_POSTGRES_VERSION`) ships with `ssl = off` and no certificate. How the operator merges the overlay (by container name? replacing lists?) is not known: read it in the operator's source at the pinned version before relying on it, and link the file in the report.
- Postgres refuses a private key file unless it is owned by the database user with mode 0600 or less, or by root with mode 0640 or less. A Secret volume is owned by root, so `defaultMode` and the pod's `fsGroup` matter.
- The engine already creates the project namespace and the RoleBinding to `sibilla-project`, which allows Secrets in that namespace. Generated keys and certificates never go in git.
- The local environment (`scripts/env.sh`) creates the k3d cluster with the load balancer on host port 18000 for HTTP. Host port 5432 is free on this machine; GitHub's Ubuntu runner has a Postgres installed, check that its service does not hold 5432 in CI.
- The e2e suite today reaches the project's Postgres through a `kubectl port-forward` and `--remote <url>`; only `e2e/test/cli.test.ts` uses that URL. The database password still comes from the project's secret (development only, until `cli/login-role` exists).

## Scope

1. `cmd/sibilla-router`: the spike router as a product component, standard library only. Configuration from the environment: the listen address and the domain. A name `db.<ref>.<domain>` with a valid ref (`engine.ValidateRef` or the same rule) routes to `<ref>-supabase-project-postgres.<ref>.svc.cluster.local:5432`; any other name, no name, direct TLS or a plain startup is refused and logged, as in the spike. No Kubernetes API access and no platform database: the route is computed from the name. Unit tests carried over from the spike (stalls, plain startup, unknown name, oversized hello, direct TLS, a routed connection end to end), adapted to the computed route.
2. An image for it built the same way as the API's (same pinned build and runtime images, by digest), and a Deployment plus a `LoadBalancer` Service on 5432 in `sibilla-system` in `deploy/dev/platform.yaml`, with no ServiceAccount token mounted. `scripts/env.sh` builds and pushes it like the API image and maps host port 5432 to the load balancer when it creates the cluster.
3. TLS on every project's Postgres: the engine creates a Secret with a self-signed certificate for `db.<ref>.<domain>` (Go standard library, a key it generates per project) before installing the chart, and the values turn on `ssl` with that certificate and key through the `singleDatabase.pod` overlay and Postgres settings, with no change to the image. A unit test renders the values and checks the overlay; the engine integration test checks that the project's Postgres reports `ssl = on`.
4. The e2e suite: `cli.test.ts` links the project in a temporary copy of `e2e/supabase` (so `supabase/.temp` never lands in the repo), then runs `db push` and `migration list` on the linked project with no `--remote`, the password in the environment the CLI reads. The port-forward and `SIBILLA_E2E_DB_URL` go away. A new test: `psql`-style plaintext is refused, by connecting with `sslmode=disable` through any client already in the suite or the cluster, and checking the router's error text.
5. A decision record `docs/decisions/0013-database-router.md` (routing by server name, route computed from the name, TLS end to end, plaintext refused, one self-signed certificate per project because the CLI does not verify it), and updates to `docs/architecture/overview.md` if it disagrees, and `docs/testing.md`.

## Out of scope

- `cli/login-role`, `db push` without a password, `secrets`, `gen types`, `db pull`.
- A certificate a client can verify, certificate rotation, the TLS alert for unknown names (the spike's note), the pooler.
- The console, the tenant probes on 443.

## Acceptance criteria

- [ ] `make env-down; make env-up; make env-smoke` passes.
- [ ] `make e2e` passes from no environment and on a running one; the CLI tests use `link` and no `--remote`; nothing in `e2e/` runs `kubectl port-forward`.
- [ ] A connection to `db.<ref>.sibilla.localhost:5432` with TLS reaches the project's own database (the suite proves it by reading something only that project has), and a plaintext one gets the router's error.
- [ ] Prove the routing can fail: one run where the router maps every name to a wrong service makes the `db push` test fail; report the output.
- [ ] `make platform-smoke`, `make engine-test`, `make check` and `make check-selftest` pass. CI runs after the merge; do not push.
- [ ] No key or certificate in git; `git status --porcelain` is empty; `make env-down` leaves nothing behind and frees host port 5432.

## Verification

```sh
make check
make env-down; make env-up
make env-smoke
make e2e
make e2e
make env-status
make platform-smoke
make engine-test
make check-selftest
make env-down
git status --porcelain
```

Commit as soon as `make e2e` passes once with the router. Before you stop, run `make env-down`. If the operator's overlay cannot turn on TLS without modifying the image, stop and write what you found in the report.

## Report

In your final message: the output of both `make e2e` runs and of `env-smoke`, how the overlay is merged (with the link to the operator source you read), the failing-routing proof, anything in this brief that was wrong, and anything surprising. Commit your work on the current branch with a short English subject. Do not push.

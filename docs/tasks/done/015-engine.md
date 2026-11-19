# 015: The engine package

## Goal

A Go package `internal/engine` creates a project in the cluster, tells whether it is ready, reads its keys and deletes it, by installing and uninstalling the pinned `supabase-project` chart through the Helm Go SDK. An integration test drives it against the local environment and proves a created project answers through the ingress. The platform API (next brief) will call this package; nothing calls it yet.

## Context

- Read `AGENTS.md`, `docs/testing.md`, `docs/architecture/overview.md`, decisions `0004-one-stack-per-project.md`, `0008-engine-k3s-with-community-operator.md`, `0011-engine-through-helm-sdk.md`, and `spikes/engine/FINDINGS.md`.
- `scripts/env.sh` already does everything this package must do, with the `helm` and `kubectl` binaries: `project-create` renders `deploy/dev/values-project.yaml` with the project name, installs the chart in a namespace of that name, waits for readiness (the `Project` resource's `Ready` condition plus every non-job pod Ready) and reads the keys from the secrets `<release>-supabase-project-jwt` (`publishable-key`, `secret-key`, `jwt-secret`) and `<release>-supabase-project-postgres-auth` (`password`); `project-delete` uninstalls and deletes the namespace. Read it and do the same in Go. Facts in `spikes/engine/FINDINGS.md`: the chart only creates the operator's custom resources, the operator generates the secrets, `auth.config` is a list that replaces the chart's defaults, and the `Ready` condition is not a rollout gate.
- A project is identified by its ref, exactly 20 lowercase letters (`internal/store`). The namespace and the Helm release are both named after the ref. The project's host is `<ref>.<project domain>`.
- Pins: every version lives once in `deploy/versions.env` (chart repository, chart names and version, images). A Go binary cannot read that file at run time on a server, so add a package `deploy` (a `versions.go` next to `versions.env`) that embeds the file with `go:embed` and exposes the parsed values. The engine takes the chart repository and version from there. Do not write a version in Go code.
- Pin the Helm SDK `helm.sh/helm/v4` to an exact version at least two weeks old (the `helm` binary on this machine is 4.3.1).
- The local environment: `make env-up` gives a k3d cluster `sibilla-dev` with the operator, Traefik as ingress on host port 18000 and Mailpit; the kubeconfig is `.cache/local-env/kubeconfig`; `make env-down` removes everything. `*.sibilla.localhost` resolves to the loopback address.
- `make check` runs `go test ./...` without a cluster, so the integration test must not run there: put it behind a build tag `engine` and add a Make target `engine-test` that runs `env-up` and then `go test -tags engine ./internal/engine/`.
- Another task (013, CI) is changing `.github/` and `docs/testing.md` at the same time. Keep your `docs/testing.md` change to one short added section.

## Scope

1. `deploy/versions.go`: package `deploy`, embeds `versions.env`, exposes its values (a typed struct or a lookup that fails loudly on a missing key). A unit test that every key the engine needs is present.
2. `internal/engine` with a `Config` (kubeconfig or in-cluster, project domain, public URL scheme and port, ingress class, SMTP host, port and sender) and these operations:

| Operation | Does |
|---|---|
| `Create(ctx, ref)` | renders the values from a template embedded in the package (the content of `deploy/dev/values-project.yaml`, with the ref, host, public URL and SMTP from `Config`), creates the namespace, installs the chart. Calling it for a project that already exists returns without changing it. |
| `Status(ctx, ref)` | `Ready`, `Creating` or `Failed` with a short reason, from the `Project` condition and the pods, as `scripts/env.sh` reads them; `NotFound` when there is no release |
| `Keys(ctx, ref)` | publishable key, secret key, JWT secret, database password |
| `Delete(ctx, ref)` | uninstalls the release, deletes the namespace, returns once the namespace is gone or the context ends; deleting a project that does not exist is not an error |

   A ref that is not 20 lowercase letters is refused before anything touches the cluster.
3. Unit tests (in `make check`): the rendered values for a given ref and `Config` are what the chart expects (the same keys as `deploy/dev/values-project.yaml`), the ref check, the readiness rule from a set of pod and condition states.
4. An integration test (`-tags engine`): creates a project with a random ref, waits until `Status` is `Ready` (with a deadline and the last status in the failure message), checks `Keys`, checks `GET http://<ref>.sibilla.localhost:18000/auth/v1/health` with the publishable key returns 200, checks `Create` a second time changes nothing (same release revision), deletes it, checks the namespace is gone and `Status` is `NotFound`, and checks `Delete` a second time returns nil. It deletes the project also when it fails.
5. `docs/testing.md`: a short section on `make engine-test`.

## Out of scope

- The platform API, the store, the console, the CLI.
- Upgrades and per-project image pins: next to come, not here.
- Changing `scripts/env.sh`, `deploy/dev/values-project.yaml`, `e2e/` or `.github/`. The scripts move to the API in a later task.
- Network policies.

## Acceptance criteria

- [ ] `make check` passes without a cluster and includes the new unit tests.
- [ ] `make engine-test` passes from no environment and on a running one.
- [ ] After `make engine-test`, `make env-status` lists no project left by the test, also after a test that fails (prove it once by making the health check expect 418, then revert).
- [ ] No version string of the chart, the operator or an image appears in Go code; `helm.sh/helm/v4` is pinned in `go.mod`.
- [ ] `make check-selftest` passes.
- [ ] `git status --porcelain` is empty; `make env-down` leaves nothing behind.

## Verification

```sh
make check
make env-down; make engine-test
make engine-test
make env-status          # no project left by the test
make check-selftest
make env-down
git status --porcelain
```

Creating a project takes one to three minutes once the environment is up. Commit as soon as the integration test has run end to end once. Before you stop, run `make env-down`.

## Report

In your final message: the output of both `make engine-test` runs, the Helm SDK version and why, how `Create` detects an existing project, anything in this brief that was wrong, and anything surprising. Commit your work on the current branch with a short English subject. Do not push.

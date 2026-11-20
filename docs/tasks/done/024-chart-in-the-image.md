# 024: Install projects from a chart that ships with the platform

## Goal

The engine installs a project from the pinned `supabase-project` chart embedded in the binary, never from the chart repository on the internet. Creating a project needs no outbound connection from the platform API.

## Context

- Read `AGENTS.md`, `internal/engine/engine.go` (`locateChart` fetches `PROJECT_CHART` `CHART_VERSION` from `CHART_REPO` through the Helm SDK on every install), `deploy/versions.env` and `deploy/versions.go`, `docs/decisions/0011-engine-through-helm-sdk.md`.
- Why now: on the network the host is on today, the Go resolver inside the cluster gets only IPv6 addresses for `supabase-community.github.io` (a probe binary in a pod: `LookupIP("ip4")` answers "no such host", `"ip6"` answers four addresses, while `nslookup` in the same pod gets both), the pods have no IPv6 route, and every install fails with `dial tcp [2606:50c0:...]:443: connect: network is unreachable`. The root cause in DNS is not known and is not this task. Independently of it, a platform installed on a fresh server should not need the chart repository to be reachable to create a project.
- The chart archive is 7.4 KB, Apache 2.0 (the repository's `LICENSE`), and its SHA-256 for 0.8.4 is `19582153eadcf0ae77578ce9062cc80da86b81c762042cc0157b30f29b7b533e` as `helm pull` downloaded it on 2026-11-20. Check it yourself.
- The operator chart is still installed by `scripts/env.sh` with the Helm CLI on the host; that stays as it is.

## Scope

1. The project chart archive committed under `deploy/charts/` with the checksum pinned in `deploy/versions.env` (`PROJECT_CHART_SHA256`), embedded in the engine with `go:embed`, loaded with the Helm SDK's loader from memory. A unit test fails when the embedded archive's checksum or its `Chart.yaml` name and version do not match `deploy/versions.env`.
2. `locateChart` and anything else in the engine that reaches `CHART_REPO` goes away; the API never dials out to install a project. Keep `CHART_REPO` only where the host scripts still use it.
3. A script `scripts/fetch-project-chart.sh` that downloads the pinned version, checks the pinned checksum and writes the archive, for when the version is bumped; `docs/testing.md` or the relevant doc says how to bump.
4. A note next to the archive with its source and license.

## Out of scope

- The DNS behaviour itself, the operator chart, images.

## Acceptance criteria

- [ ] On today's network, where installs fail now: `make env-down; make env-up; make env-smoke` passes and `make e2e` passes twice.
- [ ] `grep -rn "LocateChart\|CHART_REPO" internal cmd` finds nothing.
- [ ] Prove the checksum test can fail: change one byte of the pinned checksum, the test fails; report the output.
- [ ] `make check`, `make check-selftest`, `make platform-smoke`, `make engine-test` pass; `git status --porcelain` is empty; `make env-down` leaves nothing behind.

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

Commit as soon as `make env-smoke` passes with the embedded chart. Before you stop, run `make env-down`. Never prune Docker globally. If the brief is wrong, stop and say so in the report.

## Report

In your final message: the outputs of `env-smoke` and both `make e2e` runs, the checksum you computed, the failing-test proof, anything in this brief that was wrong, and anything surprising. Commit your work on the current branch with a short English subject. Do not push.

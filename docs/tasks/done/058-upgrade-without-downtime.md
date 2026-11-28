# 058: An upgrade that does not stop every project

## Goal

Upgrading the platform restarts a project's Postgres only when something of that project's database pod really changes, and when it has to, projects move one at a time, each serving again before the next starts. The upgrade says it is done only when every project serves.

## Context

- Seen on a real server, upgrading from `0.9.0` to `1.0.0` with `sibilla-upgrade` (four projects): every project's `postgres-0` restarted within 45 s of each other, and for 3 to 4 minutes `rest` and `realtime` of every project crashed or were not ready (`tcp connect (...-postgres...:5432): timeout`). `install.sh` printed "Sibilla is upgraded" and "projects moved: 4" while all four were still down.
- The cause of the restart: the Postgres StatefulSet carries the backup sidecar and its `backup-spool` init container, whose image is `sibilla.local/sibilla-backup:<platform version>` (`internal/engine/values.go`, `BackupImage`; `scripts/dist.sh` tags all four images with the bundle's version). A new version is a new tag, so the pod template changes and the StatefulSet rolls, even when the backup code did not change.
- `install.sh`, `wait_projects_moved`, prints "waiting for N project(s) to move to this platform, one at a time", but only polls `moving_projects`: the reconciler in the API (`cmd/sibilla-api`, the reconciler and `internal/engine/generation.go`) decides the pace. Read how a project is "moved" (its generation) and when it counts as moved.
- `make upgrade-test` (`scripts/upgrade-test.sh`, `e2e/upgrade.ts`) failed on `main` for this reason: after the release step's upgrade to `999.0.0`, `after()` read REST and got 503 (`e2e/upgrade.ts:168`). The first upgrade of the test passed only because its checks ran later. The test also logs requests that failed during the upgrade (`requests.log`); today it tolerates REST failures "while Postgres restarted for its backups".
- Decision 0022 (upgrading an install) and `docs/install.md` "Upgrading" describe what an upgrade promises.

## Scope

1. The backup image's tag changes only when the image's content changes. Pick a way and say why in the report: for example a tag computed in `dist.sh` from what goes into the image (the Dockerfile, the pinned base image and WAL-G, and a reproducible build of `cmd/sibilla-backup`: `-trimpath`, `-buildvcs=false`, no build id), or another way with the same effect. The engine passes that tag to the chart values; the API learns it the way it learns `BackupImage` today. The same idea for any other image of ours inside a project's pods, if there is one (check the functions sidecars and anything else the engine renders with a platform image). The local environment (`scripts/env.sh`) must keep working.
2. When a project's pods do have to change, the reconciler moves one project at a time and waits until that project serves again (its Postgres ready, and the project's REST answering through the router, or the readiness of every Deployment and StatefulSet in its namespace, whichever is the honest signal) before it starts the next. A project that does not come back within a bound is reported and the next one goes on.
3. `install.sh --upgrade` reports done only when every project is moved and serving, or names the ones that are not, as today.
4. `make upgrade-test`: a project serves without a single failed REST request during an upgrade whose backup image did not change (the release step's repack keeps the same image content, so it is the natural place), and the tolerance for "REST failed while Postgres restarted" stays only for an upgrade that changes the backup image, if the test has one. The test passes from scratch.
5. Docs: decision 0022 or a short addition to it, `docs/install.md` "Upgrading" (what restarts and when).

## Out of scope

- Zero downtime for an upgrade that does change a project's database pod: one restart per project, one project at a time, is the goal.
- Upgrading upstream images, k3s or charts.

## Acceptance criteria

- [ ] Two bundles built from the same tree with different versions give the backup image the same tag, and a change to `cmd/sibilla-backup` gives it a new one (a unit or script test).
- [ ] `make upgrade-test` passes from scratch, and its release step's upgrade leaves the project's `postgres-0` pod with the same uid.
- [ ] When the image does change, the projects' Postgres pods restart one at a time (shown by their start times in the test's log), and `install.sh` waits for each.
- [ ] `make check` passes.

## Verification

From scratch. The box and the local environment are one each on this machine: run every command that starts them inside `flock /home/marcodellemarche/sibilla/.cache/env.lock <command>`, never a wait loop on `pgrep` inside the lock. A box from an earlier failed run may be kept: `make box-down` first, inside the lock.

```sh
make check
flock /home/marcodellemarche/sibilla/.cache/env.lock make upgrade-test
```

## Report

What was done; how the tag is computed and why; what "serving again" checks; the upgrade-test result and its duration; anything surprising.

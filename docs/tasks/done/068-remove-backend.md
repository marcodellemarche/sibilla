# 068: Removing a project's backend

## Goal

A project's backend can be removed while the project stays: the site, its deploys, custom domains, sign-in addresses, mail settings and access remain, the stack goes, and the database is kept as a final copy in the backups when backups are on. This is step 4 of the plan in decision 0026 (site-only projects).

## Context

- Decision 0026 (`docs/decisions/0026-site-only-projects.md`), "Plan" step 4, "Consequences" and "Decided by Marco", and the planned parts of `docs/spec/projects.md` and `docs/spec/sites.md`. Where the spec and the "Decided by Marco" list disagree, the list wins.
- Decided by Marco: with backups on, the final copy is required and it is the closed and verified WAL-G archive (no `pg_dump`); without backup settings, a removal is allowed only with an explicit `"without_copy": true` and the data is lost; function code goes with the backend; sign-in addresses and mail stay.
- Steps 2 and 3 are done (tasks 066 and 067): the `removing_backend` status (`PAUSING`) exists with the shared 409; `backend_generation` counts a project's backends (task 067 added it for this step); the site Ingress takes the API host while there is no backend and gives it to the stack's Ingress when its certificate is ready.
- Problems this step must fix (decision 0026, "Consequences"): a second backend on the same ref would write into the first backend's archive, and both start at timeline 1 so their segment names collide: each backend gets its own archive path (use `backend_generation`); Studio sessions do not recheck the project's status, so they must end when the backend goes; `install.sh --upgrade`'s wait must also wait for `removing_backend`.
- Backups: decision 0024 and task 059 (the sidecar, `wal-g wal-verify`, the key fingerprint recorded per base backup, `admin restore`).

## Scope

1. `DELETE /platform/projects/{ref}/backend` with the project's name in the body (and `"without_copy": true` when the install has no backup settings; refused otherwise); `removing_backend` while it runs; with backups, close the archive (a last WAL switch, the segment uploaded, `wal-verify`) and record it before the stack is deleted; then the stack and the namespace go, the functions' code and secrets rows are dropped, Studio sessions of the project end, and the project becomes `no_backend` with the site Ingress taking the API host again.
2. Each backend's archive path includes its generation, and `admin restore` finds a removed backend's archive by project and generation (say how in the spec).
3. `install.sh --upgrade` waits for `removing_backend` like for a move.
4. Unit tests for the route (name check, without_copy rules, statuses), the archive path per generation, the Studio sessions ending. E2e steps written in `e2e/test/no-backend.test.ts` (a removal with the site serving throughout; `admin restore` of the removed backend into a new project; a second backend on the same ref with new keys and its own archive), type-checked only: the planner runs the slow suites at the end.
5. Docs: the spec's planned parts this makes real become current; `docs/install.md` "Backups" for a removed backend's archive.

## Out of scope

- The console (step 5) and the `sibilla` CLI (step 6).

## Acceptance criteria

- [ ] The route's rules and the archive path per generation are covered by unit tests.
- [ ] `make check` passes.

## Verification

```sh
make check
```

Do not run `make e2e`, `make upgrade-test` or anything that starts the local environment or the box: the planner runs them once at the end of the batch.

## Report

What was done, the route's answers, how the archive is closed and found again, what is verified and what is not, anything surprising.

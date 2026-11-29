# 071: No write is lost when a backend is removed

## Goal

When a project's backend is removed with a final copy, nothing the app or anyone else writes after the copy is closed can be lost: the platform stops every way of writing to the database first, then closes and checks the copy, then takes the stack down.

## Context

- Task 068 (merged) removes a backend in the reconciler: it switches the WAL as `supabase_admin`, waits for the segment on S3, checks the archive with a plan pod (`sibilla-close-check`), records `backend_closed_at`, deletes the stack, then moves the rows. Read `docs/spec/projects.md` ("Removing a backend") and the reconciler's removal code. Its report: "Anything written between the switch and the namespace delete (roughly a minute or a few) is lost."
- Marco decided (2026-11-29): stop the writes first. A backend that never became healthy still goes without a copy (already the behaviour).
- The fence must not be captured by the copy: `ALTER SYSTEM`, `ALTER DATABASE`, `ALTER ROLE` or anything else written to the WAL would be replayed into a restored project and leave it locked. The fence has to be outside the database's own state, or undone before the switch in a way that is not in the copy, or undone by the restore. Choose and say why.
- The ways a project's database is written today: the app through the project's public host (Traefik, the project's Ingress, Envoy, then PostgREST, GoTrue, Storage, Realtime, the functions runtime), direct Postgres connections through the platform's database router (decision 0013), pg_cron jobs and anything else that runs inside the database, the platform itself (the API's own connections). Check each in the code and the chart's values.
- While the backend is being removed the project is `removing_backend` (`PAUSING`); the site keeps serving and the site Ingress takes the API host back only at the end (tasks 063, 066, 068).

## Scope

1. Before the WAL switch: the project's public API host and its direct database connections stop accepting requests (with a clear answer: the same 503 JSON the sites server gives a project without a backend, or a 503 of the router with the same message), the project's own services that write (PostgREST, GoTrue, Storage, Realtime, the functions runtime, Studio, meta) are stopped or cut off, open connections other than the platform's are ended, and pg_cron is kept from running. Say how each is done.
2. Then the switch, the upload, the check, as today; and only then the stack goes.
3. If the copy fails, the fence is lifted and the backend serves again (as today a failed copy leaves the backend running), and the failure is visible in the project's status or audit as today.
4. Unit tests for the order (fence, switch, check, delete; fence lifted on failure) and for each fence; e2e steps in `e2e/test/no-backend.test.ts` that write in a loop during a removal and find every acknowledged write in the restored project, type-checked only.
5. `docs/spec/projects.md` and `docs/install.md`: no more "stop your app's writes first".

## Out of scope

- Zero downtime: the backend is going away, the app is expected to stop.

## Acceptance criteria

- [ ] The order and each fence are covered by unit tests; nothing the fence does is in the copy.
- [ ] `make check` passes.

## Verification

```sh
make check
```

Do not run `make e2e`, `make upgrade-test` or anything that starts the local environment or the box: the planner runs the slow suites once at the end.

## Report

What was done, each way of writing and how it is fenced, what is verified and what is not, anything surprising.

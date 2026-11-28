# 067: Adding a backend to a project

## Goal

A project without a backend gets one on the same ref: its site address, deploys, custom domains and access stay as they are, the stack comes up, and the official CLI and supabase-js work against it. This is step 3 of the plan in decision 0026 (site-only projects).

## Context

- Decision 0026 (`docs/decisions/0026-site-only-projects.md`), "Plan" step 3, "Consequences" and "Decided by Marco", and the "planned" parts of `docs/spec/projects.md` and `docs/spec/sites.md`. Where the spec and the "Decided by Marco" list disagree, the list wins.
- Step 2 is done (task 066): the `no_backend` status (`INACTIVE`), `"backend": false` on create, the shared 409 on every backend route, the site Ingress with the API host and the 503 from `serve-sites` while there is no backend, the quota counting backends. Read its report in the git log of `task/066-no-backend` and its code.
- The design found problems in today's code that this step must fix (decision 0026, "Consequences"): `failIfOverdue` counts from `created_at`, so a project older than 15 minutes would be failed as soon as a backend is added (record `backend_requested_at` and count from it); `EnsureSyncToken` keeps a row it finds, so a new backend would get the old token's hash (clear the row in the same transaction); the applied revisions must be set to the current ones.
- Task 058's pace: a project's stack comes up through the reconciler like a create; it must respect the one-at-a-time moves.
- The quota counts backends: adding one to an organization at its `max_projects` is refused with the quota's message.

## Scope

1. `POST /platform/projects/{ref}/backend` (our own route; the spec names the body and answers): moves a `no_backend` project to `creating` with `backend_requested_at`, clears the sync token row, sets the applied revisions, checks the quota; answers 409 for any other status.
2. The site Ingress drops the API host once the stack's own Ingress serves it (no gap where `<ref>.<domain>` has no certificate: same care as task 063's move).
3. The deadline counted from `backend_requested_at` when it is set.
4. Tests: unit tests for the route (statuses, quota, the cleared token, the revisions), the deadline; e2e (extend `e2e/test/no-backend.test.ts` or a new file): a site-only project with a live deploy and a custom domain gets a backend, its site address and deploys are unchanged and serve throughout, the API host answers the stack once it is healthy, the CLI links, pushes a migration and deploys a function, supabase-js reads a row.
5. Docs: the spec's planned parts this makes real become current.

## Out of scope

- Removing a backend (step 4), the console (step 5), the `sibilla` CLI (step 6).
- A `Retry-After` on the 503.

## Acceptance criteria

- [ ] A site-only project gets a backend; the site serves throughout; the CLI and supabase-js work after.
- [ ] A project older than 15 minutes is not failed by the deadline when it gets a backend.
- [ ] `make check` passes; the e2e files touched pass.

## Verification

From scratch. The box and the local environment are one each on this machine and other runs use them. On this host, unset `LD_LIBRARY_PATH` or Chromium does not start:

```sh
make check
flock /home/marcodellemarche/sibilla/.cache/env.lock env -u LD_LIBRARY_PATH bash -c 'make env-down; SIBILLA_E2E_FILES=no-backend,sites,domains,api,sibilla make e2e'
```

## Report

What was done, the route's answers, test results, anything surprising.

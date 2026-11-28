# 066: Projects without a backend

## Goal

A project can be created with no backend: it has a ref, a name, a site with its own certificate, custom domains and access, and no namespace and no stack. This is step 2 of the plan in decision 0026 (site-only projects).

## Context

- Decision 0026 (`docs/decisions/0026-site-only-projects.md`), "Decision", "Consequences", "Plan" step 2 and "Decided by Marco", is the source; the spec is the "planned" sections at the end of `docs/spec/projects.md` and `docs/spec/sites.md`. Where the spec and the "Decided by Marco" list disagree, the list wins.
- Step 1 is done (task 063): every live project already has its site Ingress `sibilla-site-<ref>` in `sibilla-system`, independent of its stack. Read how it is written and synced (the reconciler, `internal/engine`).
- Decided by Marco and relevant here: `max_projects` counts backends, not projects; the status word is `site only` (that word is the console's, task 5 of the plan; the API's status is the decision's `INACTIVE`); `<ref>.<domain>` answers a clear 503 for a project with no backend, with its own certificate.
- Read the problems the design found in today's code that this step must respect (decision 0026, "Consequences"): for example `failIfOverdue` counting from `created_at`, and routes that do not check the project's status today.

## Scope

Exactly step 2 of the plan:

1. The two statuses (`no_backend`, published as `INACTIVE`; `removing_backend`, published as `PAUSING`) and their migration; the reconciler leaves `no_backend` alone.
2. `"backend": false` on `POST /v1/projects` (the default stays a backend), and the quota counting backends.
3. Every route that needs the stack answers one shared 409 for a project with no backend (the decision lists them; include the ones the design found unguarded today). Site routes, domains, access tokens and project delete work in any live status.
4. `<ref>.<domain>` is answered by the sites server while there is no backend: 503 with a JSON message and CORS headers, with its own certificate (extend the site Ingress of task 063, and its admission policy, only as far as this needs).
5. Deleting a project with no backend removes its site Ingress and rows.
6. Tests: unit tests for the statuses, the quota, the 409 guard on every backend route (a table test over the routes), the 503; e2e: create a project without a backend, it has no namespace, a deploy serves with a valid certificate, a custom domain works, the official CLI's `link` stops with its paused message, supabase-js reads the 503's message, delete removes everything.
7. Docs: the planned sections of `docs/spec/projects.md` and `docs/spec/sites.md` that this step makes real become current.

## Out of scope

- Adding or removing a backend (steps 3 and 4), the console (step 5), the `sibilla` CLI (step 6).

## Acceptance criteria

- [ ] A project created with `"backend": false` has no namespace, serves its site and its custom domains with valid certificates, and does not count against `max_projects`.
- [ ] Every backend route answers the shared 409 for it; `link` and supabase-js fail with clear messages.
- [ ] `make check` passes; the new e2e and the existing `sites`, `domains`, `projects` e2e files pass.

## Verification

From scratch. The box and the local environment are one each on this machine and other runs use them: run every command that starts them inside `flock /home/marcodellemarche/sibilla/.cache/env.lock bash -c 'make env-down; <command>'`, never a wait loop on `pgrep` inside the lock. A long final run of the planner may hold the lock for an hour or two: write and unit-test meanwhile.

```sh
make check
flock /home/marcodellemarche/sibilla/.cache/env.lock bash -c 'make env-down; SIBILLA_E2E_FILES=<the new file>,sites,domains,projects make e2e'
```

## Report

What was done, the routes and their answers, test results, anything surprising.

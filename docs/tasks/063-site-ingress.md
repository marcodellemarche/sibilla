# 063: Every project's site has an Ingress of its own

## Goal

Every live project's site host, `<ref>.site.<domain>`, is served by an Ingress of its own in `sibilla-system`, with its own certificate when the install has an issuer, independent of the project's stack. This is step 1 of the plan in decision 0026 (site-only projects), so that adding or removing a backend later never touches the site's certificate.

## Context

- Decision 0026, "Decision", "Consequences" and "Plan" step 1, is the source; the spec is the "planned" sections at the end of `docs/spec/projects.md` and `docs/spec/sites.md`. Read the "Decided by Marco" list at the end of 0026: where the spec says otherwise, the list wins.
- Today the site host's certificate comes from the project's own Ingress in its namespace (decision 0018, `internal/engine`, the operator chart's values). Custom domains (decision 0023, task 050) already use one Ingress per domain in `sibilla-system`, written by the API in one allowed shape (a Role and a ValidatingAdmissionPolicy in `deploy/platform.yaml`) and kept in line by the reconciler: follow that pattern, extend the policy so it allows this shape and nothing more.
- Moving existing projects: the project's template stops naming the site host, which changes the project's rendered values, so it goes through the platform move of task 058 (one project at a time, each serving again before the next). Make sure the site never loses its certificate during the move: the new Ingress and its certificate come first, the project's own route for the site host goes after.

## Scope

1. The API writes and deletes `sibilla-site-<ref>` in `sibilla-system` with the site host and, with an issuer, its certificate; the reconciler keeps the set in line with the projects table (created for every live project, deleted with the project), like the domain Ingresses.
2. The admission policy and the API's Role allow exactly this shape (the host must be `<ref>.site.<domain>` of the Ingress's own name, the backend must be `sibilla-sites`), and the e2e suite proves each wrong shape is refused.
3. The project's template no longer carries the site host, applied through the next platform move.
4. Tests: unit tests for the Ingress's shape and the reconciler; e2e that a new project's site has a valid certificate from its own Ingress, and that an existing project keeps a valid site certificate across `make upgrade-test` (add the check there).
5. Docs: decision 0018 or 0020 gets a line, `docs/spec/sites.md` (the planned section becomes current for this part), `docs/install.md` if certificates per project change in count.

## Out of scope

- Everything else in decision 0026's plan (projects without a backend, adding, removing, console, CLI).

## Acceptance criteria

- [ ] A new project's site answers with a valid certificate from `sibilla-site-<ref>`.
- [ ] `make upgrade-test` passes, and an existing project's site keeps a valid certificate through the move.
- [ ] The policy refuses each wrong shape in the e2e suite.
- [ ] `make check` passes.

## Verification

From scratch. The box and the local environment are one each on this machine and other agents use them: run every command that starts them inside `flock /home/marcodellemarche/sibilla/.cache/env.lock <command>`, never a wait loop on `pgrep` inside the lock.

```sh
make check
flock /home/marcodellemarche/sibilla/.cache/env.lock env SIBILLA_E2E_FILES=sites,domains,console-site make e2e
flock /home/marcodellemarche/sibilla/.cache/env.lock make upgrade-test
```

## Report

What was done, the move's order and why the site never lost its certificate, test results, anything surprising.

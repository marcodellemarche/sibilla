# 069: Site-only projects in the console

## Goal

In the console a person creates a project with or without a backend, sees a project without one with only the pages that make sense, adds a backend to it, and removes a project's backend. This is step 5 of the plan in decision 0026 (site-only projects).

## Context

- Decision 0026 (`docs/decisions/0026-site-only-projects.md`), "Plan" step 5 and "Decided by Marco"; the spec's console parts (`docs/spec/projects.md`, `docs/spec/console.md`). Where the spec and the "Decided by Marco" list disagree, the list wins.
- The API, all already defined: `POST /v1/projects` takes `"backend": false` (task 066), a project without a backend is `INACTIVE`, removing one is `PAUSING`; `POST /platform/projects/{ref}/backend` adds one (task 067, answers 202 `COMING_UP`, 409 for another status, 403 at the quota); `DELETE /platform/projects/{ref}/backend` with the project's name and, when the install has no backup settings, `"without_copy": true` (task 068, being built in parallel: follow the spec's shape; the planner merges both). Every backend route answers one shared 409 for a project without a backend.
- Decided by Marco: the status word is `site only`, in the success color; without backups, removing is allowed with an explicit choice and the dialog says the data is lost.
- The console: `cmd/sibilla-console/web` (React), the design system in `docs/design/system.md`, task 062's shared page header and switcher, task 060's hiding of deleted projects. Rules: labels and data only, no explanatory prose, mobile first, both schemes, every element works.
- The console server forwards `/api/*` to the platform API through an allow-list (`cmd/sibilla-console`): add the two backend routes there.
- The tour (`make demo`, task 064/065): add one site-only project to its made-up data, and make add and remove work there too.

## Scope

1. The new project dialog: a Backend switch (on by default).
2. A project without a backend: the menu has Overview, Site and Settings (and Access tokens as today); the backend sections are not there. The Overview shows the site and one action, Add backend. The status word `site only`.
3. Add backend: a confirm dialog, then the project comes up like a new one.
4. Remove backend, in Settings next to Delete: a dialog where the project's name is typed; when the install has no backup settings it shows that the data is lost and needs an explicit choice; `PAUSING` while it runs.
5. The tour's made-up platform and data cover all of the above.
6. Unit tests, the console's Go tests for the allow-list, the tour's test (`make demo-test`, it needs no environment); e2e steps for the console written in the console e2e files and type-checked only.
7. `docs/spec/console.md`.

## Out of scope

- The `sibilla` CLI (step 6). Any API change.

## Acceptance criteria

- [ ] `make check` passes; `make demo-test` passes with the site-only steps.

## Verification

```sh
make check
make demo-test
```

Do not run `make e2e` or anything that starts the local environment or the box: the planner runs the slow suites once at the end. On this host `make demo-test` needs `env -u LD_LIBRARY_PATH`.

## Report

What was done, screenshots' paths (from the tour), what is verified and what is not.

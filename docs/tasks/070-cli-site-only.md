# 070: Site-only projects in the `sibilla` CLI

## Goal

The whole life of a site-only project runs through `sibilla` alone: create one without a backend, deploy its site, add a backend, remove it. This is step 6 of the plan in decision 0026 (site-only projects).

## Context

- Decision 0026 (`docs/decisions/0026-site-only-projects.md`), "Plan" step 6 and "Decided by Marco"; the spec's CLI parts (`docs/spec/cli.md`, `docs/spec/projects.md`).
- The API, all already defined: `POST /v1/projects` with `"backend": false` (task 066); `INACTIVE` for no backend, `PAUSING` while one is removed; `POST /platform/projects/{ref}/backend` (task 067); `DELETE /platform/projects/{ref}/backend` with the project's name and `"without_copy": true` when the install has no backup settings (task 068, built in parallel: follow the spec's shape). Every backend route answers one shared 409 for a project without a backend, and the official CLI's `link` stops on `INACTIVE` with "project is paused".
- The CLI: `cmd/sibilla` (task 036), its look in `docs/design/system.md` ("The terminal"); `sibilla link` wraps the official CLI's.

## Scope

1. `sibilla create <name> [--no-backend]` if there is no create today, or the flag on the existing one.
2. `sibilla backend add` and `sibilla backend remove` for the linked project (or `--project`); remove asks for the project's name to be typed (or `--confirm <name>` for scripts) and, without backups, needs `--without-copy`.
3. `sibilla link` on a project without a backend links it for `sibilla deploy` and says that the backend commands need a backend, instead of failing inside the official CLI.
4. `sibilla projects` shows `site only` for such a project.
5. Unit tests against the CLI's fake API; e2e steps written in `e2e/test/sibilla.test.ts` (the whole life through `sibilla` alone), type-checked only.
6. `docs/spec/cli.md`.

## Out of scope

- The console (step 5). Any API change.

## Acceptance criteria

- [ ] `make check` passes.

## Verification

```sh
make check
```

Do not run `make e2e` or anything that starts the local environment or the box: the planner runs the slow suites once at the end.

## Report

What was done, the commands and their output on the fake API, what is verified and what is not.

# 060: A deleted project is gone from the console at once

## Goal

Once a person confirms the delete of a project, the console no longer lists it, offers it in the project switcher, or opens any of its pages, even while the platform is still taking its stack down.

## Context

- After `DELETE /v1/projects/{ref}`, the API answers the project with status `GOING_DOWN` (`cmd/sibilla-api/projects.go`) for about a minute, until its namespace is gone and it leaves the list. Seen on a real server: the Projects page showed the deleted project as "going down", clickable, and its pages opened.
- The console's pages: `cmd/sibilla-console/web/src/pages/Projects.tsx` (the list), the project switcher in the shell, the project pages (`Overview.tsx`, `Settings.tsx`, `Site.tsx`, `Studio.tsx` and the rest), `NotFound.tsx` for a project that is not there. Status words and kinds are in `status.ts`; polling in `poll.ts` and `queries.ts`.
- Rules for the console's interface: labels and data only, no explanatory prose.

## Scope

1. The Projects list and the switcher leave out projects whose status is `GOING_DOWN` or `REMOVED`.
2. A project page for such a project shows the not-found page, the same as for a ref that does not exist (a person who had it open in another tab, or a bookmark).
3. The delete dialog's success goes to the Projects list (check it already does) where the project is not shown.
4. Unit tests for the filter, and an e2e check in the file that already deletes a project from the console (`git grep -ln "Delete" e2e/test/console*.test.ts`): right after the delete, the list does not show the project and its overview URL answers the not-found page.
5. `docs/spec/console.md` if it describes the list's contents.

## Out of scope

- The API's list: it keeps answering `GOING_DOWN`, as the official API does.

## Acceptance criteria

- [ ] After a delete, the project is in neither the list nor the switcher, and its pages show not-found, while the API still answers it `GOING_DOWN`.
- [ ] `make check` passes; the e2e file you touched passes.

## Verification

The local environment is one on this machine: run every command that starts it inside `flock <repo>/.cache/env.lock <command>` (the lock is in the main checkout's `.cache/`), never a wait loop on `pgrep` inside the lock.

```sh
make check
flock <repo>/.cache/env.lock env SIBILLA_E2E_FILES=<the file> make e2e
```

## Report

What was done, the test results, anything surprising.

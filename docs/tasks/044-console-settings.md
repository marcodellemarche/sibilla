# 044: Settings

## Goal

A project's Settings page: the sign-in addresses, the API keys, the function secrets and the delete. With it milestone 4 is complete, and the suite walks its exit in one browser test.

## Context

Read `docs/decisions/0021-console-react-studio-inside.md`, `docs/spec/projects.md` ("Auth URL settings", "Secrets", the api-keys rows), `docs/spec/console.md`, `docs/design/mockups/settings.png`, `docs/design/system.md` and the application in `cmd/sibilla-console/web/`.

Facts: `PATCH .../config/auth` restarts the project's auth once per change and the new settings are live usually within a minute, at most about two; `GET` answers what is stored, not what is live. Two PATCHes at once are last writer wins. The platform never answers a secret's value, only its digest. There is no route that renames a project.

## Scope

1. **Allow list**: `GET` and `PATCH /v1/projects/{ref}/config/auth`, `GET`, `POST` and `DELETE /v1/projects/{ref}/secrets`. Nothing else.
2. **General**: the name and the ref, read-only, the ref with Copy. No rename: there is no route.
3. **Sign-in addresses**: the site URL and the allowed redirect addresses, one per line (the API's comma-separated string). Save sends only the fields that changed, is disabled with nothing changed, and shows the API's refusal next to the form without losing what was typed. After a save it says the change is being applied, which takes about a minute. Leaving with changes not saved asks first, by the router and by the browser.
4. **API keys**: the publishable key with Copy. The secret key is not on the page until asked: `POST /_console/projects/{ref}/secret-key` (session, forgery token, `Origin`, `no-store`) answers that one key and nothing else; "Reveal" asks for it, "Hide" forgets it, it has Copy, and it is in that component's state only: not in the query cache, not in browser storage, gone when leaving the page. One line says what it can do (it passes row-level security) and that it belongs on a server. `GET .../api-keys` through the proxy keeps answering without it. No log line holds it.
5. **Function secrets**: the names, when each was last written, in the order the API answers; "Add secret" is a dialog with name and value (the value in a `textarea`, never shown again), which says when the name exists that it replaces it; Remove asks by a dialog that names it. The API's refusals (a `SUPABASE_` name, a name that is no variable) are shown as they are. After a write one line says a function picks it up within seconds. The value never stays in the query cache.
6. **Delete**: moves here from the overview, with the dialog where the name is typed. What goes with it is said: the database, the files, the functions and the site.
7. **The menu**: the Project group with Settings. A project that is not healthy shows General and Delete, and says why the rest is not there yet.
8. **Tests**. Go: the new entries of the allow list, each refusal of the secret key route on its own, that its answer holds that key only (with the API's real list as the fixture, the legacy `service_role` included), that nothing of it is logged. `node --test`: the addresses' lines to and from the API's string, which fields changed. e2e in the Playwright browser: change the addresses and see the API's `GET` answer them, a refused one keeps what was typed; reveal and hide the secret key and find it nowhere on the page, in storage or in an answer before and after; add a secret and read it from a deployed function, replace it, remove it; delete. **The milestone's exit**, in one test of its own, at 1440 and again at 390 px: sign in, create a project, open a table, the users, a bucket and the site, change a secret, roll a deploy back, with no page of the console left but for what the test does on purpose (`sibilla deploy` in between).
9. **Docs**: `docs/spec/console.md`, `docs/architecture/overview.md` if it changes, `docs/testing.md`.

## Out of scope

- Renaming, transferring or pausing a project; members; custom domains; mail templates; any new route of the platform API.
- `docs/status.md`, `docs/handoff.md`, `docs/backlog.md`, `docs/roadmap.md` (the planner's).

## Acceptance criteria

- [ ] Everything in Scope; `make check` and `make e2e` green from scratch, counts in the report.
- [ ] Deliberate breaks, each caught by a named test: the secret key route without the forgery token, from another origin, answering the whole list; the secret key kept in the query cache; the proxy's `api-keys` with the secret one left in; an unchanged field sent; a secret's value kept after the dialog closes; Save losing what was typed on a refusal.
- [ ] Screenshots at 1440 and 390 px, dark and light, next to the mockup in the report. The first page still weighs at most 150 kB compressed.

## Verification

```sh
make check
go test -race ./cmd/sibilla-console ./cmd/sibilla-api
env -u LD_LIBRARY_PATH make e2e
make env-down
```

Other containers on this machine (`cele-*`, `ctlptl-registry`, `kind-control-plane`) are not yours. While working, `make env-up` once, `make env-console` (or `make env-api`) after a change, one test file at a time; one whole `make e2e` from scratch at the end, the planner reruns it. No `pkill -f` with a word of your own command line. Name the files you add to a commit, never `git add -A`. Keep what you need in `.cache/`, not in `/tmp`. Short English subjects, no trailers, no push, no `ssh` to any server.

## Report

What was done and not, the breaks with the test that caught each, the numbers, what differs from the mockup, and what is left for the milestone's exit on a fresh server.

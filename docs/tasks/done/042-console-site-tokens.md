# 042: Site and access tokens in React

## Goal

The console's two remaining template pages, Site and Access tokens, are pages of the React application. No Go template is left: the Go server serves files, JSON routes and the Studio hand-off.

## Context

Read `docs/decisions/0021-console-react-studio-inside.md`, `docs/spec/console.md` (what the two pages do today, every sentence of it still holds), `docs/spec/sites.md`, `docs/design/system.md`, `docs/design/mockups/site.png`, and the application of task 041 in `cmd/sibilla-console/web/`: its `Shell`, `ui.tsx`, the polling and the dialogs are what the new pages are built from. `.cache/mockups/` (not in git) holds the mockups' markup, for structure and sizes only.

## Scope

1. **Allow list**: `POST /platform/projects/{ref}/site/rollback`, `GET` and `POST /platform/access-tokens`, `DELETE /platform/access-tokens/{id}` (the id's exact shape). Nothing else. The answer of `POST /platform/access-tokens` holds the new token's plaintext once: it is the one answer of the proxy a token may be in, it is `no-store`, and no log line holds it.
2. **Site** (`/projects/{ref}/site`): the mockup's page with the spec's content. The address (a link only when something is live), "Visit site" when something is live, the deploy command with Copy, the table (Deploy, State, Content, Deployed, Action; the newest 100), one button per row that is not live: "Roll back to deploy 3" below the live one, "Make deploy 5 live" above it or with nothing live. A project that is not healthy, one with nothing deployed, and a live deploy outside the listed ones have their own words, as in the spec.
   - The rollback asks no confirmation. While one is being asked every button is disabled. A success is a notice and the list read again; a refusal is the API's message; a 5xx, no answer, a 3xx, or a 2xx that names another deploy says that the platform did not confirm it, so it may have happened, and reads the list again. It is never sent twice by itself.
   - The list follows a deploy made from a terminal: read again every 30 s while the tab is visible, and when it becomes visible. A failed background read keeps the list and says so.
   - Times as on the overview ("18 minutes ago"), with the UTC time in `title` and for a screen reader.
3. **Access tokens** (`/access-tokens`): the caller's tokens, newest first, revoked and expired ones said as such with their words; a create dialog (name; "expires in": never, 30 days, 90 days, as the API's `expires_in_hours`); the plaintext shown once, in a notice with Copy and "copy it now, it is shown once", kept only in that page's state: not in the query cache, not in browser storage, gone when leaving the page or with "I copied it". Revoke asks by a dialog that names the token, because it cannot be undone. The `console` token of the session itself is marked "this session" if the API lets us tell it apart; if it does not, say so in the report and leave it.
4. **What goes away**: `templates/`, `static/console.css`, the notices of the session, `withSession`'s form part, `POST /sign-out` and the form routes, the template rule in `docs/design/check.mjs` (its rules on the application stay). `/static/tokens.css` and `/static/mark.svg` stay only if something still loads them. The server's own not-found page and the Studio hand-off's failures are small pages of their own, with no template engine: a failed hand-off (409 while the project is not healthy, 404, 502) names what happened and links back to the project.
5. **The router owns every address** now: links are `<Link>`s, the full navigations task 041 needed go away, and `/projects/{ref}/anything-else` and any other unknown path keep being the not-found page.
6. **Tests**: the Go tests of the template pages become tests of the allow list and of the pure parts; nothing they proved is lost (list in the report where each one went, or why it no longer applies: the forgery check, the ref's escaping, the rollback never sent twice, the notice shown once). `e2e/test/console-site.test.ts` and the token part of `console.test.ts` drive the pages in the Playwright browser: deploy twice with `sibilla`, see both, roll back and forward by the buttons and check what the site serves each time; a deploy made while the page is open appears without a reload; create a token, use it with `sibilla whoami`, revoke it, `sibilla whoami` fails; the plaintext is nowhere on the page after coming back to it; 390 px; titles.
7. **Docs**: `docs/spec/console.md`, `docs/architecture/overview.md` and `docs/testing.md` where they change.

## Out of scope

- Studio in the page (043), Settings (044), new routes of the platform API.
- `docs/status.md`, `docs/handoff.md`, `docs/backlog.md`, `docs/roadmap.md` (the planner's).

## Acceptance criteria

- [ ] Everything in Scope; `make check` and `make e2e` green from scratch, counts in the report.
- [ ] No `html/template` in `cmd/sibilla-console`.
- [ ] The first page still weighs at most 150 kB compressed.
- [ ] Deliberate breaks, each caught by a named test: a rollback sent again after a 502; a button left enabled while one is being asked; the plaintext kept in the query cache; a token id of another shape forwarded; a 2xx for another deploy taken as a success; the list not read again; the rollback without the forgery token.
- [ ] Screenshots of both pages at 1440 and 390 px, dark and light, in `.cache/console-app/`, next to the mockup in the report.

## Verification

```sh
make check
go test -race ./cmd/sibilla-console ./cmd/sibilla-api
env -u LD_LIBRARY_PATH make e2e
make env-down
```

Other containers on this machine (`cele-*`, `ctlptl-registry`, `kind-control-plane`) are not yours. While working, `make env-up` once, `make env-console` (or `make env-api`) after a change, one test file at a time; one whole `make e2e` from scratch at the end, the planner reruns it. No `pkill -f` with a word of your own command line. Name the files you add to a commit, never `git add -A`. Keep what you need in `.cache/`, not in `/tmp`. Short English subjects, no trailers, no push, no `ssh` to any server.

## Report

What was done and not, where each old test went, the breaks with the test that caught each, the numbers, what differs from the mockup, and what task 043 should know.

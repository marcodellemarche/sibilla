# 043: The backend sections in the console

## Goal

Database, Authentication, Storage, Functions and Realtime are pages of the console that show the project's stock Studio in a frame, each with "Open in Studio". A person opens a table, the users and a bucket without leaving the console, on a desktop and on a phone.

## Context

Read `docs/decisions/0021-console-react-studio-inside.md`, `docs/spec/console.md` ("Studio"), `docs/design/mockups/database.png`, the brief of task 040 (`040-studio-in-a-frame.md`: what the proxy does for a frame) and the application in `cmd/sibilla-console/web/`.

Facts:

- The console's policy lets it frame `https://*.studio.<domain>` only, and a redirect is checked too, so a frame cannot load `/projects/{ref}/studio` of the console: it loads the ticket's address directly.
- A ticket lives 60 seconds and works once. Studio's session is a cookie of the Studio host, tied to the console token.
- The policy has no `unsafe-inline`: a `style` attribute is refused, and an iframe without a stylesheet's size is 300 by 150, where Studio shows its phone layout (this failed the suite once).
- The frame is another origin: the console cannot read its address, its errors or its content. Only the `load` event arrives, for a 403 too.
- A frame narrower than about 768 px gets Studio's phone layout, whose section menu is not where the desktop one is. The proxy's stylesheet (`cmd/sibilla-api/studio-frame.go`) hides `header.h-11` and the icon rail at every width. Nobody has looked at that layout yet.

## Scope

1. **The address of a section**: `POST /_console/projects/{ref}/studio` with `{"section": "database"}` answers `{"url": ...}`, the ticket's address, `no-store`. The session, the forgery token, the `Origin` and the fixed list of sections as everywhere. The url has to be on that project's own Studio host, checked on the server: anything else is 502. `GET /projects/{ref}/studio?section=` stays for the tab.
2. **The pages**: `/projects/{ref}/database` with the tabs Tables, SQL and Policies (`/database`, `/database/sql`, `/database/policies`), `/authentication` (users), `/storage`, `/functions`, `/realtime`. A thin header (the project's name and the section as `h1`, the tabs, "Reload", "Open in Studio"), and the frame filling what is left of the window, with no second scroll bar. One frame per page, mounted anew for each section and each tab, so the back button of the browser goes through the console's pages and never through a spent ticket. A `title` on the frame. While it loads, a line says Studio is opening; the focus is not stolen.
3. **States**: a project that is not healthy shows its status and why, keeps polling, and the frame opens by itself once it is. A refused ticket (409, 404, 502) is the API's message and a way to try again. A frame that sends no `load` in 30 s says so, with Reload and Open in Studio. A 401 lands on sign-in.
4. **The menu**: the five entries are links of the application, current when open, disabled with the reason while the project is not healthy. "Studio ↗" goes away from them.
5. **The phone**: at 390 px, look at what Studio shows in the frame for each of the seven pages and make it usable: the tables of the project can be reached and a table opened, the users listed, a bucket opened. What the proxy's stylesheet has to hide, keep or move there is in scope (`cmd/sibilla-api`, with the rules tied to the pinned Studio as task 040's). No page of ours scrolls sideways; a wide table scrolls inside the frame. Say in the report what is still awkward.
6. **Tests**. Go: the new route's refusals one by one, a url on another host. e2e, in the Playwright browser, on both targets: for each page the frame ends on its own Studio path and shows a word only that page holds, with Studio's header and icon menu hidden; a table made by a migration is opened in the frame and its rows are there; the tabs; back and forward between sections, each time a working frame; a project coming up whose Database page opens by itself; "Open in Studio" is the whole Studio; sign-out closes it; at 390 px a table, the users and a bucket are reached by tapping. The run fails on any host but the console's and the project's Studio, and on a `console.error` of the console's own pages.
7. **Docs**: `docs/spec/console.md`, `docs/testing.md` if it changes, and the note next to the Studio pin in `deploy/versions.env` if an upgrade now has to pass more.

## Out of scope

- Changing Studio's image, environment or the Envoy configuration; a light theme inside the frame.
- Settings (044). New routes of the platform API.
- Keeping frames alive in the background to make a section open faster.
- `docs/status.md`, `docs/handoff.md`, `docs/backlog.md`, `docs/roadmap.md` (the planner's).

## Acceptance criteria

- [ ] Everything in Scope; `make check` and `make e2e` green from scratch, counts in the report.
- [ ] Deliberate breaks, each caught by a named test: the route without the forgery token; a url on another host accepted; a section that is not in the list; the ticket asked once and reused by a second frame; the frame with no size; the frame left over a page that is not healthy; the hidden header shown at 390 px, if it is hidden there.
- [ ] Screenshots of the seven pages at 1440 and 390 px, in `.cache/console-app/`, the Database one next to the mockup in the report.

## Verification

```sh
make check
go test -race ./cmd/sibilla-console ./cmd/sibilla-api
env -u LD_LIBRARY_PATH make e2e
make env-down
```

Other containers on this machine (`cele-*`, `ctlptl-registry`, `kind-control-plane`) are not yours. While working, `make env-up` once, `make env-console` (or `make env-api`) after a change, one test file at a time; one whole `make e2e` from scratch at the end, the planner reruns it. No `pkill -f` with a word of your own command line. Name the files you add to a commit, never `git add -A`. Keep what you need in `.cache/`, not in `/tmp`. Short English subjects, no trailers, no push, no `ssh` to any server.

## Report

What was done and not, the breaks with the test that caught each, the numbers (tests, kB, seconds to a table's rows in the frame), what differs from the mockup, how the phone works, and what an upgrade of the Studio image will most likely break.

# 041: The console's shell in React

## Goal

The console is a React application served as static files by the Go console: sign-in, projects (list, create, delete), the project's menu and its overview, at desktop and phone width. The access token stays on the server. The pages not moved yet (Site, access tokens) keep working as they are.

## Context

Read `docs/decisions/0021-console-react-studio-inside.md` and `0014-console.md`, `docs/spec/console.md`, `docs/design/system.md`, `docs/design/tokens.css`, and look at the images in `docs/design/mockups/` (`projects.png`, `overview.png`). `spikes/console-react/` is the experiment: `server/` shows the allow list and the forgery check, and its `FINDINGS.md` what went wrong there. Copy no code from it without reading it again. The console today is `cmd/sibilla-console`.

## Scope

1. **The application**, in `cmd/sibilla-console/web/`: Vite, React, TypeScript, `react-router` and `@tanstack/react-query`, every version exact, a committed lockfile, no other runtime dependency. No component library, no Tailwind: plain CSS files on the variables of `docs/design/tokens.css`, which the application imports from there. No color, size or font of its own outside the tokens, held by the `design tokens` check the same way it holds `static/console.css`. No external request of any kind, no inline script, no `eval`.
2. **The build**: `npm ci`, type check and build in a pinned Node stage (image by digest in `deploy/versions.env`) of `deploy/console/Dockerfile`, the output embedded with `go:embed`. A clean checkout must pass `go vet ./...`, `go test ./...` and `make check` without Node having built anything. `make check` gains a `console web` step: type check, unit tests with `node --test`, and the build. `make console-dev` runs Vite against a running environment's console. `index.html` is served `no-store`, hashed assets `immutable`; what a request cannot find is `index.html` only for a page of the application, never under `/api/`, `/_console/`, `/static/` or `/assets/`. Compressed copies of the assets are served when asked for.
3. **The server side**, Go standard library:
   - `POST /_console/sign-in` (JSON email and password), `POST /_console/sign-out`, `GET /_console/session` (email and forgery token, 401 without one). The same session store and cookie as today.
   - `/api/...`: a fixed list of method and path pattern, nothing else forwarded, with the session's token added: `GET /v1/organizations`, `GET` and `POST /v1/projects`, `GET` and `DELETE /v1/projects/{ref}`, `GET /v1/projects/{ref}/api-keys`, `GET /platform/projects/{ref}/site`. Match the escaped path, refuse any percent sign, `..`, empty segment, backslash and control character. The query is dropped, except `reveal=true` on the keys. Secret keys are taken out of the keys' answer on the server: a body that is not the list we expect is a 502, never passed through. No cookie goes to the API and no header of its answer but the content type comes back. Bodies are bounded (64 KiB in, 4 MiB out). A 401 of the API ends the session.
   - Every request that is not `GET` or `HEAD` needs the forgery token in `X-Sibilla-CSRF` and an `Origin` that is the console's own. The sign-in has no session yet: `Origin` and a JSON content type, checked.
   - Headers on every answer: a Content-Security-Policy with `default-src 'self'`, no `unsafe-inline` and no `unsafe-eval`, `frame-src https://*.studio.<domain>` (with the port when the platform has one), `frame-ancestors 'none'`, `base-uri 'none'`, `form-action 'self'`, `object-src 'none'`; `X-Frame-Options: DENY`, `nosniff`, `Referrer-Policy: no-referrer`. The template pages keep working under it.
   - `GET /projects/{ref}/studio` stays and takes `?section=` with one of `database`, `sql`, `policies`, `users`, `storage`, `functions`, `realtime`, each a fixed path of task 040's ticket; any other value is 400.
4. **The pages**:
   - Sign in. A refusal is the API's message; the password field is emptied, the email kept. Signing in lands where the person was going, only to a path of the application.
   - Projects: one table per organization when there is more than one, name, ref, status, site address and last deploy (from the site route, only for healthy projects, a failure of one shows a dash and never hides the list). New project: a dialog with the name; it lands on the project's overview.
   - The project's shell: the menu of the mockups (App: Overview, Site; Backend: Database, Authentication, Storage, Functions, Realtime; Project: nothing until Settings exists), a project switcher that works with the keyboard. Site goes to today's page. The backend entries open Studio in a new tab, marked as such, until task 043 puts it in the page; while the project is not healthy they are disabled and say why.
   - Overview: name, status (polled every 3 s while it is not in a resting state, every 30 s otherwise, not while the tab is hidden), site (address, live deploy, who and when), "Connect your app" (project URL, publishable key, the three `sibilla` commands, each with a Copy that says it copied), delete at the bottom: a dialog where the name has to be typed.
   - A page that fails shows the API's message and a way to try again. A 401 anywhere lands on sign-in. An unknown ref and an unknown path have a page of their own.
   - Phone width (390 px): the menu collapses behind a button, no sideways scroll, targets of at least 44 px. Focus is visible, dialogs trap it and give it back, `Escape` closes them, each page has one `h1` and a title. Both color schemes.
5. **What goes away**: the templates and handlers of sign-in, organizations, projects, project and project delete. `/organizations` and `/organizations/{slug}/projects` redirect to `/projects`. The Site and access token pages keep their templates and get links back to the application.
6. **Tests**. Go: every rule of item 3, each refusal on its own, the cookies' flags, the headers on every kind of answer, that no log line holds a password, a token or a session id. `node --test`: the pure parts (status words, relative times, the polling interval, the landing path's check). e2e: the console tests drive the JSON routes instead of the forms, and a new `e2e/test/console-app.test.ts` drives the application in the Playwright browser of task 040, on both targets: sign in (wrong password first), create a project and watch it become healthy without a reload, copy the key, open Studio on the policies in a new tab, delete the project by typing its name, sign out and find the pages closed; at 390 px, no page is wider than the screen and the menu opens and closes. It records every request and fails on any host but the console's (and Studio's for the new tab), and on any `console.error`.
7. **Docs**: `docs/spec/console.md`, `docs/architecture/overview.md`, `docs/testing.md`, `docs/decisions/0014-console.md` only if something it says stops being true.

## Out of scope

- Site, access tokens, settings and Studio in the page (tasks 042 to 044).
- New routes of the platform API. If a page needs one, leave the piece out and say so.
- Per-service health and activity: no API behind them.
- `docs/status.md`, `docs/handoff.md`, `docs/backlog.md`, `docs/roadmap.md` (the planner's).

## Acceptance criteria

- [ ] Everything in Scope; `make check` and `make e2e` green from scratch, counts in the report.
- [ ] The first page weighs at most 150 kB compressed; the number is in the report.
- [ ] No answer the browser can read holds the access token or a secret key (checked in e2e against the real ones).
- [ ] Deliberate breaks, each caught by a named test: the forgery check off, the `Origin` check off, one more path in the allow list, the escaped path replaced with the decoded one, the secret keys kept, `unsafe-inline` added, the polling never stopping, a landing path on another host accepted, a sideways scroll at 390 px.
- [ ] Screenshots of every page at 1440 and 390 px, dark and light, in `.cache/console-app/`. Look at them next to the mockups and say in the report what differs and why.

## Verification

```sh
make check
go test -race ./cmd/sibilla-console
make e2e
make env-down
```

Other containers on this machine (`kind-control-plane`, `ctlptl-registry`) are not yours. `make env-up` takes about 10 minutes; run the final `make e2e` on an environment made from scratch, not on the one you explored by hand. Never use `pkill -f` with a word of your own command line. Commit on the current branch as soon as something works, short English subjects, no trailers, no push.

## Report

What was done and not, the breaks with the test that caught each, the numbers (tests, kB, packages, build time), what differs from the mockups, and what task 042 should know.

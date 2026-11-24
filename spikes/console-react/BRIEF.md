# Spike: a React console, with Platform Kit sections and Studio inside our shell

## Goal

Find out whether the console can become a React application that reuses Supabase's Platform Kit for some sections and shows the stock Studio for the others, inside one shell of ours. When this is done, `spikes/console-react/verify.sh` runs it against the local environment in a headless browser and prints one `PASS`, `FAIL` or `SKIP` line per criterion, and `FINDINGS.md` says what to do.

This is a spike: throwaway code, a trustworthy answer. A clear "it does not work, and here is exactly why" is a valid result.

## Context

Read first: `docs/decisions/0003-*.md`, `docs/decisions/0014-*.md`, `docs/spec/console.md` (sessions, the Studio hand-off, the headers), `docs/design/system.md` and `docs/design/tokens.css`, `spikes/studio/FINDINGS.md`, `docs/testing.md` (the local environment, HTTPS and its local CA).

The console today is `cmd/sibilla-console`: Go, `html/template`, no JavaScript. The user's access token stays on the server behind a random session id in a host-only, `HttpOnly` cookie, and every state-changing form carries a forgery token. That must still hold with React: the browser never sees the access token.

Platform Kit is React source that Supabase publishes for people who build platforms on top of it. It is copied into your project, not installed. Facts, read by the planner on 2026-11-24:

- The registry file is `https://supabase.com/library/r/platform-kit-nextjs.json`, SHA-256 `ea7182ec84e70dbb4c419bf4bd53eb4ad577d0303d71677c0a6156b0a7b072b1`: 32 files, under `files[].content`. The source in `supabase/supabase` is Apache-2.0, last commit on that folder 2026-07-20.
- It is written for Next.js, but depends on it little: `next/link` in one place and two server routes (`app/api/supabase-proxy/[...path]/route.ts` and `app/api/ai/sql/route.ts`). The browser side calls `/api/supabase-proxy/v1/...` and the proxy route adds the token and forwards to `https://api.supabase.com`, which is hard-coded in two files.
- It uses shadcn/ui components (`registryDependencies` in the file), Tailwind, `@tanstack/react-query`, `openapi-fetch`, `react-hook-form`, `zod`, `@monaco-editor/react` and `recharts`.
- Its sections are database, auth, users, storage, secrets, logs and suggestions. All of them sit in one dialog, `components/supabase-manager/index.tsx`. The database section lists the `public` tables and edits existing rows; the SQL editor is read-only; storage only lists buckets.
- Our API implements a part of the Management API: see the routes in `cmd/sibilla-api/server.go`. `config/auth` holds `site_url` and `uri_allow_list` only. There is no storage bucket listing, no log query and no advisor route.

The shell Marco approved (2026-11-24): a left menu with a project switcher and three groups, App (Overview, Site), Backend (Database, Authentication, Storage, Functions, Realtime) and Project (Settings). Dark by default, the blue as the main action, all from `docs/design/tokens.css`.

Studio answers on `https://<ref>.studio.sibilla.localhost:18443` and the console on `https://console.sibilla.localhost:18443`: different origins, same site. A path of the console host does not work for Studio (`spikes/studio/FINDINGS.md`).

Questions to answer:

1. Does the copied code build and run with Vite and plain React, no Next.js, against a Go proxy in front of our real Management API, with the token kept on the server?
2. Which sections work against our API as it is? For each one: what works, every API call it makes with the status we answered, and what is missing to make it work, in lines of ours or in routes.
3. Can the stock Studio be framed inside the shell after the normal hand-off? What does it look like (its own menu and header inside ours), can a menu entry open the right Studio page (`/project/default/editor`, `/sql/new`, `/auth/policies`, `/storage/buckets`, `/functions`), does its session work in the frame, and what must change in our headers so that only the console can frame it? Check with Chromium and Firefox.
4. How far can our tokens restyle the copied components, and what is left looking foreign?
5. What does the React build cost: direct and total npm packages, install and build time, the size of what the browser downloads on the first page (compressed), the change to the container image build, and what happens offline (Monaco loads from a CDN by default).

## Scope

Everything under `spikes/console-react/`:

1. `web/`: a Vite, React and TypeScript application, every dependency pinned to an exact version with a committed lockfile. The shell with client-side routes, and the pages: Projects (from `GET /v1/projects`), Overview (real status, URL and publishable key), Settings with secrets and sign-in addresses from Platform Kit, Authentication with the users section from Platform Kit, Database with two tabs: the Platform Kit tables section and Studio in a frame. The other menu entries open the matching Studio page in the frame. Copied files keep their names under `web/src/platform-kit/`, with a `README.md` listing the source, its licence, the SHA-256 and every file changed and why. Do not copy the Supabase logo or the AI route.
2. `server/`: a Go program, standard library only, standing in for the console. It embeds the built `web/dist` with `go:embed`, signs in through `POST /platform/sign-in`, keeps the token in memory behind a host-only, `HttpOnly`, `Secure`, `SameSite=Lax` cookie, forwards only the API paths the pages need (an allow list, not everything), requires a forgery token on every request that is not `GET` or `HEAD`, and does the Studio ticket hand-off. It must refuse `..` and encoded slashes in a forwarded path, must not forward cookies to the API or `Set-Cookie` from it, and must send a Content-Security-Policy that names the Studio hosts in `frame-src`.
3. `browser.mjs`: Playwright, pinned, its browsers in a gitignored cache. One check per line, every request recorded (host, path, status), and screenshots of each page at 1440 and 390 pixels wide into `.cache/console-react/screens/`.
4. `verify.sh`: builds `web/` and `server/`, uses the environment `make env-up` made (it fails with a clear message when there is none), creates one project and puts in it a table with three rows, two users, a bucket and a secret through the normal APIs, runs `browser.mjs`, prints the criteria, deletes the project and stops what it started, also on failure. How the browser reaches the stand-in console over HTTPS on a `sibilla.localhost` host is yours to choose; a certificate from the environment's local CA is one way.
5. `FINDINGS.md`: the criteria of the final run, the answers to the five questions, every fact above that was wrong, and a recommendation: go React or stay with templates, which sections to take from Platform Kit, which to leave to Studio, which to write, in what order, with a rough size for each.

## Out of scope

- Changing `cmd/`, `internal/`, `deploy/`, `docs/` or any image. If the Studio proxy needs another header for question 3, prove it in the stand-in or with a proxy in `spikes/`, and write the change in `FINDINGS.md`.
- The Site page and deploys, logs, suggestions, the AI helper.
- A finished design. Use the tokens and the approved structure, and do not polish.
- `docs/status.md` and `docs/handoff.md` (the planner's).

## Acceptance criteria

- [ ] A: `npm ci` and the production build succeed with no Next.js package in the lockfile; type checking passes.
- [ ] B: after sign-in, the real project list and the overview show the real project.
- [ ] C: a secret added on the Settings page is in `GET /v1/projects/{ref}/secrets`, and is gone after removing it there; the sign-in addresses saved there are what `GET .../config/auth` answers.
- [ ] D: the users section shows the two users, and the tables section the table with its three rows; an edited cell is in the database. If one cannot work without a change to our API, it is a `FAIL` with the exact call and answer.
- [ ] E: Studio in a frame, signed in through the hand-off, lists the table, in Chromium and Firefox, and each menu entry lands on its Studio page. If it cannot, a `FAIL` with the header or cookie that stops it.
- [ ] F: no response body, header, cookie or storage the browser can read holds the access token, the secret key or the Envoy credential; a write without the forgery token is refused; a path outside the allow list is refused; a page on another origin cannot frame the console.
- [ ] G: the browser contacted no host other than the stand-in console, the Studio host and the project host. List any other it tried.
- [ ] H: `FINDINGS.md` has the numbers of question 5, measured.
- [ ] Nothing is left behind after `verify.sh`, pass or fail, and no secret, certificate, browser binary, `node_modules` or build output is committed.
- [ ] `gofmt -l spikes/console-react` prints nothing, `go vet ./...` and `go test ./...` pass in `server/` (test the path rules, the forgery check and the cookie flags).

If a criterion cannot be met, do not weaken it. Leave it failing and explain it in `FINDINGS.md`.

## Verification

```sh
make env-up
make env-bootstrap EMAIL=admin@sibilla.localhost
gofmt -l spikes/console-react
(cd spikes/console-react/server && go vet ./... && go test ./...)
bash spikes/console-react/verify.sh
make env-down
docker ps -a --format '{{.Names}}' | grep sibilla-dev    # prints nothing
cat /proc/sys/fs/inotify/max_user_instances              # the value it had before, 128
```

Other containers run on this machine (`kind-control-plane`, `ctlptl-registry`): they are not yours, do not touch them. `make env-up` takes about 10 minutes. Commit as soon as `verify.sh` has run end to end once, even with a failing criterion, then improve it with further commits.

## Report

The line for each criterion, the five answers in a few lines each, every host the browser contacted, your recommendation, and where the screenshots are. Commit on the current branch with short English subjects and no trailers. Do not push.

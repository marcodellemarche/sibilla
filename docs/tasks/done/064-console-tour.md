# 064: A public tour of the console

## Goal

`make demo` builds the real console as a static site that runs entirely in the browser against a made-up platform: a stranger can open it from the README, click through every page with believable data, and nothing reaches a server. It is how people see Sibilla before installing it.

## Context

- The console is `cmd/sibilla-console/web` (React, Vite). In production it talks to the console server (`cmd/sibilla-console`): `/_console/*` routes (session, sign-in, sign-out, version, mail preview, secret key, Studio tickets) and `/api/*` forwarded to the platform API. Task 062's implementer drove it with a stub of those routes for screenshots; look for it in the git history and `docs/testing.md` before writing a new one.
- The tour must not need a backend: answer every route the pages use inside the browser (for example a fetch shim or a service worker, chosen by you; say why), with data that tells a story: an organization, three or four projects in different states (one healthy with a site and a custom domain, one coming up, one with backups and a key), access tokens, deploys with a rollback, functions, mail templates, settings.
- Writes work for the visitor's own visit: creating a project, deploying, revoking a token, saving settings change the made-up state in memory (or `sessionStorage`), and a reload starts over. Nothing is sent anywhere.
- Studio cannot run in the browser. The backend sections (Database, Authentication, Storage, Realtime) show a still image of Studio taken from a real run in the frame's place, with nothing else on the page. The Functions page (task 062) is our own and works with the made-up data.
- The sign-in page is the first page: any email and password are accepted. A thin bar on every page says it is a demo and links to the repository and to `docs/install.md`; that bar is the only text added.
- Hosting: the output is a folder of static files with relative paths (it must work under a sub-path like `/sibilla/` on GitHub Pages and at a domain root). The planner publishes it; do not set up any CI or Pages configuration.
- Rules for the interface: labels and data only; the console's own look; mobile first.

## Scope

1. `make demo` writes `dist/demo/`, built from the same source as the console, with the demo layer enabled by a build flag so the production console has none of it (check the production bundle does not contain the made-up data).
2. The made-up platform and its data, the in-memory writes, the Studio images.
3. A test that builds the demo, serves it with a plain static server, opens it in Chromium at 390 and 1440 px, walks sign-in, Projects, a project's every page, a deploy and a rollback, a new project, and checks no request leaves the page's origin.
4. The README gets a "See it" link (the planner fills the address), `docs/testing.md` a line on `make demo`.

## Out of scope

- Hosting, CI, a real demo server.
- The CLI.

## Acceptance criteria

- [ ] `make demo` builds; the production console's bundle has no demo code or data.
- [ ] The test passes: every page renders, writes work until a reload, no request leaves the origin.
- [ ] `make check` passes.

## Verification

```sh
make check
make demo
<the new test>
```

None of this needs the local environment or the box.

## Report

What was done, how routes are answered and why, the size of `dist/demo/`, screenshots' paths, anything surprising.

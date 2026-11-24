# The console

The console at `console.<domain>` is a server-rendered client of the platform API: Go, `html/template`, plain forms, no JavaScript framework. Decision 0014 has the design and why.

It holds no state of its own but the sessions and their notices, and never touches the platform database, the cluster or the engine. Every page is one or more calls to the platform API with the signed-in user's access token, so a console bug cannot reach a project that token could not.

## Sign-in and sessions

There is no sign-up: an administrator runs `sibilla-api admin bootstrap`, which sets the user's password (argon2id, `internal/password`) as well as creating the user and its organization. A user without a password cannot sign in and keeps using an access token.

`POST /sign-in` with an email and a password asks the API for a console token and keeps it in memory, behind a random session id in a host-only, `HttpOnly`, `SameSite=Lax` cookie, `Secure` when the console is served over HTTPS (`SIBILLA_CONSOLE_SECURE_COOKIES` forces it either way; the platform manifest sets it to `true`, since every host is HTTPS). A restart of the console signs everyone out, which decision 0014 accepts with one replica.

Every state-changing form carries a per-session token in a hidden `csrf` field. The sign-in form has no session yet, so it uses a double submit: the same token is in a cookie the form sets when it renders.

`SIBILLA_CONSOLE_URL` is the console's own public URL and is required: `https://console.<domain>[:port]`, the same shape on the local environment (`https://console.sibilla.localhost:18443`) and on a server (no port). Its host has to start with `console.`, and what is left is parsed as the platform address by the same code the CLI uses, so an underscore, a doubled dot, an IP address, a path, a query or a scheme other than https are refused. Anything else stops the console at startup with a message naming `SIBILLA_CONSOLE_URL` and that shape. `SIBILLA_API_URL` is required too: it is the API the cluster reaches, `http://sibilla-api.sibilla-system.svc`. The platform's address, and every project's URL, come from it: `<ref>.<domain>[:port]`. Nothing in the console names the local environment.

## Notices

A page that follows a redirect says what just happened with a notice in the session, taken and cleared when that session next renders a page: shown once, and only to its own session. The kinds are the design system's, `info`, `success`, `warning` and `danger`, each with its word in bold, so the color is never the only thing that says which kind it is. A page never shows text taken from its own query string, because anyone can write a link that makes the console say anything.

## Pages

| Page | Path | What it does |
|---|---|---|
| Sign-in | `GET`, `POST /sign-in` | Email and password; a refusal is the API's own message |
| Organizations | `GET /organizations` | The user's organizations, each linking to its projects |
| Projects | `GET /organizations/{slug}/projects` | Name, ref, status, URL, a create form (name only) and a delete link |
| Create a project | `POST /organizations/{slug}/projects` | `POST /v1/projects`, then the project page |
| Delete confirmation | `GET /organizations/{slug}/projects/{ref}/delete` | The warning and the button |
| Delete | `POST /organizations/{slug}/projects/{ref}/delete` | `DELETE /v1/projects/{ref}`, then the project list |
| Project | `GET /projects/{ref}` | The two-entry menu, status, URL, the publishable key, the Studio link, the CLI commands, a delete link |
| Site | `GET /projects/{ref}/site` | The menu, the site's address, which deploy is live, the list of deploys with a button on each, the commands to deploy from a machine |
| Roll back | `POST /projects/{ref}/site/rollback` | `POST /platform/projects/{ref}/site/rollback` with `number`; 303 back to the Site page, which says what happened |
| Open Studio | `GET /projects/{ref}/studio` | Asks the API for a one-time Studio ticket and redirects the browser to the project's Studio host |
| Access tokens | `GET /access-tokens` | The user's tokens, the newly created one once, a create form, a revoke button |
| Create a token | `POST /access-tokens` | `POST /platform/access-tokens`; the plaintext is shown on the next page load and then forgotten |
| Revoke a token | `POST /access-tokens/{id}/revoke` | `DELETE /platform/access-tokens/{id}` |
| Sign-out | `POST /sign-out` | Revokes the session's token, then forgets the session |

An API error is shown on the page with the API's own message, never swallowed. A token the API refuses (401) ends the session and lands on the sign-in page.

The project page is not live: the status updates on reload, as decision 0014 says. The publishable key is only there once the project is healthy, because the API answers 409 before that, so the page reads it only then.

A project's pages carry a two-entry menu, "Project" and "Site", the current one marked `aria-current="page"`. The Site page names the project in its `<h1>`, then the site's address (a link only when something is live), then which deploy is live with when, who, how many files and how big. "Deploys" lists the newest 100 the API answers: number, deployed at, by, files, size, and the status `live` on the one serving. Every other row has one button, "Roll back to deploy 3" below the live one and "Make deploy 5 live" above it or with nothing live. Times are in UTC and say so, sizes are B, KiB or MiB with one decimal at most, and a deploy with no creator reads `unknown`. A live deploy outside the listed 100 is still named by its number. A project with nothing deployed shows a sentence and the commands, and no table. A project that is not healthy answers 200 with its status component and one `info` notice saying the site shows up when it is healthy, and no command that would only fail.

The rollback asks no confirmation, because a rollback is undone by a rollback. A number that is not a whole number from 1 is refused before the API is called. A success, a refusal (400, 404, 409) and a 5xx all redirect to the Site page with one notice: `deploy 3 is live`, the API's own message, or, for a 5xx, no answer at all or a 2xx that does not name the deploy asked for, that the platform did not confirm the rollback, so it may have happened, and that the list says which deploy is live. The console's client follows no redirect and a 3xx is a failure like the others, so a rollback is never sent twice. A 401 ends the session like everywhere else.

## The static files

The console serves `/static/tokens.css`, `/static/mark.svg` and `/static/console.css` with no session, because a stylesheet is fetched before there is one. The first two are `docs/design`'s own files, embedded through the Go package `docs/design` (as `deploy/charts.go` embeds the charts), so there is no copy to drift; the third is the console's. Each is served with its `Content-Type`, `X-Content-Type-Options: nosniff`, `Cache-Control: public, max-age=0, must-revalidate` and an `ETag` that an `If-None-Match` answers with 304, so a new console is visible at once.

The stylesheet uses the tokens and nothing else, and the components of `docs/design/system.md` the pages already have: the site header with the mark, the page header, the button kinds, the input, the table in its own sideways scroll, the notice kinds, the status, the code block. No template carries a `<style>` block or a `style` attribute, and `docs/design/check.mjs` fails on one, or on a color written in the stylesheet or in a template, naming the file and the line.

## The `/platform/` routes on the API

These are for the console and live outside `/v1/`, so the Management API surface stays what the CLI expects. Every route but `sign-in` needs an access token like any `/v1/` route.

| Route | Answer |
|---|---|
| `POST /platform/sign-in` | 200 with `access_token` (a new token named `console`, valid 12 hours), `token_name`, `expires_at` and `user`; 401 with one message for an unknown email or a wrong password; 400 for a body that is not JSON or is missing a field |
| `POST /platform/sign-out` | 200, the calling token revoked |
| `GET /platform/access-tokens` | 200 with the caller's own tokens, newest first, revoked and expired ones included; never a plaintext |
| `POST /platform/access-tokens` | 201 with the token and its plaintext, the only time it exists; `name` is required, `expires_in_hours` is optional (0 means no expiry) |
| `DELETE /platform/access-tokens/{id}` | 200 when it is the caller's own token; 404 for another user's token, the same as one that does not exist |
| `POST /platform/projects/{ref}/studio-ticket` | 200 with `ticket` and the `url` the browser takes it to; 404 for a project the user cannot see; 409 while the project is not healthy; 400 for a `path` that is not a page of a project's Studio |

An unknown email and a wrong password cost the same time (a dummy argon2id verify runs for the unknown email) and answer the same body, so the route says nothing about which accounts exist.

Sign-ins, failed sign-ins (with the email and a reason, never the password) and token issues and revocations go in the audit log as `sign_in.succeeded`, `sign_in.failed`, `token.issued` and `token.revoked`. No password, token or session id reaches a log line of the API or the console: both log the method, the path, the status and the duration of a request and nothing else.

## Studio

Each project's stock Studio is served on a host of its own, `<ref>.studio.<domain>`, off the tenant hosts `<ref>.<domain>`, which run tenant code and must never be handed a platform cookie. The API is the proxy: it reads the `Host` header, so a wildcard Ingress for `*.studio.<domain>` sends those hosts to it, and everything else goes to the `/v1/` and `/platform/` routes as before.

The hand-off has three steps.

1. The project page's "Open Studio" link goes to `GET /projects/{ref}/studio` on the console, which calls `POST /platform/projects/{ref}/studio-ticket` with the user's token.
2. The API makes a one-time ticket (60 seconds, bound to the ref, to the console token that asked for it and to the page the browser lands on) and answers the address `https://<ref>.studio.<domain>/_sibilla/enter?ticket=...`; the console redirects the browser there.
3. The API spends the ticket, sets a random session id in a host-only, `HttpOnly`, `SameSite=Lax` cookie on the Studio host, and redirects to the ticket's page: `/` when it named none. From then on the API proxies every request on that host to the project's Envoy, adding the Envoy basic auth credential from `<fullname>-envoy-auth` and dropping any `WWW-Authenticate` from the answer, so the browser never sees the credential and never gets a basic auth prompt.

A Studio session lives in the API's memory, tied to the user, the project and the console token that asked for the ticket. It ends when its console token is revoked or expires, or when the user leaves the organization: the API checks on a request and caches the answer for at most 30 seconds, so signing out of the console closes Studio within that window. A request for a host, a project or a session that does not check out is `403`, never a redirect, so the answer says nothing about which projects exist. Studio's streaming answers and its WebSocket upgrades are passed through unchanged.

Tickets and Studio sign-ins go in the audit log as `studio.ticket_issued` and `studio.signed_in`, with no ticket, session id or credential in the details.

### The page a ticket asks for

The ticket route takes an optional JSON body, `{"path": "/project/default/editor"}`. The path is kept with the ticket on the server and `/_sibilla/enter` redirects to it, so nothing in the address the browser sees can choose where it goes: a `path` in the query of the ticket route or of the enter changes nothing.

A path is accepted only when it starts with `/project/default`, followed by nothing or by `/` and plain segments of letters, digits, `-` and `_`, at most 200 bytes, with no query, no fragment and no percent sign. Anything else is 400 with a message saying the shape. No body, `{}` or an empty path is `/`, as before.

### In a frame, and in a tab

Every answer of a Studio host, the API's own pages and refusals included, drops `X-Frame-Options` and has its `frame-ancestors` replaced with the console's origin, exactly, with the platform's public port when it has one. An answer with no policy gets one holding that directive alone, and the rest of an upstream policy is kept, several `Content-Security-Policy` headers included. It is replaced and not removed because the console and Studio are on the same site: the cookie is sent in a frame of any host of the domain, a project's own site included, and that site runs tenant code.

When the request carries `Sec-Fetch-Dest: iframe` and the answer is HTML with status 200, the proxy adds two files right after the opening `<head ...>` tag: a script that sets `localStorage.theme` to `dark` when it is not set, and a stylesheet. Both are embedded in the API and served on the Studio host under `/_sibilla/`, with a hash of their bytes in the name, `Cache-Control: public, max-age=31536000, immutable`, and their own `Content-Type`; neither needs a session. Upstream is asked for an uncompressed body for such a request (`Accept-Encoding: identity`) and no conditional header is sent, and `Content-Length`, `ETag` and `Content-Encoding` of the edited answer are dropped. At most the first 64 KiB are read, where the tag has to be: a page whose `<head>` is not there passes through unchanged and one line is logged. Every HTML answer carries `Vary: Sec-Fetch-Dest`. A WebSocket upgrade and a streaming answer are never a page and are passed through as they are.

The stylesheet hides Studio's own header (`header.h-11`), its icon rail (`div.group.peer:has(> div > [data-sidebar="sidebar"])`) and its promotion card (`div.fixed.bottom-4.right-4`); the menu inside a section stays, because it is where a section's pages are. It sets Studio's color variables to the dark values of `docs/design/tokens.css`: `--hue: 248`, `--chroma: .014` and `--surface: .2` give our backgrounds, and `--primary`, `--primary-solid` and its hover and foreground give our blue. A Go test fails when a value in the stylesheet and its token disagree.

The rules depend on Studio's markup, so they belong to the pinned version (`STUDIO` in `deploy/versions.env`): `e2e/test/studio-frame.test.ts` fails when an upgrade moves the header, the rail or the primary button, and an upgrade of the image has to pass it.

## Limits

- Sign-in has no rate limit and no lockout: a password can be guessed at the speed argon2id allows.
- Sessions live in the console's memory; an expired one is dropped when it is next used, not before.
- Every console page answers with `X-Frame-Options: DENY` and `frame-ancestors 'none'`, so no other site can frame it. A Studio host names the console instead, so the console may frame Studio and nothing else may.
- The frame's stylesheet reads Studio's markup, so it is tied to the pinned image and an upgrade has to pass the browser test.
- The notices live in the console's memory with the sessions: a restart forgets them with everything else.
- Studio sessions and tickets live in the API's memory: an API restart signs everyone out of Studio, like the console.
- Studio starts with its project and costs its memory whether or not anyone opens it. Starting it on demand is still an option (decision 0003).

## Deployment

`deploy/console/Dockerfile` builds `cmd/sibilla-console` on the same pinned images as the API, and `deploy/dev/platform.yaml` runs it as a Deployment with an Ingress for `console.sibilla.localhost`. `scripts/env.sh` builds, pushes and deploys it with the rest, `make env-console` rebuilds only it, and `make env-status` has a line for it.

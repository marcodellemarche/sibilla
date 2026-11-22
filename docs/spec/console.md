# The console

The console at `console.<domain>` is a server-rendered client of the platform API: Go, `html/template`, plain forms, no JavaScript framework. Decision 0014 has the design and why.

It holds no state of its own and never touches the platform database, the cluster or the engine. Every page is one or more calls to the platform API with the signed-in user's access token, so a console bug cannot reach a project that token could not.

## Sign-in and sessions

There is no sign-up: an administrator runs `sibilla-api admin bootstrap`, which sets the user's password (argon2id, `internal/password`) as well as creating the user and its organization. A user without a password cannot sign in and keeps using an access token.

`POST /sign-in` with an email and a password asks the API for a console token and keeps it in memory, behind a random session id in a host-only, `HttpOnly`, `SameSite=Lax` cookie, `Secure` when the console is served over HTTPS (`SIBILLA_CONSOLE_SECURE_COOKIES` forces it either way; the platform manifest sets it to `true`, since every host is HTTPS). A restart of the console signs everyone out, which decision 0014 accepts with one replica.

Every state-changing form carries a per-session token in a hidden `csrf` field. The sign-in form has no session yet, so it uses a double submit: the same token is in a cookie the form sets when it renders.

## Pages

| Page | Path | What it does |
|---|---|---|
| Sign-in | `GET`, `POST /sign-in` | Email and password; a refusal is the API's own message |
| Organizations | `GET /organizations` | The user's organizations, each linking to its projects |
| Projects | `GET /organizations/{slug}/projects` | Name, ref, status, URL, a create form (name only) and a delete link |
| Create a project | `POST /organizations/{slug}/projects` | `POST /v1/projects`, then the project page |
| Delete confirmation | `GET /organizations/{slug}/projects/{ref}/delete` | The warning and the button |
| Delete | `POST /organizations/{slug}/projects/{ref}/delete` | `DELETE /v1/projects/{ref}`, then the project list |
| Project | `GET /projects/{ref}` | Status, URL, the publishable key, the Studio link, the CLI commands, a delete link |
| Open Studio | `GET /projects/{ref}/studio` | Asks the API for a one-time Studio ticket and redirects the browser to the project's Studio host |
| Access tokens | `GET /access-tokens` | The user's tokens, the newly created one once, a create form, a revoke button |
| Create a token | `POST /access-tokens` | `POST /platform/access-tokens`; the plaintext is shown on the next page load and then forgotten |
| Revoke a token | `POST /access-tokens/{id}/revoke` | `DELETE /platform/access-tokens/{id}` |
| Sign-out | `POST /sign-out` | Revokes the session's token, then forgets the session |

An API error is shown on the page with the API's own message, never swallowed. A token the API refuses (401) ends the session and lands on the sign-in page.

The project page is not live: the status updates on reload, as decision 0014 says. The publishable key is only there once the project is healthy, because the API answers 409 before that; the page shows that message in the key's place.

## The `/platform/` routes on the API

These are for the console and live outside `/v1/`, so the Management API surface stays what the CLI expects. Every route but `sign-in` needs an access token like any `/v1/` route.

| Route | Answer |
|---|---|
| `POST /platform/sign-in` | 200 with `access_token` (a new token named `console`, valid 12 hours), `token_name`, `expires_at` and `user`; 401 with one message for an unknown email or a wrong password; 400 for a body that is not JSON or is missing a field |
| `POST /platform/sign-out` | 200, the calling token revoked |
| `GET /platform/access-tokens` | 200 with the caller's own tokens, newest first, revoked and expired ones included; never a plaintext |
| `POST /platform/access-tokens` | 201 with the token and its plaintext, the only time it exists; `name` is required, `expires_in_hours` is optional (0 means no expiry) |
| `DELETE /platform/access-tokens/{id}` | 200 when it is the caller's own token; 404 for another user's token, the same as one that does not exist |
| `POST /platform/projects/{ref}/studio-ticket` | 200 with `ticket` and the `url` the browser takes it to; 404 for a project the user cannot see; 409 while the project is not healthy |

An unknown email and a wrong password cost the same time (a dummy argon2id verify runs for the unknown email) and answer the same body, so the route says nothing about which accounts exist.

Sign-ins, failed sign-ins (with the email and a reason, never the password) and token issues and revocations go in the audit log as `sign_in.succeeded`, `sign_in.failed`, `token.issued` and `token.revoked`. No password, token or session id reaches a log line of the API or the console: both log the method, the path, the status and the duration of a request and nothing else.

## Studio

Each project's stock Studio is served on a host of its own, `<ref>.studio.<domain>`, off the tenant hosts `<ref>.<domain>`, which run tenant code and must never be handed a platform cookie. The API is the proxy: it reads the `Host` header, so a wildcard Ingress for `*.studio.<domain>` sends those hosts to it, and everything else goes to the `/v1/` and `/platform/` routes as before.

The hand-off has three steps.

1. The project page's "Open Studio" link goes to `GET /projects/{ref}/studio` on the console, which calls `POST /platform/projects/{ref}/studio-ticket` with the user's token.
2. The API makes a one-time ticket (60 seconds, bound to the ref and to the console token that asked for it) and answers the address `https://<ref>.studio.<domain>/_sibilla/enter?ticket=...`; the console redirects the browser there.
3. The API spends the ticket, sets a random session id in a host-only, `HttpOnly`, `SameSite=Lax` cookie on the Studio host, and redirects to `/`. From then on the API proxies every request on that host to the project's Envoy, adding the Envoy basic auth credential from `<fullname>-envoy-auth` and dropping any `WWW-Authenticate` from the answer, so the browser never sees the credential and never gets a basic auth prompt.

A Studio session lives in the API's memory, tied to the user, the project and the console token that asked for the ticket. It ends when its console token is revoked or expires, or when the user leaves the organization: the API checks on a request and caches the answer for at most 30 seconds, so signing out of the console closes Studio within that window. A request for a host, a project or a session that does not check out is `403`, never a redirect, so the answer says nothing about which projects exist. Studio's streaming answers and its WebSocket upgrades are passed through unchanged.

Tickets and Studio sign-ins go in the audit log as `studio.ticket_issued` and `studio.signed_in`, with no ticket, session id or credential in the details.

## Limits

- Sign-in has no rate limit and no lockout: a password can be guessed at the speed argon2id allows.
- Sessions live in the console's memory; an expired one is dropped when it is next used, not before.
- Every page answers with `X-Frame-Options: DENY` and `frame-ancestors 'none'`, so no other site can frame it.
- Studio sessions and tickets live in the API's memory: an API restart signs everyone out of Studio, like the console.
- Studio starts with its project and costs its memory whether or not anyone opens it. Starting it on demand is still an option (decision 0003).

## Deployment

`deploy/console/Dockerfile` builds `cmd/sibilla-console` on the same pinned images as the API, and `deploy/dev/platform.yaml` runs it as a Deployment with an Ingress for `console.sibilla.localhost`. `scripts/env.sh` builds, pushes and deploys it with the rest, `make env-console` rebuilds only it, and `make env-status` has a line for it.

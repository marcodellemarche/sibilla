# 0014: The console is a server-rendered client of the platform API

Date: 2026-11-19. Status: accepted by the planner.

## Decision

The console is a Go binary, `cmd/sibilla-console`, that renders HTML on the server with `html/template` and plain forms, served at `console.<domain>`. It holds no state of its own and never touches the platform database, the cluster or the engine: everything goes through the platform API with the signed-in user's access token, the same routes and checks the CLI goes through.

- Sign-in is email and password. The API stores a slow hash of the password (argon2id), sets it in `admin bootstrap`, and answers a sign-in with a new access token named for the console, with an expiry. Sign-up is closed; new users come from the admin command for now.
- The console keeps that token server side, in memory, behind a random session id in a host-only, `HttpOnly`, `Secure`, `SameSite=Lax` cookie. Sign-out revokes the token. A console restart signs everyone out, which is acceptable with one replica.
- Every state-changing form carries a per-session token against cross-site request forgery.
- Routes the console needs and the CLI does not (sign-in, sign-out, the user's own access tokens) live on the API under `/platform/`, outside `/v1/`, so the Management API surface stays what the CLI expects.

## Why

- Going through the API keeps one place for authorization and audit: a console bug cannot reach a project the user's token could not.
- Server-rendered HTML needs no JavaScript build, no Node at runtime and no extra pins; the pages are a list, a form and a status.
- A password works on a fresh server with no mail set up, which the milestone 1 exit criterion (one install command on a fresh server) needs. Magic links can come when an install configures mail.

## Consequences

- The console is as fast as the API; a project's status updates on page reload, not live.
- Studio (decision 0003, spike 3) sits on its own host per project with its own host-only cookie, handed over from the console with a one-time token. Task 025 put the proxy in the API process rather than in the console: the API already reads project secrets and calls project Services (decision 0012), so it can add the Envoy basic auth credential without a new permission, and the console keeps its rule of holding no state and touching nothing but the API.
- One console replica, like the API, until sessions move out of memory.

## Update, 2026-11-23

Every host is HTTPS since decision 0018, so the console cookie is always `Secure`. Milestone 3 adds live deploy status to the console; if plain page reloads are not enough, a small amount of JavaScript (server-sent events) is allowed, still with no build step.

## Update, 2026-11-24

After milestone 3 the pages become a React application built to static files (decision 0021). What this decision says about the session, the token, the forgery check and going through the API still holds.

Three things it says stop being true, and this is where they stand:

- "No JavaScript build, no Node at runtime and no extra pins": Node is needed to build the application, in a pinned stage of the console image (`SIBILLA_CONSOLE_NODE_IMAGE`), and never at runtime. The pins are one more line in `deploy/versions.env`, and `make check` builds and tests the application.
- "A project's status updates on page reload, not live": the overview polls, every 3 seconds while the project is not in a resting state and every 30 once it is, and not at all while the tab is hidden.
- The forgery token of a state-changing form is still there for the pages that keep their templates; the application's writes carry it in `X-Sibilla-CSRF` and are checked against the `Origin` header as well.

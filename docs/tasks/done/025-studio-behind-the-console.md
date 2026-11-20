# 025: Each project's Studio behind the console session

## Goal

From a project page in the console, "Open Studio" opens that project's stock Studio on its own host, with no second login and no basic auth prompt. Only members of the project's organization get in, and signing out of the console ends it.

## Context

- Read `AGENTS.md`, `docs/decisions/0003-own-console-and-stock-studio-per-project.md`, `docs/decisions/0012-api-cluster-permissions.md`, `docs/decisions/0014-console.md`, `docs/research/spike-3-studio.md` and `spikes/studio/FINDINGS.md` (all of it: "What the console must do" is the checklist), `docs/spec/console.md`, `cmd/sibilla-api`, `cmd/sibilla-console`, `deploy/dev/platform.yaml`.
- Facts from the spike: each project's Envoy serves Studio at `/` behind basic auth, credentials in `<fullname>-envoy-auth` (`username`, `password`); Envoy strips `Authorization` before Studio. Studio calls only its own host, with root-relative paths, so it needs a host per project; `/` answers `307` to `/project/default`. A proxy that checks a session, adds the basic auth header server side and forwards to the project's Envoy is enough. The browser must never receive the credentials or a `WWW-Authenticate` header. A request for a project the user may not see gets `403`, never a redirect. `*.localhost` resolves to both `127.0.0.1` and `::1`.
- The design, decided here:

| Piece | Where |
|---|---|
| Studio host | `<ref>.studio.<domain>` (locally `<ref>.studio.sibilla.localhost:18000`), off the tenant hosts `<ref>.<domain>`, which run tenant code and must never get a platform cookie |
| The proxy | in the API process (it already reads project secrets, decision 0012), chosen by the `Host` header; a wildcard Ingress for `*.studio.<domain>` sends those hosts to the API |
| Hand-off | the console's project page links to a console route that asks the API for a one-time ticket (`POST /platform/projects/{ref}/studio-ticket` with the user's token: 404 for a project the user cannot see), then redirects the browser to `http://<ref>.studio.<domain>/_sibilla/enter?ticket=...` |
| Studio session | the API exchanges the ticket (single use, 60 seconds, bound to the ref) for a random session id in a host-only, `HttpOnly`, `SameSite=Lax` cookie on that Studio host, kept in the API's memory, tied to the user, the ref and the console token that asked for it |
| Ending it | a Studio session stops working when its console token is revoked or expired, or the user leaves the organization: check on every request, or cache the answer for at most 30 seconds |

## Scope

1. The API: the ticket route, the Studio host handler (enter, session check, `403` otherwise, reverse proxy to `<fullname>-envoy.<ref>.svc.cluster.local` with the basic auth header added and any `WWW-Authenticate` dropped from answers, streaming and WebSocket upgrades passed through), audit entries for tickets and Studio sign-ins. Unit tests with a fake upstream: wrong ref, reused ticket, expired ticket, revoked token, missing cookie, the header never reaching the browser.
2. The console: an "Open Studio" link on the project page and the route that fetches the ticket and redirects.
3. Deployment: the wildcard Ingress in `deploy/dev/platform.yaml`; anything the chart values need so Studio is on (check it is today).
4. The e2e suite, over HTTP with one cookie jar per host (no browser): from the console, follow "Open Studio", land on `/project/default` with a 200 Studio page; run `select 6 * 7 as answer` through Studio's own API (`/api/platform/pg-meta/default/query`, read what the spike's browser sent) and get 42; no answer carries `WWW-Authenticate` or the basic auth password; the same ticket a second time is refused; a user of another organization cannot get a ticket (404) and a forged cookie gets 403; after signing out of the console, the Studio host answers 403 within 30 seconds.
5. Docs: `docs/spec/console.md` (the Studio part), decision 0014 (a short update: the proxy lives in the API, why), `docs/testing.md`.

## Out of scope

- A browser-driven test, Studio's MCP routes, starting Studio on demand, TLS on 443.

## Acceptance criteria

- [ ] `make e2e` passes from no environment and on a running one with the Studio tests.
- [ ] Prove two checks can fail: remove the session check (a forged cookie gets in, the test fails) and stop dropping `WWW-Authenticate` or add the header to answers (the leak check fails); report the output.
- [ ] No ticket, session id, token or basic auth password in any log or in the audit log (show the check).
- [ ] `make check`, `make check-selftest`, `make platform-smoke`, `make engine-test`, `make env-smoke` pass; `git status --porcelain` is empty; `make env-down` leaves nothing behind.

## Verification

```sh
make check
make env-down; make env-up
make env-smoke
make e2e
make e2e
make env-status
make platform-smoke
make engine-test
make check-selftest
make env-down
git status --porcelain
```

Commit as soon as `make e2e` passes once with the Studio test, and again at each working step after that. Before you stop, run `make env-down`. Never prune Docker globally. If e2e fails at random with 504s or timeouts, time a DNS lookup from a pod before anything else (`docs/handoff.md`, Things to know). If the brief is wrong, stop and say so in the report.

## Report

In your final message: the output of both `make e2e` runs, the request Studio's SQL editor sends, the two failing-check proofs, the log check, anything in this brief that was wrong, and anything surprising. Commit your work on the current branch with a short English subject. Do not push.

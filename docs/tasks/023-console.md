# 023: The console: sign-in, organizations, projects and access tokens

## Goal

A user opens `http://console.sibilla.localhost:18000`, signs in with email and password, sees their organizations and projects, creates a project and watches it become healthy, deletes it, and creates an access token they can use with the CLI. Decision 0014 says how the console is built.

## Context

- Read `AGENTS.md`, `docs/decisions/0014-console.md` (the design, follow it), `docs/decisions/0009-platform-api-in-go.md`, `docs/decisions/0012-api-cluster-permissions.md`, `docs/spec/projects.md`, `docs/testing.md`, `cmd/sibilla-api` (routes in `server.go`, `withToken`, `admin bootstrap` in `main.go`), `internal/store` (users, tokens with `expires_at` and `revoked_at`, audit), `deploy/dev/platform.yaml`, `deploy/api/Dockerfile`, `scripts/env.sh` (how the API image is built, pushed and deployed, `env-bootstrap`).
- The profile `deploy/dev/cli-profile.yaml` already names `dashboard_url: http://console.sibilla.localhost:18000`.
- Users have no password today. `make env-bootstrap EMAIL=<e>` writes a token to `.cache/local-env/platform-token`.
- Check that `withToken` refuses an expired or revoked token; if it does not, fix it and add a test.

## Scope

1. The API, under `/platform/`: `POST /platform/sign-in` (email and password, answers a new access token named `console` that expires after 12 hours, 401 with one generic message for an unknown email or a wrong password), `POST /platform/sign-out` (revokes the calling token), `GET`, `POST` and `DELETE /platform/access-tokens` for the caller's own tokens (the plaintext only in the create answer). Passwords as argon2id hashes in a new migration; `admin bootstrap` takes a password (from a flag or stdin, never logged) and sets it. Sign-ins, failed sign-ins and token changes go in the audit log without secrets. Unit tests for each route, including the 401 and another user's token.
2. `cmd/sibilla-console`: server-rendered pages with `html/template` and forms, no JavaScript framework. Pages: sign-in; the organization list; an organization's projects (name, ref, status, URL) with a create form (name only) and a delete button with a confirmation step; a project page (status, URL, the publishable key, how to link it with the CLI); access tokens (list, create showing the token once, revoke); sign-out. Sessions and cross-site request forgery protection as decision 0014 says. Errors from the API are shown, not swallowed. Unit tests with a fake API for sessions, the forgery check and each page's happy path.
3. Deployment: an image like the API's (same pinned build and runtime images), a Deployment and an Ingress for `console.sibilla.localhost` in `deploy/dev/platform.yaml`, built and deployed by `scripts/env.sh`, a line in `make env-status`. `make env-bootstrap` also sets a password and writes it to `.cache/local-env/platform-password` (mode 600).
4. The e2e suite: a new `test/console.test.ts` that drives the console over HTTP with a cookie jar (no browser): signs in, sees the organization, creates a project through the form and polls the project page until it shows `ACTIVE_HEALTHY`, finds the publishable key there and checks it answers `/auth/v1/health`, creates an access token through the form and runs `supabase projects list` with it, revokes it and sees the CLI refused, deletes the project and sees it gone, signs out and gets the sign-in page back. Also: a wrong password is refused, a form posted without the forgery token is refused.
5. `docs/testing.md`, `docs/spec/` (a `console.md` with the pages and the `/platform/` routes), `docs/architecture/overview.md` if it disagrees.

## Out of scope

- Studio and its proxy (next task), sign-up, password reset, inviting members, creating organizations, styling beyond a plain readable page.

## Acceptance criteria

- [ ] `make e2e` passes from no environment and on a running one with the console test.
- [ ] Prove two checks can fail: the forgery check (remove it, the test fails) and the sign-out (skip the revoke, the test fails); report the output.
- [ ] No password, token or session id in the API's or the console's logs, or in the audit log (show the check).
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

Commit as soon as `make e2e` passes once with the console test, and again at each working step after that. Before you stop, run `make env-down`. Never prune Docker globally. If the environment misbehaves (images not pulling, 504s, pods stuck), the usual cause is a k3d network with a stale DNS server after the host changed network: run `make env-down; make env-up` before debugging anything else. If the brief is wrong, stop and say so in the report.

## Report

In your final message: the output of both `make e2e` runs, the `/platform/` routes with their answers, the two failing-check proofs, the log check, anything in this brief that was wrong, and anything surprising. Commit your work on the current branch with a short English subject. Do not push.

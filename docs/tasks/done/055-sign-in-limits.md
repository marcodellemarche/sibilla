# 055: Sign-in rate limit and lockout

## Goal

Guessing a console password is slow and loud: too many failed sign-ins for one email lock that email for a while, too many from one client address slow that address down, and both are visible in the logs. A person who types the right password after a lockout ends is let in.

## Context

- The password check is `POST /platform/sign-in` in the platform API (`cmd/sibilla-api/platform.go`, `handleSignIn`, `refuseSignIn`). It is public: the Ingress `sibilla-api` in `deploy/platform.yaml` serves every path of `api.<domain>`. The console's own `POST /_console/sign-in` (`cmd/sibilla-console/session_routes.go`) calls it from inside the cluster, so every sign-in from the console reaches the API from the console pod's address.
- Traefik (k3s's bundled ingress) sets `X-Forwarded-For` with the client's address. The console is behind the same Traefik. The API must not trust an `X-Forwarded-For` it gets from anyone but Traefik or the console: read how the API learns the client address today (`git grep -n 'X-Forwarded-For\|RemoteAddr\|X-Real-Ip' cmd/`), and decide which hops are trusted from what the cluster actually has (Traefik's pod network, the console's Service). Say what you chose and why in `docs/spec/console.md`.
- `docs/spec/console.md`, "Limits", says today: "Sign-in has no rate limit and no lockout". The backlog row is in `docs/backlog.md` ("No rate limit or lockout on sign-in").
- There is one API replica today (`deploy/platform.yaml`), and the platform has its own Postgres (decision 0010). Sessions already live in memory and are lost on a restart (spec, Limits). Choose in-memory or the database for the counters, and write the trade-off in the spec in one or two lines. Lean: in memory is fine for one replica, provided a restart cannot be used to reset a lockout faster than the lockout itself would end (it cannot be triggered by a client).
- The e2e suite signs in to the console many times from one address, and runs files in parallel. If 20 per minute breaks it, do not raise the limit for everyone: make the limits settings of the API (environment variables with these defaults) and loosen them only in the local environment's manifest (`scripts/env.sh`), never in the bundle's.
- Upstream GoTrue is not involved: this is the platform's own sign-in, not a project's.

## Scope

1. Per email: after 5 failed sign-ins within 15 minutes, the email is locked for 15 minutes; every further attempt in that window is answered `429` with a `Retry-After` header and the same message whether the email exists or not (no user enumeration: an unknown email locks the same way). A success resets the count.
2. Per client address: at most 20 sign-in attempts per minute, then `429` with `Retry-After`. Counted before the password is hashed, so a flood does not burn CPU on argon2id.
3. The console passes the client address to the API in a way the API trusts only from the console, and shows the `429` as a refusal on the sign-in form with the minutes left (no new copy beyond a short refusal line: the sign-in page is redone in another task).
4. A log line for each lockout and each throttled address, with the email (as today's `refuseSignIn` logs it) and the address. Never the password.
5. The CLI's `sibilla login` uses access tokens, not passwords: check that nothing else signs in with a password, and say so in the report.
6. Unit tests for the limiter (counts, window, reset on success, unknown email locked the same way, Retry-After value) and for the trusted-address logic (a forged `X-Forwarded-For` from an untrusted peer is ignored). An e2e test in `e2e/` that fails six times on one email, gets `429` with `Retry-After`, and checks another email still signs in; keep it fast and make sure it cannot lock the admin email other tests use.
7. `docs/spec/console.md` (Limits and the sign-in section) and `docs/backlog.md` (remove the row).

## Out of scope

- The look of the sign-in page.
- Captchas, two-factor sign-in, email alerts on lockout.
- Limits on other endpoints.

## Acceptance criteria

- [ ] Six wrong passwords for one email: the sixth answers `429` with `Retry-After`; a seventh with the right password also answers `429` until the window ends.
- [ ] An unknown email behaves the same as a known one.
- [ ] 21 attempts in a minute from one client address: the 21st answers `429` before any password is verified.
- [ ] A forged `X-Forwarded-For` from a peer that is not trusted does not change the address counted.
- [ ] The console shows the refusal on the form.
- [ ] `make check` passes; the new e2e test and the console tests pass in `make e2e`.

## Verification

From scratch (`make env-down` first). The local environment is one on this machine and other agents use it: run every command that starts it inside `flock /path/to/repo/.cache/env.lock <command>` (the lock file is in the main checkout's `.cache/`, not the worktree's), and never write a wait loop on `pgrep` inside the lock.

```sh
make check
flock <main checkout>/.cache/env.lock make e2e
```

## Report

What was done; the trust choice for the client address and why; in memory or database and why; the e2e result (counts); anything surprising.

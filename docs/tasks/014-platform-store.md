# 014: The platform store

## Goal

A Go package `internal/store` holds the platform's state in Postgres: users, organizations and their members, projects, access tokens, quotas and the audit log. It has embedded migrations, a small migrator, and operations that keep each change and its audit event in one transaction. Tests run against a real Postgres in a throwaway container and are part of `make check`.

## Context

- Read `AGENTS.md`, `docs/testing.md`, `docs/architecture/overview.md`, and decisions `0009-platform-api-in-go.md` and `0010-platform-state-in-postgres.md`.
- The root Go module is `sibilla` (`go 1.27`). `make check` runs gofmt, go vet, staticcheck, shellcheck, go test and the e2e typecheck. Today `cmd/sibilla-api` only answers `/healthz`. Do not change it in this task: the HTTP layer is the next brief.
- What the official CLI expects, verified in `docs/research/spike-1-cli.md`: a project ref is exactly 20 lowercase letters (`^[a-z]{20}$`), checked by the CLI before any request; an access token matches `^sbp_[a-f0-9]{40}$` (the CLI also accepts `sbp_oauth_` and `sbp_v0_` prefixes; we only issue `sbp_`) and other shapes are rejected locally; a project in the Management API has `id` (the ref), `name`, `organization_id`, `organization_slug`, `region`, `status`, `created_at`, and an organization has `id` (a slug) and `name`.
- Project lifecycle, from `docs/architecture/overview.md`: creating, healthy, failed, upgrading, deleting, then gone. The API layer will map these to the Management API status values later; the store keeps our own names.
- Every version is pinned (`AGENTS.md`). The local environment's pins live in `deploy/versions.env`; add the platform Postgres image there as `PLATFORM_POSTGRES_IMAGE` (the official `postgres` image, the newest 17.x tag that is at least two weeks old), and have the test helper read it from that file. Write no version anywhere else.
- Another task (013, CI) is changing `.github/` and `docs/testing.md` at the same time. Keep your `docs/testing.md` change to one short added section so the merge is easy.

## Scope

1. `internal/store/migrations/NNNN_name.sql` and a migrator: a `schema_migrations` table, files applied in order each in its own transaction, already applied files skipped, a changed applied file is an error that names it, and two processes migrating at once do not both apply a file.
2. The schema below. Use constraints for what the database can enforce (formats, statuses, foreign keys). A deleted project keeps its row with `deleted_at` set and status `deleted`; its ref is never reused.

| Table | Holds |
|---|---|
| `users` | id (uuid), email (unique, case-insensitive), created_at |
| `organizations` | id (uuid), slug (unique, `^[a-z0-9][a-z0-9-]{1,38}[a-z0-9]$`), name, created_at |
| `organization_members` | organization, user, role (`owner`, `member`), unique per pair |
| `organization_quotas` | organization, max_projects |
| `projects` | ref (20 lowercase letters, primary key), organization, name, region, status, created_at, updated_at, deleted_at |
| `access_tokens` | id, user, name, SHA-256 of the token (unique), created_at, last_used_at, expires_at (nullable), revoked_at (nullable) |
| `audit_events` | id, at, actor user (nullable), actor token (nullable), organization (nullable), project ref (nullable), action, details (jsonb) |

3. `store.Open(ctx, url)` returning a `*Store` that applies the migrations, and the operations in the table below. Each is one transaction, including its audit event when it changes state. Errors a caller must tell apart (not found, quota exceeded, not a member, invalid transition, invalid input) are exported sentinel errors usable with `errors.Is`.

| Area | Operations |
|---|---|
| users | create, get by email |
| organizations | create with an owner and a quota, list for a user, get by slug, add a member |
| access tokens | issue (returns the plaintext once, stores only the hash), authenticate (returns the user and token, updates `last_used_at`, refuses revoked or expired), revoke |
| projects | create (generates a unique ref with `crypto/rand`, refuses when the organization is at its `max_projects` counting projects not deleted, refuses a user who is not a member), get by ref, list for a user, set status with the allowed lifecycle transitions only, mark deleted |
| audit | list for an organization, newest first |

4. `internal/pgtest`: a test helper that starts one Postgres container per test binary from `PLATFORM_POSTGRES_IMAGE`, on a random local port, waits until it accepts connections, gives each test its own fresh database, and removes the container when the tests end. When Docker is not reachable it fails the test with a message that says so. Container names start with `sibilla-pgtest-`.
5. Tests for every operation above, including these: with `max_projects = 3`, ten concurrent creates in the same organization produce exactly three projects; a token is stored only as a hash (the plaintext appears in no column); each state change writes exactly one audit event with the right action and actor, and a failed change writes none; the migrator applies twice without changes and refuses a modified applied file; status transitions outside the lifecycle are refused.
6. Add a short section to `docs/testing.md` on store tests needing Docker and on `pgtest`.

## Out of scope

- HTTP routes, the Management API, the console, the engine, Helm, the CLI.
- Passwords, sessions, OAuth or any way for a user to log in. Tokens are issued by code for now.
- Running the platform Postgres inside the cluster; that comes with the API's deployment.
- Changes under `spikes/`, `.github/`, `scripts/env.sh` or `e2e/`.

## Acceptance criteria

- [ ] `make check` passes, and `go test ./internal/...` runs the store tests against a real Postgres.
- [ ] Each test named in scope item 5 exists and passes; `go test -race ./internal/...` passes.
- [ ] Stopping Docker (or pointing `DOCKER_HOST` at nothing) makes the store tests fail with a message that names Docker, not a timeout.
- [ ] No container named `sibilla-pgtest-*` is left after the tests, also when a test fails.
- [ ] The Postgres image is pinned only in `deploy/versions.env`; `pgx` is pinned in `go.mod`.
- [ ] `make check-selftest` still passes.
- [ ] `git status --porcelain` is empty.

## Verification

```sh
make check
go test -race -count=1 ./internal/...
DOCKER_HOST=unix:///nonexistent go test -count=1 ./internal/store/ 2>&1 | tail -5
docker ps -a --format '{{.Names}}' | grep sibilla-pgtest    # prints nothing
make check-selftest
git status --porcelain
```

## Report

In your final message: the test list with results, the Postgres tag you pinned and why, how the quota is enforced under concurrency, anything in this brief that was wrong, and anything surprising. Commit your work on the current branch with a short English subject. Do not push.

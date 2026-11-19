# 0010: Platform state lives in a stock Postgres

Date: 2026-11-19. Status: accepted by the planner.

## Decision

Organizations, users, members, projects, access tokens, quotas and the audit log live in one Postgres database of the platform, separate from every project's database. It runs the official `postgres` image at an exact pinned tag. The schema is plain SQL migration files embedded in the Go binary and applied at start by a small migrator of our own; the driver is `pgx`.

## Why

- Every write that matters (create a project, check the quota, record the audit event) must happen in one transaction, and two API replicas must not both pass a quota check. Postgres gives transactions and row locks; a file database would tie us to one process.
- The high-availability cluster in `roadmap.md` needs a shared state store anyway. Starting with Postgres avoids a migration later.
- We already run and pin Postgres images; this is not a new kind of dependency.

## Consequences

- Tests of the store run against a real Postgres in a throwaway container, so `make check` needs Docker. A test that cannot reach Docker says so.
- The platform database needs backups like a project database. That arrives with backups in `roadmap.md` (Later).

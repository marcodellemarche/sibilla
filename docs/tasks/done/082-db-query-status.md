# 082: `db query` answered with the status the official CLI expects

## Goal

`sibilla db query --remote` prints the rows (or nothing) instead of `DbQueryUnexpectedStatusError: unexpected status 200`, for a statement that ran.

## Context

- `POST /v1/projects/{ref}/database/query` (`cmd/sibilla-api/mcp.go`, `handleQuery`) answers `200` with the rows.
- The pinned official CLI (3.2.0) runs `db query` against that route and fails on any status but `201`: in its bundle, `if(k.status!==201)return yield*new jlt({status:k.status,...})`, where `jlt` is `DbQueryUnexpectedStatusError`. The hosted route answers `201`.
- The official MCP server (`e2e/node_modules/@supabase/mcp-server-supabase`) calls the same route through `openapi-fetch`, which fills `data` for any 2xx, so `201` keeps `execute_sql`, `list_tables` and `list_extensions` working.
- The backlog row "The official CLI's `db query` reports every answer of `database/query` as ..." is this task.

## Scope

Answer `201` with the same body; update the route's tests, `docs/spec/database.md` and the backlog.

## Out of scope

The other routes' statuses, `orgs list`, `config push`.

## Acceptance criteria

- [ ] `TestDatabaseQuery` expects `201`.
- [ ] `docs/spec/database.md` names the status.
- [ ] The backlog row is gone.

## Verification

```sh
go test ./cmd/sibilla-api/ -run 'TestDatabaseQuery|TestNoBackend'
make check
```

## Report

What changed and the result of the commands.

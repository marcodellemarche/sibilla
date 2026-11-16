# Roadmap

A phase starts only when the one before it met its exit criteria.

```mermaid
flowchart LR
  s1[Spike 1<br/>CLI] --> s2[Spike 2<br/>engine] --> s3[Spike 3<br/>Studio] --> h[Harness] --> m1[Milestone 1] --> m2[Milestone 2] --> later[Later]
  s1 -. fails .-> stop[Stop]
```

## Spikes

Spike code lives in `spikes/` and is thrown away.

| Spike | Question | Pass | Fail |
|---|---|---|---|
| 1. CLI against our API | Does the unmodified `supabase` CLI work against a non-supabase.com API through a profile file? | With only `--profile` and a token we minted, these exit 0 with no essential traffic to supabase.com: `projects list`, `link`, `db push`, `secrets set`, `gen types`, `functions deploy` in both modes. Per-project routing of `db.<ref>.<host>:5432` works on one IP address. | Needs a patched CLI, a hosts-file edit, or hits a schema decode error we cannot satisfy. Then we stop the project. |
| 2. Engine | Can the supabase-community operator be our engine on k3s? | Two `Project` resources on k3d, isolated, exercised with supabase-js (sign-up, REST, storage, realtime). No operator changes. An image version bump succeeds. Idle memory per project measured. | We need to fork it for basics. Then choose between a minimal operator of our own and Docker Compose plus a daemon. |
| 3. Studio per project | Can the stock Studio image sit behind the console? | Unmodified image opens from the console, already authenticated, on the right project. | Needs a patched image. |

Spike 2 also settles the open engine decision (k3s or Docker Compose).

## Harness

Before any feature: `make check` (format, lint, typecheck, unit and fast integration tests), a reproducible local environment, an end-to-end suite driving real clients, and CI running the same commands.

Exit: a deliberately broken change fails `make check` with output that names the cause.

## Milestone 1: projects and the database workflow

- Create, list and delete projects from the console and the API.
- `supabase link`, `db push`, `db pull`, `gen types`, `secrets set`.
- supabase-js against each project: sign-up with magic link, REST with row-level security, storage upload, realtime subscription.
- Organizations, quotas and audit present in the data model.

Exit: the end-to-end suite passes on a fresh server from one install command.

## Milestone 2: functions and keys

- Functions deploy service; `functions deploy` in both modes.
- The official Model Context Protocol (MCP) server against our API.
- `sb_publishable_` and `sb_secret_` keys with asymmetric signing.

## Later

- Backups and restore, tested.
- Tested upgrades between upstream self-hosted releases.
- Sharing services between projects, when memory asks for it.
- A high-availability cluster of 3 to 10 servers.

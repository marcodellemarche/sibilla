# Roadmap

A phase starts only when the one before it met its exit criteria.

```mermaid
flowchart LR
  s1[Spike 1<br/>CLI] --> s2[Spike 2<br/>engine] --> s3[Spike 3<br/>Studio] --> h[Harness] --> m1[Milestone 1] --> m2[Milestone 2] --> m3[Milestone 3<br/>apps] --> later[Later]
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

Done: the spikes, the harness, milestones 1 to 3, and HTTPS on every public host (task 033, decision 0018). The hosting experiments of November 2026 (`../spikes/product-experiments/`) set the direction of milestone 3.

## Milestone 1: projects and the database workflow (done)

- Create, list and delete projects from the console and the API.
- `supabase link`, `db push`, `db pull`, `gen types`, `secrets set`.
- supabase-js against each project: sign-up with magic link, REST with row-level security, storage upload, realtime subscription.
- Organizations, quotas and audit present in the data model.

Exit: the end-to-end suite passes on a fresh server from one install command.

## Milestone 2: functions and keys (done)

- Functions deploy service; `functions deploy` in both modes.
- The official Model Context Protocol (MCP) server against our API.
- `sb_publishable_` and `sb_secret_` keys with asymmetric signing.

## Milestone 3: apps (done)

A project serves its app's frontend, and our own CLI makes the whole workflow one tool. Minimal first; each step is a task.

- Auth URL settings through the Management API (`GET` and `PATCH /v1/projects/{ref}/config/auth`, at least `site_url` and `uri_allow_list`), so a frontend on any domain can complete a magic link sign-in.
- A design system themed on the Sibillini mountains (palette, type, terminal styles), proposed by the planner and approved by Marco, used by the CLI first and the console after.
- The `sibilla` CLI (Go, decision 0019): `login` writes the profile and keeps the token, every Supabase command is passed through to the pinned official CLI with `--profile`, `--json` and `NO_COLOR` respected.
- Static site deploys: `sibilla deploy <dir>` uploads a built folder, the platform serves it on the project's site host with HTTPS, every deploy is kept and `sibilla rollback` makes an earlier one live at once; single-page app fallback; the site's default auth `site_url` is its own address.
- The console shows a project's deploys (history, the live one, rollback).

Exit: on a fresh server from one install command, the end-to-end suite deploys a built single-page app with `sibilla deploy`, signs in from it with a magic link against the same project, rolls back to the previous deploy, and the whole backend workflow runs through `sibilla`.

## Milestone 4: one console (done, the fresh server of its exit with task 047)

The console becomes one application for the whole project (decision 0021). Each step is a task.

- 040, Studio in a frame: the proxy lets the console alone frame Studio, opens the page asked for, and hides Studio's header, menu and logo and gives it our colors, only inside the frame.
- 041, the shell: a React application built to static files and served by the Go console, with sign-in, projects (list, create, delete), the project's menu and its overview.
- 042, the rest of today's pages in React: Site and access tokens. The templates go away.
- 043, the backend sections: Database, Authentication, Storage, Functions and Realtime show Studio in the frame, each with "Open in Studio".
- 044, Settings: sign-in addresses, keys, function secrets, delete.

Exit: on a fresh server, a person signs in, creates a project, opens a table, the users, a bucket and the site, changes a secret and rolls a deploy back without leaving the console, at desktop and phone width; the end-to-end suite does the same in a real browser, and fails when a Studio upgrade brings its header or menu back.

## Later

- A design pass on the console (and on the preview page of the design system): Marco finds the HTML side poor. Until then the console only takes `docs/design/tokens.css`.
- One user interface for the whole project: a React console with the stock Studio inside it, made to look like a part of it and one click away whole (decision 0021). It is the design pass above, for the console.
- Custom domains for sites, with Let's Encrypt per domain (the per-project issuer of decision 0018 is the mechanism).
- Deploys from git with previews per pull request; a database branch per preview (Marco asked to keep this in view: each preview with its own database costs as much as a project, about 1 GB idle).
- Server-rendered apps as containers, only if a real app needs it.
- A first real install with Let's Encrypt on a public domain.

- Backups and restore, tested.
- Tested upgrades between upstream self-hosted releases.
- Sharing services between projects, when memory asks for it.
- A high-availability cluster of 3 to 10 servers.

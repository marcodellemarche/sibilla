# Spike 3: stock Studio per project behind our console

Verified on 2026-11-18 with the operator and project charts `0.8.4` on k3d, Studio `supabase/studio:2026.11.02-sha-a05e7ec`, and a headless Chromium (Playwright `1.65.1`) driving a stand-in console. Code and full notes: `spikes/studio/` (`FINDINGS.md`, `verify.sh`). Brief: `tasks/done/009`.

## Result

Pass, with one host per project. The unmodified Studio of each project opens from the console with no second login, shows only its own project, lists its tables and runs SQL. Serving Studio under a path of the console host does not work without rebuilding the image.

## Facts we rely on

- Each project's Envoy serves Studio at `/` behind HTTP basic auth; the credentials are in `<fullname>-envoy-auth` (`username` is `supabase`, `password` is random). Envoy strips the `Authorization` header before Studio.
- A proxy of ours on a host per project (`studio-<ref>.<host>`) that checks the console session, adds `Authorization: Basic ...`, drops the console cookie and forwards to the project's Envoy is enough. The browser never sees the credentials or a `WWW-Authenticate` header.
- Studio in the browser calls only its own host (pages, `/_next/`, `/api/`, `/monaco-editor/`, `/img/`). Its database calls go to postgres-meta inside the cluster.
- Self-hosted Studio has one project, at `/project/default`. `/` answers `307` to `/project/default`, root-relative, and its assets and API calls are root-relative too. Next.js `basePath` would fix a path prefix but is set at build time, so a path prefix means our own image.

## What the console must do

- Serve each project's Studio on its own host, check the session there, and add the basic auth header server side.
- Not scope its session cookie to a parent domain shared with tenant hosts: `<ref>.<host>` serves tenant code (Edge Functions), which would receive the cookie. Studio hosts go on a separate domain, or each Studio host gets its own host-only cookie through a one-time token from the console.
- Listen on both `127.0.0.1` and `::1` in development: `*.localhost` resolves to both.

# Scorecard: experiment A (Coolify plus its Supabase template)

Date: 2026-11-22. Coolify 4.7.6 (pinned through the install script argument, confirmed by the running image), its Supabase template (Postgres 15.8.1.085, GoTrue v2.186.0), Railpack build, local VM a.

Scope: Marco tested the platform around the app, not the app itself. Checklist steps 2 to 5 were proven at the backend level by the planner (magic link mail delivered, `pg_cron` to `send-push` through `pg_net` answering 200), not by using Notes. Step 6 (redeploy and rollback), backups and updates were not tried. Minutes were not timed.

## What worked

- Install: one command, the pinned version really installed, dashboard and admin in a few minutes.
- The Supabase template came up with every service healthy, including Studio, imgproxy, Logflare and Supavisor.
- `pg_cron`, `pg_net` and Vault are there: Notes's 21 migrations applied unchanged and the push cron job reached the function.
- Traefik routes `*.exp-a.localhost` even with the host port in the URL.
- Railpack built the Vite app with no configuration; static output on nginx.
- Coolify has a full REST API (off by default), used to fix the app's variables and the SPA flag.

## Snags, in order

1. Service environment variables were saved only in part, with no feedback: a first save kept none, a second kept two of seven. The app's build variables were not saved either and the first build shipped without them, silently (Notes then runs offline).
2. The template's `API_EXTERNAL_URL` defaults to `http://supabase-kong:8000`, an internal name: magic link mails would carry a link no browser can open.
3. Postgres is not reachable from outside. Migrations needed an SSH tunnel to the container's internal IP, and `sslmode=disable` because the template's Postgres has no TLS.
4. No `functions deploy`: functions are copied by hand into a folder on the server. JWT verification is one switch for all functions (off by default), there is no per-function setting.
5. Every variable of the service lands in every container: the dashboard password, Logflare tokens and the database URL are visible to the functions runtime.
6. Vault secrets set by hand in Studio's SQL editor (same as on Supabase Cloud). A placeholder pasted by mistake needed an update.
7. The recommended Git source (a GitHub App) assumes a server reachable from the internet; the deploy key path is less visible.
8. The docs still describe Nixpacks; the UI offers Railpack and marks Nixpacks deprecated.
9. Single-page app fallback is off by default (deep routes 404); the `is_spa` flag exists in the API, Marco did not find it in the UI.
10. Three applications were created while finding the right source type.

## What I missed (compared with Vercel plus Supabase Cloud)

- The Supabase CLI against the backend: `link`, `db push` without a tunnel, `functions deploy`, `secrets set`, `gen types`.
- One place that shows which variables actually reached a container.
- Per-function JWT settings, TLS on Postgres.

## Day two

Not tried. Each app would get its own full Supabase stack (12 containers) managed by hand.

## Gut feeling

To be filled by Marco.

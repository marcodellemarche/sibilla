# Scorecard: experiment A (Coolify plus its Supabase template)

Date: 2026-11-22. Coolify 4.7.6 (pinned through the install script argument, confirmed by the running image), its Supabase template (Postgres 15.8.1.085, GoTrue v2.186.0), Railpack build, local VM a.

Scope: Marco tested the platform around the app, not the app itself. Checklist steps 2 to 5 were proven at the backend level by the planner (magic link mail delivered, `pg_cron` to `send-push` through `pg_net` answering 200), not by using the app. Step 6 (redeploy and rollback), backups and updates were not tried. Minutes were not timed.

## What worked

- Install: one command, the pinned version really installed, dashboard and admin in a few minutes.
- The Supabase template came up; every container we listed that reports its health was healthy, including Studio, imgproxy, Logflare and Supavisor.
- `pg_cron`, `pg_net` and Vault are there: the app's 21 migrations applied unchanged and the push cron job reached the function.
- Traefik routes `*.exp-a.localhost` even with the host port in the URL.
- Railpack built the Vite app with no configuration; static output on nginx.
- Coolify has a REST API (off by default), used by the planner to set the app's variables and the SPA flag.

## Snags, in order

1. Environment variables did not reach the containers at first: none of the seven after the first deploy, two after the second, all after the third. The app's build variables were not in Coolify's database either, and the first build went out without them (the app then runs offline). Whether Coolify lost them or they were not entered and saved was not checked, so this is not counted as a Coolify defect.
2. The template's `API_EXTERNAL_URL` defaults to `http://supabase-kong:8000`, an internal name: magic link mails would carry a link no browser can open.
3. Postgres is not reachable from outside. Migrations needed an SSH tunnel to the container's internal IP, and `sslmode=disable` because the template's Postgres has no TLS.
4. No `functions deploy`: functions are copied by hand into a folder on the server. JWT verification is one switch for all functions (off by default), there is no per-function setting.
5. The functions runtime receives variables of other parts of the service: the dashboard user, Logflare tokens, the database URL with its password. Only that container was inspected in full.
6. Vault secrets set by hand in Studio's SQL editor (same as on Supabase Cloud). A placeholder pasted by mistake needed an update.
7. The recommended Git source (a GitHub App) assumes a server reachable from the internet; the deploy key path is less visible.
8. The docs list Nixpacks next to Railpack (beta); Marco found Nixpacks marked as deprecated in the UI.
9. Single-page app fallback is off by default (deep routes 404). The planner set the `is_spa` flag through the API; whether the UI shows it was not checked.
10. Three applications existed at the end, only one in use; how the other two came to be was not checked.

## What I missed (compared with Vercel plus Supabase Cloud)

- The Supabase CLI against the backend: `link`, `db push` without a tunnel, `functions deploy`, `secrets set`, `gen types`.
- Per-function JWT settings, TLS on Postgres.

## Day two

Not tried. Each app would get its own full Supabase stack, more than ten containers.

## Gut feeling

To be filled by Marco.

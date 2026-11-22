# Brief: port Notes to self-hosted Appwrite (experiment C)

You work in `/home/dev/notes-appwrite`, a git worktree of the Notes repository on the branch `exp/appwrite`. This brief overrides the repository's own `CLAUDE.md` where they disagree: here you never work on `main`, never push anything, and never deploy anything to production.

## Why

Marco is comparing three ways to host his apps on his own server: Coolify with its Supabase template, Sibilla (our multi-project Supabase), and Appwrite. Notes is the test app for all three. Coolify and Sibilla run Notes unchanged; Appwrite has no Postgres with SQL, row-level security, `pg_cron` or `pg_net`, so Notes must be ported first. Two things come out of this task and both matter equally:

1. A Notes build that runs against Appwrite 2.7.4, so Marco can deploy it on Appwrite Sites and use it.
2. An honest record of what porting cost and what got lost. "This part cannot be done on Appwrite" is a valid, useful result when you show why.

## The app

Read `CLAUDE.md`, `docs/coach/PLAN.md` (sync and coach invariants), `docs/notifications/README.md` or whatever file in `docs/notifications/` explains push, and the migrations in `supabase/migrations/` (0001 to 0021) and their tests in `supabase/tests/`. Supabase is used through `src/core/sync/supabaseClient.ts` and about twenty files under `src/core/` (sync, auth, coach, feedback, telemetry, push, import). The server holds real logic: server-set `updatedAt`, last-write-wins, RPCs, owner-only and coach-to-athlete row-level security, a `pg_cron` job every 5 seconds that calls the `send-push` Edge Function through `pg_net`. Three Edge Functions: `import-routine`, `send-feedback`, `send-push`.

## The local Appwrite

- Run Appwrite 2.7.4 (`appwrite/appwrite:2.7.4`, pinned, never `latest`) with Docker on this machine, in `/home/dev/notes-appwrite/.appwrite-dev/` (add that path to `.git/info/exclude`, not to `.gitignore`). Installer: `https://appwrite.io/docs/advanced/self-hosting/installation`; it can also be set up from the compose file and `.env` by hand. Use HTTP port 8580 and HTTPS port 8543, `_APP_DOMAIN=localhost`, and turn off the forced HTTPS redirect (`_APP_OPTIONS_ROUTER_FORCE_HTTPS=disabled`) if plain HTTP is simpler. Pick PostgreSQL if the installer offers it.
- For mail (magic URL sign-in), run a Mailpit container on SMTP 11025 and web 18025, pinned by tag, and point `_APP_SMTP_*` at it (`_APP_ALLOWED_INTERNAL_ADDRESSES` may be needed).
- Pin the Appwrite CLI version you use (`npx appwrite-cli@<version>` or a local devDependency).
- Ports you must not use, other work runs on them: 80, 443, 2222, 5432, 6443, 18000, 18080, 54320 to 54329.
- Docker hygiene: name everything you create with the prefix `notes-aw-` or keep it inside the compose project in `.appwrite-dev/`. Never run `docker system prune`, `docker builder prune`, `docker volume prune` or any global cleanup, and never touch containers, images or volumes you did not create. At the end leave your Appwrite stack stopped (`docker compose stop`), not removed, so it can be inspected. Check `df -h /` before pulling images and stop if less than 40 GB is free.

## What to do, in priority order

Work in this order and commit after each step that works (small commits, English imperative subjects, no trailers):

1. Sign-in with magic URL through Mailpit, and the session in the browser.
2. Owner data sync: the Dexie push and pull with server-set `updatedAt`, tombstones and last-write-wins, with only the owner able to read and write their rows. Reproduce the server-side rules (migrations 0006, 0008 and friends) with Appwrite's tools (permissions, functions, events) and say where the guarantee is weaker than with Postgres.
3. Coach mode: links, routine assignments, comments, templates and groups, coach logged sessions, guides, with the same visibility rules as the RLS policies.
4. The functions `import-routine` and `send-feedback` as Appwrite Functions.
5. Push at the end of a rest: the queue, the 5-second schedule, `send-push` with Web Push (VAPID). Find out what Appwrite offers (scheduled functions and their minimum interval, Messaging and whether it supports browser Web Push) before building anything.
6. Delete account, telemetry, AI import usage.

Keep the app able to run against Supabase too only if it is cheap; a clean switch to Appwrite on this branch is fine.

Put everything Appwrite needs on a fresh instance in `appwrite/` at the repository root: `appwrite.config.json` (tables, columns, indexes, permissions, functions, the site) and a short `appwrite/README.md` with the exact commands to set up an empty Appwrite project from it, the env vars the build needs, and how to build and deploy the site. Marco will run those steps himself on a fresh Appwrite in a VM, so they must work from nothing.

## Verification

- `npx tsc -b --noEmit --force` and `npm run build` green, `npm run test:unit` green (adapt or skip tests that only test Supabase code, and say which).
- Against your local Appwrite, prove each step you claim done with a script or test that runs it for real (Playwright on the built app, or a Node script with the Appwrite SDK): sign in through Mailpit, push and pull rows, a second user cannot read the first user's rows, a coach sees exactly what the RLS tests say it should. Show that each visibility check can fail (break a permission and see the check go red).
- Run the setup in `appwrite/README.md` against a second, empty Appwrite project on your instance and show the app works there too.

## Time

You have at most 8 hours. If a step turns into a rabbit hole, write down why, timebox it, and move to the next. Commit as soon as something works.

## Report

When you finish or stop, write `PORT.md` at the repository root of the worktree and commit it. In Italian, short and concrete:

- What works on Appwrite, with the command that proves it.
- What does not, or works with weaker guarantees, and why (link the Appwrite doc page you read).
- A table: Supabase piece (migration, policy, RPC, trigger, function, cron) to what it became in Appwrite, with the effort it took.
- Hours spent per step, and the size of the diff (`git diff --stat origin/main`).
- Your honest opinion: for an app like Notes, how much does leaving Postgres hurt?

Never ask questions: if you are blocked on something only Marco can decide, write it in `PORT.md` and stop.

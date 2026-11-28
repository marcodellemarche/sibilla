# Product experiments: where should a real app live?

Three ways to self-host the same real app, tried by hand on local VMs. The point is to learn which one Marco would actually use for his apps, before deciding what Sibilla becomes. Each experiment ends with a filled scorecard; the scorecards decide, not opinions.

| | Frontend | Backend | Guide |
|---|---|---|---|
| A | Coolify | Coolify's Supabase template | `a-coolify.md` |
| B | Coolify | Sibilla | `b-sibilla.md` |
| C | Appwrite Sites | Appwrite (the app ported on branch `exp/appwrite`) | `c-appwrite.md` |

The app today runs on Vercel plus Supabase Cloud. It is a good test because it uses most of what a real app needs: a static PWA build with `VITE_*` variables, magic link sign-in, 21 migrations with row-level security and pgTAP tests, three Edge Functions, and push notifications through `pg_cron`, `pg_net` and Vault.

## Rules

- Start a stopwatch when the VM is up and stop it when the checklist below passes. Write down the minutes for each part on the scorecard.
- Write every snag as it happens, even small ones: a wrong doc, a field you did not understand, a restart that fixed something.
- Stuck for 15 minutes on the same thing: note it, then ask for help. The time stays on the card.
- Use test data only, never production data. The functions that need paid keys (`import-routine` with OpenAI, `send-feedback` with Resend) are optional: try them only if you want to spend a real key.
- One VM at a time is fine. B reuses A's Coolify for the frontend, so do A before B and keep A's VM until B is done.

## The checklist (same for all three)

1. The site opens from the server's own address.
2. Sign in with a magic link; the mail lands in the mail catcher.
3. Log a workout with two sets, reload, then open the app in another browser profile with the same user: the workout is there.
4. A second user signs in, the first links them as coach, the coach sees the athlete's routine and nothing else.
5. Push at the end of a rest arrives (needs VAPID keys: `npx web-push generate-vapid-keys`).
6. Change one visible string in the code, deploy again, then roll back to the previous deploy.

A step that cannot be done at all is a valid result: write why.

## VMs

`./vm.sh a up` and `./vm.sh c up` start a fresh Ubuntu 24.04 VM (4 CPUs, 60 GB disk) on the pinned image and QEMU Sibilla uses; `./vm.sh <a|c> ssh` opens a shell, `./vm.sh <a|c> down` throws it away. Experiment B uses Sibilla's own VM (`make vm-up` in the main checkout).

| VM | Host port | VM port | What |
|---|---|---|---|
| a | 2231 | 22 | SSH |
| a | 28080 | 80 | Coolify's proxy: every app and the Supabase API |
| a | 28000 | 8000 | Coolify dashboard |
| a | 26001, 26002 | 6001, 6002 | Coolify realtime and web terminal |
| a | 28025 | 8025 | Mailpit UI |
| c | 2233 | 22 | SSH |
| c | 38080, 38443 | 80, 443 | Appwrite |
| c | 32080 | 20080 | Appwrite install wizard |
| c | 38025 | 8025 | Mailpit UI |

Names under `.localhost` resolve to this machine with no DNS setup, so `http://app.exp-a.localhost:28080` reaches VM a's proxy. A real server would add DNS records and Let's Encrypt; note on the card anything that only a local setup makes easy or hard.

## Scorecard

Copy `scorecard.md` to `results/<a|b|c>.md` and fill it.

# Handoff

## Where the session of 2026-11-24 stopped

Sibilla runs on a test server since 2026-11-24, 20:55 UTC: `https://console.sibilla.example.com`, Let's Encrypt certificate, mail through Resend (the server accepted a test mail), bundle `9a657a1` (arm64) in `/opt/sibilla-9a657a1`. It is for trying: no backups, no upgrade, so Notes stays out (Marco, 2026-11-24). The admin user is `sibilla@example.com`, its password in `/var/lib/sibilla/admin-password` on the server (root only), the Resend key in `~/resend-key`. Rules saved before the install: `~/backups/host/`. Tried as a person would on 2026-11-24, 20:57 to 21:08 UTC, all of it working: project `prova` (ref `aaaaaaaaaaaaaaaaaaaa`) created in the console, healthy after 7 minutes of which most is pulling images, its Let's Encrypt certificate in under 40 s; `sibilla login`, `link`, `db push --remote` from Marco's PC; two deploys, rollback and forward; a magic link accepted by Resend (to `delivered@resend.dev`), and a link made by the admin route signing in from the site, with a note kept behind row-level security. Not seen: the mail in a real mailbox. Left there: the project `prova` and its site, for Marco to try. k3s restarted once by itself during that first install (see the backlog). On 2026-11-25, with Marco's yes, the old images and build cache of the longruns went (by name and by id, nothing of Marco's other containers): 26 GB free.

A copy of Notes runs there since 2026-11-25, with Marco's yes, for trying, with invented users: project `notes-prova` (ref `bbbbbbbbbbbbbbbbbbbb`, healthy in 75 s), from a clone of `~/notes` at `3c07286` in `.cache/oracle/` (private, ignored by git; it holds the access token `notes-prova dal PC` and the project's keys). 21 migrations, 3 functions, new VAPID keys and cron secret, the Vault secrets. Verified: the `pg_cron` job calls `send-push` on the project's public URL and gets 200 (so the snag 8 of experiment B does not exist with real DNS); the PWA is served with its service worker and its inner routes; a sign-in link from the admin route lands in the app, which syncs; row-level security holds between two users. Not set: `RESEND_API_KEY` and `OPENAI_API_KEY` (feedback mail and photo import), no real push device, no data of the real Notes. `sibilla secrets set` and `functions deploy` ask for consent under an agent: `--yes`.

On the server: nginx and Notes Master are off (dump in `~/backups/notes-master/`), cv-studio, Hermes, opencode and the Cloudflare tunnel work. Tailscale keeps 443 on `tailscale0` (a rule in `nat PREROUTING`). `ntfy` over the tailnet was broken before: `tailscale serve` is set for the old machine name. The host is Ubuntu 20.04 on cgroup v1. Longruns and `env-up` do not go on that server any more: 5432 and the memory are the platform's. Remote commands go through `bash -s`, its login shell is zsh.

## Where the session of 2026-11-25 stopped (read this first)

Tasks 041 to 044 are merged and pushed, each with a from scratch `make e2e` of the planner's. Task 044 was finished in the night of 2026-11-25: what its review found is in the implementer table of `status.md`.

On 2026-11-26, with Marco's yes, the console and the API on the test server moved to `c07d0ad` by hand: the two images imported, `kubectl set image` on `sibilla-console` and `sibilla-api`, nothing else (no migration and no manifest changed since `9a657a1`). Before it, a dump of the platform database in `/var/lib/sibilla/backups/` (root only). The sites server, the router and the functions sidecars still run the `9a657a1` API image, and `install.env` and `/var/lib/sibilla/manifests` still say `9a657a1`: the first `install.sh --upgrade` (task 048) brings them in line. Back: `kubectl rollout undo` on the two Deployments. `pg_dump` 17.6 and later end the dump with a `\unrestrict` line after "dump complete", so a check of the last line alone fails.

Task 048 is merged (2026-11-27). Marco upgraded the test server with it the same day, 11:27 UTC: `sudo ./install.sh --upgrade` from `/opt/sibilla-6390367`. Checked after: `install.env` says `6390367`; the API, console, router and sites server run `6390367`, and so do the functions sidecars of `prova` and `notes-prova`; 33 pods running, none failing; both projects answer on REST and on their sites. The dump it made is in `/var/lib/sibilla/backups/upgrade-20261127T112705Z-4JDXQe/`. The hand-set images of 2026-11-26 are gone with it.

On 2026-11-28 Marco upgraded the test server again, to `8097cea` (task 050, custom domains), from `/opt/sibilla-8097cea`; all four deployments on `8097cea`, no pod failing. He added a CNAME `notes-prova.example.com` to `bbbbbbbbbbbbbbbbbbbb.site.sibilla.example.com`, and the planner added it to `notes-prova` through the API: ready in about 40 s (cert-manager saw 503 for the challenge for 30 s while its solver came up), certificate from Let's Encrypt `YR1`, the site answers 200 on it. The first custom domain with a real ACME exchange. `notes-prova`'s sign-in addresses were not changed.

On 2026-11-28, with Marco's yes, the planner turned backups on for the test server (tasks 051 and 052 merged, `cd7fd29`): bucket `sibilla-backups` on the S3 provider (`s3.example.com`, `eu-west-1`), prefix `sibilla.example.com/`; the S3 keys in `/root/s3-credentials` (from `~/.local/state/sibilla/s3-credentials` on the PC), the public key in `/root/sibilla-backups-public.asc`. The key pair is on Marco's PC in `~/.local/state/sibilla/backup-key/` (own `GNUPGHOME`, fingerprint `0000000000000000000000000000000000000000`, no passphrase); Marco keeps a copy of the private key off the PC. `install.sh --upgrade` with the backup options from `/opt/sibilla-cd7fd29`: both projects moved, each restarted its Postgres once, a first base backup each within a minute. A restore test of `notes-prova` to `latest` into a new project matched (2 users, 22 tables, writable, the same four keys), then the test project was deleted. The first try with `1d29afc` stopped at `cannot read the version of the installed k3s`: `k3s --version | head -1` under `pipefail` lost a race; fixed in `cd7fd29`.

Notes went live on the test server on 2026-11-28, about 10:25 UTC, with Marco: project `notes` (ref `cccccccccccccccccccc`), the 21 migrations of Notes's `main` at `a4f0b2d`, then a data-only copy from the Supabase cloud project `dddddddddddddddddddd` (`auth.users`, `auth.identities`, every `public` table but `pushSubscriptions` and `pushQueue`; 7 users, 1079 set logs, 70 sessions, matching the cloud). New VAPID keys, so the old push subscriptions were dropped; the Notes commit `fbf3424` (branch `move-to-sibilla` in `.cache/oracle/notes-live`, not pushed yet) makes the app subscribe again when the server key changed. Function secrets: the new VAPID pair, the Resend key Sibilla's mail uses, a new OpenAI key from Marco, `PUSH_CRON_SECRET` copied from the cloud Vault; the Vault holds it and the new `push_function_url`. Site built with the new URL and keys, deploy 1. Sign-in addresses: `https://notes.example.com` and the project's site host. Marco moved the CNAME of `notes.example.com` from Vercel to the site host; the domain was ready in under a minute (Let's Encrypt `YR2`); the APK and `assetlinks.json` are served. Backups are on for it. Every user signs in again once (new JWT secret). The cloud project and Vercel are untouched, as the way back. Secrets of the move are in `~/.local/state/notes/` on Marco's PC (0600): the cloud database password, `functions.env`, `openai.env`, the dumps. Next for Notes: push the branch with its CI moved to `sibilla` (migrations, functions, the site through `actions/deploy`), turn off Vercel's deploys, and decide when to shut the cloud project down.

Task 049 is merged (2026-11-27): `spikes/backup/FINDINGS.md`, decision 0024 (WAL-G with OpenPGP, Marco's choice). Next: the backups themselves, then Notes goes live on the test server (Marco, 2026-11-27: as soon as the WAL-G backups are in).

Left on the machine: the Docker network `sibilla-backup-net`, which cannot be removed because Marco's `kind-control-plane` is attached to it (not by our scripts); Marco decides.

What 047 found in the suite, both real on a server too: the five browser files compared every address with the ported console origin while a browser follows the printed one, so every navigation was aborted; and the Studio host pattern ended in `($|:)`, which holds only when the URL carries a port, so every Studio frame was aborted too. Both are fixed in `e2e/src/target.ts` and the five files. A third, a flake: the settings page's secret key test waited 30 s for the page to re-read the project after `goBack`, where `openSettings` gives the same read 60 s; under a loaded box it timed out once in three full runs.

Backups, found on 2026-11-25 with the keys (a throwaway bucket `sibilla-spike-backup`, scripts in `.cache/backup-spike/`, `with-keys.sh` runs a command with the keys in its environment and prints nothing): the keys see all the buckets of Marco's account (35), so they must not go on a server as they are; the gateway ignores `If-None-Match`; restic works (100 MB in 30 s, 0 bytes for no change, 0.7 MB for one byte changed in a 100 MB file, a restore in 1 minute, identical).

How to run things: pi with `bash ~/sibilla/.cache/logs/run-pi.sh <worktree> <timeout> <log> -p --model model-b --thinking high --session-id sib-0NN @<brief> </dev/null`, as a background task (a `nohup` dies with the shell). Files in `.cache/runs/` (a reboot empties `/tmp`, and the PC went down twice). `env -u LD_LIBRARY_PATH` before anything that starts Chromium. One browser test file against a kept project: `.worktrees/console/.cache/043/one2.sh` shows how (set the project's ref).

A Docker network made or removed on this machine, by any other project's tests, makes Chromium drop its requests (`ERR_NETWORK_CHANGED`): the Studio frames stay on the title "Supabase". `e2e/src/browser.ts` has `visit` and `countNetworkChanges`; only the newer browser files use them.

After milestone 4, in Marco's order (2026-11-25): first upgrading an install to a newer bundle, then backups with a tested restore, then the real Notes. Backups go to the S3 provider S3, endpoint `s3.example.com`; the bucket does not exist, Marco wants us to create it. The keys (access key, then secret key, one per line) are on Marco's PC in `~/.local/state/sibilla/s3-credentials`, 0600, to be used without reading or printing them; nothing is on the test server and they were never tried. Today everything a project keeps is on the server's disk: the database, and the Storage files too (`STORAGE_BACKEND=file`, seen on the server).

What Marco asked of backups on 2026-11-25: as continuous as possible, and differential, so that a day with no change uploads nothing and a changed comma uploads little more than a comma. Seen so far, to be researched in a decision and a spike, nothing decided: the pinned `supabase/postgres:17.6.1.136` has `pg_basebackup` and `pg_combinebackup` (Postgres 17 does incremental base backups, which need `summarize_wal`), `wal_level = logical`, and a leftover `/etc/postgresql-custom/wal-g.conf` with no `wal-g` binary, and neither pgBackRest nor restic. Candidates: continuous WAL plus Postgres 17 incrementals through a receiver of ours outside the image; pgBackRest or WAL-G in a container of their own; a deduplicating and encrypting tool such as restic or kopia for the Storage files, the platform database and the secrets. The image is never modified. Encryption before upload, with a key kept off the server, was proposed and not answered; so were 7 daily and 4 weekly copies.

Marco's preferences met today: no VM on the PC (it is loaded, the check moved to the test server), explain names before using them, the PC may suspend and cut a local pi run.

## After the longrun (2026-11-24, on Marco's amd64 machine)

Milestone 3 is closed: `make vm-e2e` passes 82 of 82 on a fresh VM, `make e2e` 82 of 82 locally, both on `c60edf9`. The first VM run failed 4 of 19 files, all in the suite: three followed the platform's printed addresses without going through `target().hostUrl`, one copied a `.temp` folder an earlier run had left in `e2e/supabase`.

The planner's review of the CLI and the site deploys found one defect, fixed: a site path that is not UTF-8 answered 503. Studio was slow (27 s to a table's rows) because the proxy read the Envoy credential from Kubernetes on every request; it is cached now (2.5 to 4 s).

Next is the React console (decision 0021). Marco chose it before backups and upgrades, and will try the other two options (Studio on its own, Platform Kit) after it is built. He is looking for a cheap server to host Sibilla until he has his own: the install is amd64 only.

Written 2026-11-24 by the unattended planner run "longrun m3" (Marco's rules for it in `~/.local/state/longrun/m3/ANSWERS.md`), after closing task 039. Milestones 1 and 2 and HTTPS are closed and on `main`. Every task of milestone 3 (apps) is done, 034 to 039. What is left is the milestone's exit on a fresh server, which needs the VM on Marco's amd64 machine.

## Task 039, the console's Site page (closed 2026-11-24)

Brief `docs/tasks/done/039-console-site-page.md`, spec `docs/spec/console.md`. Built by `model-b` through pi (session `sibilla-039`), one review round of 25 points, finished by the planner. Code: `cmd/sibilla-console` (`handleSite` and `handleSiteRollback` in `server.go`, `address.go`, notices in `session.go`, `static/console.css`, `templates/site.html`), `docs/design/design.go` (embeds the tokens and the mark), `docs/design/check.mjs`. End to end: `e2e/test/console-site.test.ts`.

Verified by the planner on the arm64 server: `make check` and `check-selftest` all PASS, `make e2e` 82 of 82 twice, each on an environment created from nothing. By hand in a real Chromium, dark and light, on a project with three deploys: the menu, both buttons, the notice once and gone after a reload, the dot's computed color, no sideways scroll at 380 px. Thirteen deliberate breaks, rerun by the planner, each fail a named test or the `design tokens` check: the forgery check off, a notice kept, a 5xx as a plain refusal, the labels the same, a redirect followed, two refs unescaped, the time not in UTC, a 401 on the rollback not ending the session, the project's name unescaped, a color, a `style` attribute, a status without a dot.

Not verified: `make vm-e2e` (no KVM here). The end-to-end file compares the addresses as the platform prints them (`projectPublicUrl`, `sitePublicOrigin`), so it should pass where the platform prints no port, but it never ran there.

Seen once, not explained: right after `make env-console` the first page load in Chromium timed out after 30 s, and the request is not in the new pod's log; the next one was instant. The console has one replica, so the rollout is the suspect, not proven.

Choices made alone (reversible): "Roll back to deploy 3" below the live one, "Make deploy 5 live" above it; no confirmation; the console's client follows no redirect; a page that fails keeps answering 502 with the API's message, as before; the console's markup kept its structure, only the components of `system.md` it already had.

## Task 038, `sibilla deploy` and `sibilla rollback` (closed 2026-11-24)

Brief `docs/tasks/done/038-sibilla-deploy.md`, spec `docs/spec/cli.md` ("`deploy` and `rollback`"). Built by `model-b` through pi (session `sibilla-038`), one review round of 29 points, finished by the planner. Code: `cmd/sibilla/deploy.go` (the commands), `sitefolder.go` (scan and archive), `linked.go` (the linked project), `internal/config/site.go` (requests, upload watchdog), `internal/siterules` (limits and path rules, shared with the API). End to end: `e2e/test/sibilla-deploy.test.ts` and the fixture app `e2e/site-app/`.

Verified by the planner on the arm64 server: `make check` and `check-selftest` all PASS, `make e2e` 81 of 81 twice, each on an environment created from nothing. By hand on a project of its own, only with `sibilla`: login, link by name, `db push`, three deploys, rollback back and forward, the refusals, the spinner on a pseudo-terminal, and the app in a real Chromium (the magic link asked from the served page, the landing signed in, a note saved under row-level security, still there after a reload). The deliberate breaks of the brief, rerun by the planner, each fail a named test; the modification times one did not until the planner made `TestDeployOfTheSameFolderTwiceIsTheSameBytes` change the times and modes between its two deploys (pi had reported it as caught). A stall that never fires shows as `TestDeployFailsOnAnUploadThatStopsMoving` hanging until the test timeout, not as a failed assertion.

Not verified: `make vm-e2e` (no KVM here), a macOS binary actually run (it only builds), a full disk for real (a unit test stands for it).

Choices made alone (reversible): `deploy` prints its result on stderr as the end of its step and nothing on stdout (scripts use `--json`), `rollback` on stdout; every dot file is refused, only regular files `.DS_Store` and `._*` are skipped; no `sibilla deploys` list command, the numbers are in the output of a deploy and will be on the console's Site page; the linked project is looked up as the pinned CLI does (the nearest `supabase/config.toml`, `.json` or `.jsonc`, then `.temp/project-ref` there).

`e2e/run.ts` now runs each test file as its own `node --test`, in the listed order: before, the runner sorted the list itself, so the order in the file was not the real one. The last line of a run is `e2e: all N files passed, X of Y tests`.

The suite still calls the official CLI directly in a few places, on purpose: `officialCli()` proves the profile and token work without our wrapper, and one test reads the official `--help` to be sure it has no `deploy` or `rollback`.

How the browser check was done on this server, without installing anything: `apt-get download` of the Ubuntu 20.04 libraries Chromium needs, extracted with `dpkg -x` in a temporary folder and put in `LD_LIBRARY_PATH`, with the headless shell of `~/.cache/ms-playwright`. Scripts in `~/.local/state/longrun/m3/runs/038-browser*.cjs`.

Disk: `~/.local/state/longrun/m3/runs/own-cache.py` lists (`--rm`: removes, by id) only the build cache entries whose description, or whose every child's, names `cmd/sibilla-*` or `/out/sibilla`; it freed about 15 GB. Run it twice, a parent goes only after its children. The image import of `env-up` takes about 19 GB at its peak: on 2026-11-24 a run was stopped at 5.5 GB free. Freed then, all ours: the untagged `localhost:12345/sibilla-*` images, the build cache mount of `cmd/sibilla-api`. Start at 27 GB free and run nothing else heavy during the import.

## Task 037, site deploys on the platform (closed 2026-11-24)

Decision 0020, brief `docs/tasks/done/037-site-deploys.md`, spec `docs/spec/sites.md`. Built by `model-b` through pi (session `sibilla-037`), one review round of 22 points, finished by the planner over two cycles. Code: `internal/store/sites.go` and migration `0006_sites.sql`; `cmd/sibilla-api/sites.go` and `site-upload.go` (routes, upload rules); `serve-sites.go` and `serve-sites-file.go` (the server of `<ref>.site.<domain>`).

Verified by the planner on the arm64 server: `make check` and `check-selftest` all PASS, `make e2e` 74 of 74 twice, each on an environment created from nothing, and a third time on the kept one after the last test change. By hand on a project of its own: the 308s, an escaped folder name, the single-page fallback with and without `Accept: text/html`, `.well-known`, paths that try to leave, gzip with equal bytes, a range, a 304, a 405, an upload of 73 s (201), a rollback and its refusal, and the pod without a token. Seven deliberate breaks (the fallback for every request, a symlink accepted, the unpacked total not checked, headers not counted, the status not checked again under the lock, the auth default at the project URL, the foreign key to the bodies dropped) each fail a named Go test; the third one did not until the planner rewrote `TestSiteDeployRefusesTooMuchUnpacked`, whose archive was refused for another limit.

Not verified: `make vm-e2e` (no KVM here; the VM's certificate and `install.sh`'s check gained `*.site.<domain>`); a project created before the migration getting its site host on a real cluster (the engine upgrades with the full values and a Go test runs the migration's statement, nothing else).

Choices made alone (reversible): the order of the lookup puts the deploy's own `404.html` before the single-page fallback, so an app that ships one gets no fallback; dot files are refused rather than skipped (038 has to skip or name them on the client); 24 MiB allowed on top of the 100 for headers and padding; ten database connections for the sites server.

Marco's answers of 2026-11-24 (in `ANSWERS.md`): the ref in the site address is fine for now; in the console the entry and the page are called "Site", the list inside is titled "Deploys", deploys are shown by number; the console keeps its Go templates on `tokens.css` in milestone 3; a React spike runs on Marco's machine under `spikes/`, task numbers from 038 are ours.

## Task 036, the `sibilla` CLI (closed 2026-11-23)

Brief `docs/tasks/done/036-sibilla-cli.md`, spec `docs/spec/cli.md`, built by `model-b` through pi (session `sibilla-036`), one review round of 20 points, finished by the planner. Code: `cmd/sibilla` (commands, pass-through), `internal/config` (address rules, platform client, configuration files), `internal/supabasecli` (finding and downloading the official CLI), `internal/terminal` (everything printed; the site deploys use its `Step`, `Table`, `Error` and `Clean`).

Verified by the planner on the arm64 server: `make check` and `check-selftest` all PASS, `make e2e` 65 of 65 twice, each on an environment created from nothing, the four cross builds (6.5 to 7.2 MB). `env-smoke` was run once, on the cluster that disk pressure had broken (below), where it failed; it was not rerun, the suite covers it. Seven deliberate breaks (the caller's token kept, `--profile` let through, the checksum not compared, the token 0644, `logout` removing the directory, flags lost before `--`, an unknown status painted raw) each fail a named Go test. By hand: a real download (15 s, 141 MB, the second run 0.9 s and silent), the banner in 24-bit color under a pseudo-terminal, a token typed at the prompt not echoed, `logout` leaving a foreign file alone.

Not verified: `make dist` end to end and `make vm-e2e` with the new `cli/` folder in the bundle (no KVM here); for the planner on Marco's amd64 machine.

Choices made alone (reversible): `projects` is ours only bare or with `--json`, everything else goes to the official CLI; a login replaces the files with the token removed first and written last, so an interrupted one is signed out rather than mixed; `logout` removes only our own files; the host must be a DNS name, IP addresses are refused; `logout` does not revoke the token.

Design: Marco answered the four questions (blue main action, dark by default, 16 ANSI colors, the mark as it is); `tokens.css`, `system.md` and the preview follow. The check now measures `success` and `info` too (the text said it did, it did not) and keeps `success` away from Supabase's hue as well. A design pass on the console is under Later in the roadmap: no milestone 3 time on it beyond `tokens.css`.

Disk: the first run failed because `env-up`'s image import took `/` from 19 GB free down to 2.9 GB, the kubelet reported disk pressure and evicted pods (the API answered nothing, then "exists but is not healthy"). The planner removed old build cache entries by id, only those whose description or only child names `cmd/sibilla-*` or `/out/sibilla`, in several passes because a parent goes only after its children. Check `df -h /` before `env-up`: at least 25 GB free, then it is fine. A `.dockerignore` and a check in `env-up` are in `docs/backlog.md`.

## Task 035, the design system (closed 2026-11-23)

Brief `docs/tasks/done/035-design-system.md`, built by `model-b` through pi (session `sibilla-035`), one review round, finished by the planner. Everything is in `docs/design/`: `system.md` is the document, `tokens.css` the only place with color values, `check.mjs` the `design tokens` step of `make check`. It is a proposal; the next tasks use it without waiting.

For Marco to look at: open `docs/design/preview.html` in a browser and run `docs/design/terminal-preview.sh` in a terminal, whose four questions Marco has answered (`system.md`, "What Marco decided").

Verified by the planner on the arm64 server: `make check` and `check-selftest` all PASS, `make e2e` 54 of 54 twice from scratch, each break of the brief fails with the token named, the terminal preview prints no escape when piped or with `TERM=dumb` and no color with `NO_COLOR`, the page at 1280 px in Chromium has no sideways scroll. The palette's contrast was recomputed with a separate script.

Choices made alone (reversible): the palette itself; a green away from Supabase's hue as the main action; in progress is `info`, not `warning`; `check.mjs` guards colors and files only, never wording. The samples write `https://<site address>` for a deployed site, because the host is decided with the deploys task.

Noticed, not fixed: the console's templates hard-code `http://<ref>.sibilla.localhost:18000` and `--profile sibilla-local`, wrong on a real install; fix it when the console takes the design system (the deploys page task, or a small one of its own). Marco's container `app-caddy-1` on the server has been stopped (exit 128) since about 2026-11-20; we did not touch it.

## Task 034, auth URL settings (closed 2026-11-23)

Brief `docs/tasks/done/034-auth-url-settings.md`, built by `model-b` through pi (session `sibilla-034`), reviewed and finished by the planner, merged into `main`. `GET` and `PATCH /v1/projects/{ref}/config/auth` for `site_url` and `uri_allow_list`, stored with a revision in the platform database, applied by the reconciler through a Helm upgrade (`engine.ApplyAuthSettings`). The operator 0.8.4 turns the `Auth` resource's `config` into GoTrue's environment and rolls the Deployment, so GoTrue restarts once per change. Spec in `docs/spec/projects.md`.

Verified by the planner on the arm64 server, from scratch: `make check`, `env-up`, `env-smoke`, `make e2e` 54 of 54 twice, `platform-smoke`, `check-selftest`, `env-down`. Deliberate break (the reconciler skips the engine call): "the settings reach the project auth within two minutes" fails after 120 s with the old URLs last seen, and the two redirect tests fail with a `Location` on the project URL. Logs in `~/.local/state/longrun/m3/runs/034-*.log`.

Review fix by the planner: an upgrade the API started and never finished (process killed) leaves the release `pending-upgrade`, and Helm refuses every later upgrade, so the settings would never apply again. `upgradeDecision` in `internal/engine/engine.go` now rolls such a release back to its last good revision once it is older than the 10 minute install timeout, then upgrades; a younger one is `ErrUpgradeInProgress` and retried. Proved on the cluster with a forged abandoned revision (rolled back as revision 4, applied as 5) and a forged one minute old (left alone, logged every pass). Also documented: two concurrent PATCHes that each set a different field are last writer wins on the pair.

Choices made alone (reversible): the recovery waits for the install timeout instead of acting at once, because during a rolling update of the API an old pod may still be running the upgrade; `config push` is left failing (it calls `GET /v1/projects/{ref}/billing/addons` and `GET /v2/projects/{ref}/config` first, out of the brief's scope), listed under "Also open" in the status.

CI: GitHub Actions does not start (billing). Marco answered to push `main` on the planner's local verification alone and to list such commits in `docs/status.md`, "Pushed without CI". Keep doing that until a run starts again; check with `gh run list --limit 3`.

## Do next

Housekeeping first: the merge of 039 was pushed from its worktree, so the main checkout may be behind `origin/main` (`git pull --ff-only` before reading anything), and `.worktrees/039-console-site-page` (clean, merged) may still be there to remove with `git worktree remove`. The local environment is down. Start `env-up` with at least 27 GB free and no other builds.

1. The exit of milestone 3, by the planner on Marco's amd64 machine: `make vm-e2e` on `main`. It is the first VM run since task 033, so it also covers `make dist` with the `cli/` folder (036), the VM's certificate and `install.sh`'s check with `*.site.<domain>` and Traefik's read timeout (037), `sibilla deploy` (038) and the console's required `SIBILLA_CONSOLE_URL` (039). Run the `sibilla` macOS binary once if a Mac is at hand. If it is green, close the milestone in `docs/roadmap.md` and the status.
2. When GitHub Actions runs again, a CI run on `main` covers the list in `docs/status.md`, "Pushed without CI".
3. Then the next milestone, Marco's choice from "Later" in `docs/roadmap.md` (the console redesign and the Platform Kit question, whose spike runs on Marco's machine) and `docs/backlog.md`.

## Product direction (2026-11-23)

Marco wanted one product covering Supabase and what Vercel and Netlify do. We compared three ways to host his app Notes (React PWA, 21 migrations with row-level security, three Edge Functions, push through `pg_cron`, `pg_net` and Vault), guides and results in `spikes/product-experiments/`:

- A, Coolify 4.7.6 with its Supabase template: good frontend hosting (Railpack, static output, domains); a poor Supabase (no Management API, so no `link` or `functions deploy`; functions copied by hand; Postgres behind an SSH tunnel without TLS; the functions runtime gets other parts' secrets).
- B, Sibilla for the backend: Notes's own CLI workflow ran unchanged with a profile. No frontend.
- C, Appwrite: Model B ported Notes on the branch `exp/appwrite` of the Notes repository (`PORT.md` there), the planner reran its checks. Row-level security becomes permissions written on every row, cron has a one-minute floor.

Marco's decisions: Sibilla wins and stays Supabase-compatible on the backend; it adds a minimal frontend deploy and grows it step by step; our own `sibilla` CLI wraps the official one instead of forking it (decision 0019), with a polished terminal look from a design system themed on the Sibillini mountains (distinct from Supabase, with nods to it). The UI question (one interface for the whole project, maybe with Supabase's Platform Kit) stays open for a spike later (decision 0003, update). `docs/vision.md` and `docs/roadmap.md` are rewritten; a database branch per preview is under Later on Marco's request.

Two bugs found during the experiments, fixed on `main` by the planner: `install.sh` died at random because `kubectl wait` fails at once on Traefik's TLSStore CRD before it has a status (now polled), and `make vm-up` after a host power loss kept the lost VM's SSH host key.

### Rules for this run

Rules Marco set for this run: the planner is Claude, implementation goes to Model B through pi (decision 0007); Claude subagents only if Marco asks. The oracle server is arm64 with no KVM, so `make vm-e2e` cannot run there: when a task needs the VM, say so in the handoff and the status, and the planner on Marco's amd64 machine runs it. Marco's containers `app-server-1`, `app-postgres-1`, `app-caddy-1` and the GitHub Actions runner on that server are never touched.

## HTTPS on every public host (task 033, 2026-11-22)

Decision 0018, brief `docs/tasks/done/033-https.md`, built by the planner (Claude Opus) straight on `main`. Every host answers on 443 through k3s's Traefik, port 80 only redirects (a `HelmChartConfig` for Traefik), and the `TLSStore` default serves the Secret `sibilla-tls` in `sibilla-system`. Two sources, exactly one at install: `--tls-cert`/`--tls-key` (a wildcard for `*.<domain>` and `*.studio.<domain>`, checked by `install.sh`, becomes the default certificate) or `--acme-email` (cert-manager v1.21.3, Let's Encrypt production, HTTP-01; one certificate for the platform hosts as the default, and one per project for `<ref>.<domain>` and `<ref>.studio.<domain>` requested by the project's Ingress through `SIBILLA_TLS_ISSUER`). The console cookie is `Secure` (`SIBILLA_CONSOLE_SECURE_COOKIES=true`), the Studio cookies already followed the scheme.

Verified, from scratch each time: on the arm64 server, `make check` all PASS and `make e2e` 47 of 47 on the local environment (cert-manager with the CA issuer); on this amd64 machine, `make vm-e2e` 47 of 47 twice (install with `--tls-cert`/`--tls-key`, the second run on the final scripts) and `make e2e` 47 of 47 on the local environment. By hand: plain HTTP to the console answers 301 to `https://`, and curl without the local CA refuses the certificate.

Not verified: the ACME exchange with Let's Encrypt. It needs a public domain whose records point at a server with ports 80 and 443 open, which is Marco's to provide. The local environment runs the same cert-manager path with a CA issuer instead, so only the issuer differs.

Things to know:

- The local CA is `.cache/local-env/ca.crt`, kept across `env-down`. curl needs `--cacert`, Node and the CLI `NODE_EXTRA_CA_CERTS`; `e2e/run.ts` restarts itself with it.
- The local environment answers on 18443; 18000 only redirects. An environment created before this change fails `env-up`'s health check: `make env-down` first.
- `env.sh` now raises `fs.inotify.max_user_instances` before it creates the cluster, through a throwaway privileged container of the k3s image: with the other project's kind cluster holding root's 128 instances here, k3s died with "too many open files" before the node existed.
- OpenSSL 1.1 (the arm64 server) refuses `-addext basicConstraints` next to its default config's own; the scripts pass a config of their own to `openssl req`.

## Milestone 2 review and merge (2026-11-22)

The planner (Claude Opus) reran the verification of pull request 2 itself and merged it into `main` with a merge commit. On the arm64 server, from scratch on the PR head: `make check` all PASS, `make e2e` 44 of 44. On this amd64 machine, from scratch on the fixed head: the same. The review fixed, on `milestone-2` before the merge:

- `database/query` (behind `execute_sql`) answered a uuid as an array of 16 numbers: pgx decodes it to `[16]byte`. Every value JSON cannot carry (uuid, interval, bytea, ...) is now the text Postgres prints for it, arrays element by element; the MCP e2e checks a uuid.
- The row limit and the 30 s statement timeout answered "cannot run the SQL ...: " with nothing after it; they now say which limit hit (400).
- `GET /internal/functions-sync` read every function's files from the platform database on each 2 s poll before comparing the revision; it now decides "unchanged" from the metadata and the secrets first.
- The functions main service imported `jsr:@panva/jose@6`, a moving range resolved at pod start; pinned to `6.2.15`.
- The MCP e2e claimed the CLI sees the applied migration but only checked that some remote history existed; it now looks for that migration's version, and checks the refused read-only insert left no row.

Not changed, worth knowing: `read_only` on `database/query` is a convenience, not a boundary (the same token can send `read_only: false`); a function's `entrypoint_path` is not validated by the API, so a sidecar could resolve a directory outside its version directory, inside the project's own pod; the sync route is reachable on `api.<domain>` behind its 160-bit token; the functions main service fetches `jose` from JSR when its pod starts, so a server with no outbound network cannot serve functions yet.

## Milestone 2 run (branch `milestone-2`, finished)

The unattended planner run ("longrun m2") that built milestone 2 on `milestone-2`, with Marco's rules in `~/.local/state/longrun/m2/ANSWERS.md`. Tasks 029 to 032, one each, briefs in `docs/tasks/done/`. What it learned and left:

Disk, found in cycle 6: the first `env-up` of pi's run tripped the kubelet's hard eviction (`nodefs.available<5%`) during the image import, which needs about 15 GB more than the steady state while k3d's tarball and containerd's copy coexist; the kubelet then garbage-collected the freshly imported images and left the operator `Pending` on the `disk-pressure` taint. The space had gone into Docker's build cache, about 21 GB, all of it from our own three Dockerfiles: `COPY . .` sends the whole checkout (no `.dockerignore`), about 0.9 GB per API build. The planner removed only those entries, by id (`docker builder prune -f --filter id=<id>` for each `[build 5/6] COPY . .`, `go build -C cmd/sibilla-*`, `COPY --from=build` and `local source for context` record unused for over an hour), never a global prune, and the dangling `sibilla-api` images; free space went from 22 GB to 39 GB. Follow-up worth a small task: a `.dockerignore` (at least `.cache`, `e2e/node_modules`, `dist`, `.git`) so each build stops adding about a gigabyte of cache.

Choices made alone in cycle 5 (reversible): the `database/query` one-statement limit is documented, not fixed (fixing it means the simple protocol when there are no parameters, a small follow-up task if Marco wants it); in the 032 brief, signing-key and API-key ids are version 8 UUIDs from a SHA-256 of the ref and the key's identity, the legacy keys keep `id` equal to their name, and the HS256 key is reported as `previously_used` because it no longer signs but is still accepted.

Choices made alone in cycle 3 (reversible): the worker pool key is slug, version and a digest of the secrets (decision 0017 has an update), because a worker's environment is fixed when it starts; the MCP task covers the `account`, `database`, `development` and `functions` groups only, the rest (`docs`, `debugging`, `branching`, `storage`, `notebooks`, `feedback`) is out.

Follow-ups noticed, not done: the API logs every sync poll (one line per project every 2 s), which will be noisy with many projects; projects created before task 030 have no sync token and no Edge Runtime until something reinstalls them (nothing does today).

Things learned in this run:

- `docker pull repo:tag@digest` stores the image without its tag, and `docker tag` refuses a target that holds a digest. `ensure_host_image` in `scripts/env.sh` handles both: the pin is pulled, and tagged with the reference the client asks for only when that differs.
- `functions delete` needs `--yes` under `--agent yes`.
- An orphaned `tail -f` of the earlier `arm64` longrun's log was spinning a full core since 2026-11-20; the planner killed it. If the host feels slow, look for leftovers like that first (`ps -eo pid,etime,pcpu,args --sort=-pcpu | head`).
- Free space during an e2e run on the arm64 server goes from about 25 GB down to 11 GB (90% used): start one with at least 20 GB free.
- pi tends to rerun the whole verification sequence (about 45 minutes here) more than once. Tell it the planner reruns it, and give it a timeout that leaves room for its report.
- The repository's commits carry no trailers (`AGENTS.md`), whatever a harness suggests.
- `make env-up` on this host spends about 17 minutes importing images into the node; a whole verification sequence takes about 50 minutes.
- A test killed by a timeout leaves `sibilla-pgtest-*` Postgres containers running (they are ours, from `internal/pgtest`); remove them.
- When waiting on pi, do not use `pgrep -f` on a pattern that also appears in the waiting command itself: it matches itself and never ends.

## What happened before (to 2026-11-21)

- Task 027, milestone 1 exit: `make vm-e2e` builds the bundle, boots a fresh Ubuntu VM, installs with `install.sh --domain vm.sibilla.localhost`, runs the whole suite against it (`SIBILLA_E2E_TARGET=vm`, `e2e/src/target.ts`) and destroys the VM. Verified by the planner twice in a row, 26 of 26 each. The pinned Ubuntu image is kept in `.cache/vm-base` of the main checkout. The local `make e2e` rerun failed once in `env-up` (operator not ready in 10 minutes) on a host with load average 26; Marco closed the task on the VM runs. If it fails again on an idle host, look at it.
- Task 026: `make dist` builds `dist/sibilla-<git describe>.tar.gz` (our three images as one archive, the pinned k3s and helm binaries, both charts, the manifests, `SHA256SUMS`); `scripts/install.sh` runs on a fresh Ubuntu 24.04 server and installs k3s with a kubelet resolv.conf that drops the host's search domains, imports the images, installs the operator and the platform, bootstraps the admin and prints the URLs. `make vm-up`/`vm-install`/`vm-smoke`/`vm-down` try it on a throwaway QEMU VM at `sibilla.127.0.0.1.sslip.io` (host ports 2222, 18080, 5432, 6443). `deploy/platform.yaml` and `deploy/mailpit.yaml` moved out of `deploy/dev/` and now carry `__PLACEHOLDER__`s that `scripts/manifests.sh` fills for both the local environment and a server. The operator chart ships in `deploy/charts/` with `OPERATOR_CHART_SHA256`, like the project chart. `docs/install.md` has the install; `docs/testing.md` the VM targets.
- Task 025: Studio per project on `<ref>.studio.sibilla.localhost:18000`, proxied by the API (decision 0014, update) after a one-time ticket from the console. Studio sessions live in the API's memory: an API restart signs everyone out of Studio.
- Task 023: the console (`cmd/sibilla-console`, `console.sibilla.localhost:18000`, decision 0014). `make env-bootstrap` sets a password in `.cache/local-env/platform-password`. Sign-in has no rate limit yet (spec `docs/spec/console.md`, Limits).
- Task 024: the project chart is embedded in the engine (`deploy/charts/`, checksum in `deploy/versions.env`); the API never downloads it. `make env-up` drops the host's DNS search domains from the node: with them, every Go lookup of an in-cluster name from a pod waited on the host's resolvers (8 s per lookup with a home router's `Home` and Tailscale's domain), which showed up as 504s on magic links and router timeouts.
- Task 022: the platform mints one fixed login role per project, `cli_login_postgres`, the exact name the CLI's pg-delta policy excludes, and rotates its password and expiry on each mint; pulled migrations now contain no `cli_login` line.
- Task 021: `db pull --remote` works with only the routes we had; the CLI runs a shadow Postgres container on the host from a digest-pinned image (`CLI_SHADOW_POSTGRES_IMAGE`), now preloaded and cached in CI. The pulled migration contains `CREATE ROLE` lines for our `cli_login_*` roles: that is task 022.
- Task 020: `cli/login-role` (the API mints a five-minute role in the project's database as `supabase_admin`, because `postgres` is not a superuser in the pinned image), `secrets` in a Secret `sibilla-secrets` in the project's namespace, `gen types` from the project's postgres-meta. The e2e suite needs no database password any more. `read_only` login roles are refused with 400.
- Task 019: the platform's 5432 is one front door. `cmd/sibilla-router` reads the TLS server name `db.<ref>.<domain>`, computes the upstream from it (no route table, no Kubernetes client) and passes the TLS stream through; plaintext and unknown names are refused with a Postgres `ErrorResponse`. The engine writes a self-signed certificate per project into `<release>-postgres-tls` and the values turn `ssl` on through the `singleDatabase.pod` overlay (`fsGroup: 101`, `defaultMode: 0640`: Postgres loads a root-owned key only at 0640 or less). The e2e suite links in a temporary copy of `e2e/supabase` and runs `db push --remote --yes` with the password in `SUPABASE_DB_PASSWORD`; there is no port-forward any more. Decision 0013.
- Task 018: the pinned CLI with `deploy/dev/cli-profile.yaml` and a platform token lists and links projects; `make env-project-create`, `env-smoke` and the e2e fixture create and delete projects only through the API. Projects are addressed by their generated ref (`http://<ref>.sibilla.localhost:18000`, `make env-project-delete NAME=<ref>`). The database password for the port-forwarded `db push` still comes from the project secret, until the router and `cli/login-role` exist.
- Task 017: `GET`, `POST`, `DELETE /v1/projects`, `GET /v1/projects/{ref}/api-keys`, the storage and pooler config `link` reads, and a reconciler in the API that drives `creating` and `deleting` through the engine. Spec in `docs/spec/projects.md`; `make platform-smoke` now proves the whole project lifecycle.
- The engine's `Create` now creates the namespace and its RoleBinding *before* reading the release history: reading it needs the secret access the RoleBinding grants, and without the binding the API account could not install anything. `deploy/dev/platform.yaml` also grants `update` and `patch` on secrets and ingresses in a project namespace, which the Helm SDK's server-side apply needs.
- A Helm `pending-install` release (what a process killed mid-install leaves) is removed by the reconciler and installed again on the next pass. Without that, an API restart mid-install left a project in `creating` forever.
- The spikes (tasks 001 to 009) are closed; facts in `research/spike-1-cli.md`, `research/spike-2-engine.md`, `research/spike-3-studio.md`.
- Decision 0009: the platform API and our other servers are Go, one module at the root; the end-to-end suite is TypeScript.
- Task 010: `make check` runs gofmt, go vet, staticcheck, shellcheck, go test and the e2e typecheck; `make check-selftest` applies seven deliberate breaks and checks each fails with the file named. This meets the roadmap's harness exit criterion.
- Task 011: `make env-up`, `env-status`, `env-project-create NAME=`, `env-project-delete NAME=`, `env-smoke`, `env-down`. k3d with the operator 0.8.4 and Mailpit; each project on `http://<name>.sibilla.localhost:18000`; keys in `.cache/local-env/project-<name>.env`. Every pin is in `deploy/versions.env`.
- Task 012: `make e2e` (about 6 minutes from nothing with cached images) creates a project, pushes `e2e/supabase/migrations/` with the CLI, and tests magic link sign-in, REST with row-level security, storage and Realtime with supabase-js.
- All work is merged on `main`. No worktree, no task branch, no cluster is left.

## Things to know

- Talk to Marco in Italian. The repository is in English.
- Marco wants the loop driven without stopping, except for big problems or decisions that are his (license, remote, go or stop).
- Implementation goes to `model-b` or `model-b-pro` through pi (decision 0007). A Claude subagent only if Marco asks; he allowed one once, for task 006.
- CLI 3.2.0 takes `--remote <postgres url>` for `db push` and `migration list`; there is no `--db-url`. A bare `--remote` means the linked project, which is what the suite uses; without any `--remote` the CLI targets a local stack on 127.0.0.1:54322.
- GoTrue sends at most one mail per second per project (`GOTRUE_SMTP_MAX_FREQUENCY=1s`); the suite retries a 429 or 503 on the magic link request, nothing else.
- Runs that build a cluster need more than 45 minutes: use `timeout 90m`. Tell the implementer to commit as soon as the script runs end to end once, and not to explore by hand in a kept cluster. When a run times out, save its work with a WIP commit before resuming.
- `.cache/logs/run-pi.sh <worktree> <timeout> <log> <pi args>` runs pi and stops it after 10 minutes without a model answer (not while a tool call runs).
- pi can hang on its first model request with no output. Check that the session file under `~/.pi/agent/sessions/` keeps growing; if it has not changed for a while, stop the run and resume the same session id.
- The VM and the local environment both want host port 5432. `make vm-down` before `make env-up` and the other way round.
- `make dist` names the bundle after `git describe --tags --always --dirty`, and there are no tags, so it is the short commit plus `-dirty` while the tree is dirty. `make vm-install` always copies the newest archive in `dist/`.
- If e2e fails at random with 504s on magic links or router timeouts, time a DNS lookup from a pod first (a static Go binary with `net.LookupIP` copied into the Mailpit pod does it); slow in-cluster lookups mean host search domains reached the pods.
- k3d networks keep the DNS server the host had when they were created. If the host changes network, the node cannot pull anything (`lookup registry-1.docker.io: Try again`); `make env-down` and `make env-up` fix it.
- The Model B model service failed mid-run twice (HTTP 502, then 401). Before resuming, check that `https://models.example.com/v1/models` answers (401 without a key is fine); the `172.16.0.10` address in the error is behind the gateway and not reachable from here.
- Recurring review findings: checks that cannot fail, files outside the brief's scope (root `.gitignore`, downloads in the repo root), claims in FINDINGS from reading code rather than running it. Rerun every verification yourself and read what each PASS line actually compared.
- The engine scripts raise the host's `fs.inotify.max_user_instances` to 512 while they run and restore it; Marco accepted that. Envoy does not start at the default 128.
- The engine images are cached in the host's Docker; a full engine run takes about 15 minutes.
- Kubelet stops starting pods when the host disk is near 90% full (Marco freed space on 2026-11-19, 63% after). Never prune Docker globally (`docker builder prune`, `system prune`): ask Marco to free space instead.
- This machine has containers and volumes from Marco's other projects (`supabase_edge_runtime_notes`, a kind cluster, a minio). Never remove what our scripts did not create.
- The remote is `git@github.com:marcodellemarche/sibilla.git`, private (Marco, 2026-11-19). Push `main` only after a task is closed and verified.
- `link` probes `https://<ref>.<project_host>` on 443; on this machine 443 is bound only on the Tailscale address, so the probes fail and `link` still exits 0.

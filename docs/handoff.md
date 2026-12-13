# Handoff

## Where the session of 2026-12-13 stopped (read this first)

Released: `1.5.2`, with tasks 082 (`database/query` answers 201), 083 (the default auth mail in the project's name) and 084 (the first certificate of a custom domain through a CDN). The owner's server still runs `1.5.1` until Marco says yes to `sudo sibilla-upgrade 1.5.2`.

Open, in this order:

1. The host disk is at 97%, so the local environment does not come up (CoreDNS never gets ready). Once Marco frees space, run `make e2e`, `make upgrade-test` and `make rebuild-test` on `main` and fix forward; `e2e/test/auth-mail.test.ts` and `e2e/test/domains.test.ts` were changed by 083 and 084 without running.
2. On the owner's server after the upgrade, a new custom domain behind Cloudflare with the record proxied from the start should reach ready with no DNS-only step.
3. The backlog, as below.

## Where the session of 2026-11-30 and 2026-12-01 stopped (read this first)

Released: `1.5.1`. Merged on `main` since `1.2.0`: tasks 072 to 081 (apps as owner-built images, faster verification and CI, apps in the CLI and the console, Storage file backups, the deploy action for images, restore into the same ref and the rebuild procedure, the platform database archived continuously, long caching for fingerprinted site files, the client's address behind a CDN). Decisions 0027 and 0028.

Open, in this order:

1. The slow suites have not passed on any of tasks 066 to 081. A run of `make e2e`, `make upgrade-test` and `make rebuild-test` was started on `main` before task 080; at mid-run `make e2e` had 5 failures (the console's sign-out list, and magic links finding `site_url` set to `https://app.example.test`), most likely test order after task 073 merged and reordered files. Run the three again on `main` and fix forward.
2. The backlog: upgrading k3s, the operator, cert-manager and the projects' images; project-scoped tokens; the official CLI's `orgs list` and `config push` (`db query` is task 082); password reset and invites.

## Where the session of 2026-11-29 stopped (read this first)

Paused by Marco (credits). Released and running on the owner's server: `1.1.1`. Merged on `main` since: tasks 064 and 065 (the console tour at `https://marcodellemarche.github.io/sibilla/`), 066 (projects without a backend) and 067 (adding a backend), steps 2 and 3 of decision 0026.

Stopped mid-way, to resume (brief, branch and worktree each):

- Task 068, removing a backend (`docs/tasks/068-remove-backend.md`, `task/068-remove-backend`, `.worktrees/068-remove-backend`): one WIP commit, not built or checked.
- Task 069, site-only projects in the console (`docs/tasks/069-console-site-only.md`, `task/069-console-site-only`, `.worktrees/069-console`): three commits and a WIP commit, not checked.
- Task 070, site-only projects in the CLI (`docs/tasks/070-cli-site-only.md`, `task/070-cli-site-only`, `.worktrees/070-cli`): six commits, no report yet.

Then: merge the three on `make check` and review, release `1.2.0`, upgrade the owner's server with Marco's yes, and only then run the slow suites once (`make e2e`, `make upgrade-test`, `make demo-test`), fixing forward. Marco does not want tasks to wait on the slow suites.

## Where the session of 2026-11-28 stopped

Tasks 054 to 057 are merged: the repository ready to be public, sign-in limits, signed releases with `sibilla-upgrade`, and the sign-in page. Marco asked to merge them on `make check` and the planner's review, without the slow suites, so `make e2e` and `make upgrade-test` have not run on them: run both first (`status.md`, "Next"). Checked on `main` after the fixes of task 053's run: `backups`, `auth-mail` and `console-settings` pass.

The history was rewritten (Marco's choice) with the rules of task 054, and the GitHub repository recreated empty before the rewritten `main` and tags went in. Every commit id from before the rewrite is gone; the ones in the docs were mapped to the new ids.

The release key is an ed25519 key kept outside the repository (decision 0025); its public half is `deploy/release-signers`.

Next is the list in `status.md`, "Next". GitHub Actions is down on the repository's account, so there is no CI.

Every command that starts the local environment or the box runs inside `flock <repo>/.cache/env.lock <command>` (the repository's `.cache/`): there is one of each on a machine. Never write a wait loop on `pgrep` inside the lock (it matched its own shells once and deadlocked two agents). Put `make env-down;` (or `make box-down;`) first inside the same locked command: `make env-up` keeps a cluster another worktree left healthy, with that worktree's images and CA, so a run without it tests someone else's code. On a host with nix, unset `LD_LIBRARY_PATH` for the run too (`flock ... env -u LD_LIBRARY_PATH bash -c '...'`): with it set, Chromium does not start and every browser test fails in milliseconds.

## Things to know

- The console tour lives at `https://marcodellemarche.github.io/sibilla/`, from the `gh-pages` branch (GitHub Pages builds it without Actions). Its pages have plain addresses: `make demo` builds for the path in `DEMO_BASE` (default `/sibilla/`) and writes a `404.html` that GitHub Pages serves for any deep address. To publish a new one: `make demo`, then commit the contents of `dist/demo/` plus an empty `.nojekyll` as the only commit of a fresh `gh-pages` branch and force-push it.
- Talk to Marco in Italian. The repository is in English.
- Marco wants the loop driven without stopping, except for big problems or decisions that are his (license, remote, go or stop).
- Implementation goes to an implementer on its own worktree and branch, through pi (decision 0007) or another agent the planner picks.
- CLI 3.2.0 takes `--remote <postgres url>` for `db push` and `migration list`; there is no `--db-url`. A bare `--remote` means the linked project, which is what the suite uses; without any `--remote` the CLI targets a local stack on 127.0.0.1:54322.
- GoTrue sends at most one mail per second per project (`GOTRUE_SMTP_MAX_FREQUENCY=1s`); the suite retries a 429 or 503 on the magic link request, nothing else.
- Runs that build a cluster need more than 45 minutes: use `timeout 90m`. Tell the implementer to commit as soon as the script runs end to end once, and not to explore by hand in a kept cluster. When a run times out, save its work with a WIP commit before resuming.
- pi can hang on its first model request with no output. Check that its session file keeps growing; if it has not changed for a while, stop the run and resume the same session id.
- The VM and the local environment both want host port 5432. `make vm-down` before `make env-up` and the other way round.
- `make dist` names the bundle after `git describe --tags --always --dirty`, leaving out the deploy action's `v*` tags: a release tag `X.Y.Z` when `HEAD` has one, else the short commit, plus `-dirty` while the tree is dirty. `make vm-install` always copies the newest archive in `dist/`.
- If e2e fails at random with 504s on magic links or router timeouts, time a DNS lookup from a pod first (a static Go binary with `net.LookupIP` copied into the Mailpit pod does it); slow in-cluster lookups mean host search domains reached the pods.
- k3d networks keep the DNS server the host had when they were created. If the host changes network, the node cannot pull anything (`lookup registry-1.docker.io: Try again`); `make env-down` and `make env-up` fix it.
- Recurring review findings: checks that cannot fail, files outside the brief's scope (root `.gitignore`, downloads in the repo root), claims in FINDINGS from reading code rather than running it. Rerun every verification yourself and read what each PASS line actually compared.
- The engine scripts raise the host's `fs.inotify.max_user_instances` to 512 while they run and restore it; Marco accepted that. Envoy does not start at the default 128.
- The engine images are cached in the host's Docker; a full engine run takes about 15 minutes.
- Kubelet stops starting pods when the host disk is near 90% full. Never prune Docker globally (`docker builder prune`, `system prune`): ask Marco to free space instead.
- A development machine can have containers and volumes from other projects. Never remove what our scripts did not create.
- The remote is `github.com/marcodellemarche/sibilla`. Push `main` only after a task is closed and verified.

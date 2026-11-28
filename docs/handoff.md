# Handoff

## Where the session of 2026-11-28 stopped (read this first)

Tasks 048 to 053 are merged: upgrades, the backup spike, custom domains, WAL-G backups, the deploy action (tag `v1` of this repository) and a project's own auth mail. The planner's last full run on `main` before task 053 passed (`make e2e` 160 of 162, the Studio history test failing as in the backlog; `make upgrade-test` passed). Task 053 was merged on the implementer's `make check` alone, as Marco asked; its `make e2e` was still running at the end of the session. Rerun `make e2e` on `main` first.

Next is the list in `status.md`, "Next", up to `1.0.0` and a public repository. GitHub Actions is down on the repository's account, so there is no CI: go fast, merge on `make check` and a review, and run the slow suites after.

Every command that starts the local environment or the box runs inside `flock <repo>/.cache/env.lock <command>` (the repository's `.cache/`): there is one of each on a machine. Never write a wait loop on `pgrep` inside the lock (it matched its own shells once and deadlocked two agents).

## Things to know

- Talk to Marco in Italian. The repository is in English.
- Marco wants the loop driven without stopping, except for big problems or decisions that are his (license, remote, go or stop).
- Implementation goes to an implementer on its own worktree and branch, through pi (decision 0007) or another agent the planner picks.
- CLI 3.2.0 takes `--remote <postgres url>` for `db push` and `migration list`; there is no `--db-url`. A bare `--remote` means the linked project, which is what the suite uses; without any `--remote` the CLI targets a local stack on 127.0.0.1:54322.
- GoTrue sends at most one mail per second per project (`GOTRUE_SMTP_MAX_FREQUENCY=1s`); the suite retries a 429 or 503 on the magic link request, nothing else.
- Runs that build a cluster need more than 45 minutes: use `timeout 90m`. Tell the implementer to commit as soon as the script runs end to end once, and not to explore by hand in a kept cluster. When a run times out, save its work with a WIP commit before resuming.
- pi can hang on its first model request with no output. Check that its session file keeps growing; if it has not changed for a while, stop the run and resume the same session id.
- The VM and the local environment both want host port 5432. `make vm-down` before `make env-up` and the other way round.
- `make dist` names the bundle after `git describe --tags --always --dirty`, leaving out the deploy action's `v*` tags, so it is the short commit plus `-dirty` while the tree is dirty. `make vm-install` always copies the newest archive in `dist/`.
- If e2e fails at random with 504s on magic links or router timeouts, time a DNS lookup from a pod first (a static Go binary with `net.LookupIP` copied into the Mailpit pod does it); slow in-cluster lookups mean host search domains reached the pods.
- k3d networks keep the DNS server the host had when they were created. If the host changes network, the node cannot pull anything (`lookup registry-1.docker.io: Try again`); `make env-down` and `make env-up` fix it.
- Recurring review findings: checks that cannot fail, files outside the brief's scope (root `.gitignore`, downloads in the repo root), claims in FINDINGS from reading code rather than running it. Rerun every verification yourself and read what each PASS line actually compared.
- The engine scripts raise the host's `fs.inotify.max_user_instances` to 512 while they run and restore it; Marco accepted that. Envoy does not start at the default 128.
- The engine images are cached in the host's Docker; a full engine run takes about 15 minutes.
- Kubelet stops starting pods when the host disk is near 90% full. Never prune Docker globally (`docker builder prune`, `system prune`): ask Marco to free space instead.
- A development machine can have containers and volumes from other projects. Never remove what our scripts did not create.
- The remote is `github.com/marcodellemarche/sibilla`. Push `main` only after a task is closed and verified.

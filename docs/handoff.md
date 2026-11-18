# Handoff

Written 2026-11-18, end of the second session. The three spikes are done; the next session starts the test harness.

## What happened

- Spike 1 (tasks 001 to 005): the unmodified CLI 3.2.0 works against our API through a profile file: `projects list`, `link`, `db push`, `secrets`, `gen types`, `functions deploy` in both modes. One router on 5432 serves every project by TLS server name. Marco gave the go on 2026-11-17. Facts: `research/spike-1-cli.md`.
- Spike 2 (tasks 006 to 008): the unmodified community operator on k3s runs one stack per project, supabase-js works against it, an upgrade 0.8.3 to 0.8.4 keeps data, and images can be pinned per project so tenants upgrade one at a time. Marco chose k3s with the operator (decision 0008). Facts: `research/spike-2-engine.md`.
- Spike 3 (task 009): each project's stock Studio opens from the console on its own host, through our proxy, with no second login. Facts: `research/spike-3-studio.md`.
- `research/phase-0.md` had the wrong Postgres pin; it is `supabase/postgres:17.6.1.136`.
- All work is merged on `main`. No worktree, no task branch, no cluster is left.

## Do next

1. Read `roadmap.md` (Harness) and `testing.md`, then write the harness briefs: `make check`, a reproducible local environment (k3d with the operator, from `spikes/engine/lib.sh`), the end-to-end suite with real clients (the CLI, supabase-js, a mail catcher), CI running the same commands. The exit criterion: a deliberately broken change fails `make check` with output that names the cause.
2. Before the platform API code starts, settle the open question on its language (lean: Go).

## Things to know

- Talk to Marco in Italian. The repository is in English.
- Marco wants the loop driven without stopping, except for big problems or decisions that are his (license, remote, go or stop).
- Implementation goes to `model-b` or `model-b-pro` through pi (decision 0007). A Claude subagent only if Marco asks; he allowed one once, for task 006.
- Runs that build a cluster need more than 45 minutes: use `timeout 90m`. Tell the implementer to commit as soon as the script runs end to end once, and not to explore by hand in a kept cluster. When a run times out, save its work with a WIP commit before resuming.
- pi can hang on its first model request with no output. Check that the session file under `~/.pi/agent/sessions/` keeps growing; if it has not changed for a while, stop the run and resume the same session id.
- k3d networks keep the DNS server the host had when they were created. If the host changes network, the node cannot pull anything (`lookup registry-1.docker.io: Try again`); `make env-down` and `make env-up` fix it.
- The Model B model service failed mid-run twice (HTTP 502, then 401). Before resuming, check that `https://models.example.com/v1/models` answers (401 without a key is fine); the `172.16.0.10` address in the error is behind the gateway and not reachable from here.
- Recurring review findings: checks that cannot fail, files outside the brief's scope (root `.gitignore`, downloads in the repo root), claims in FINDINGS from reading code rather than running it. Rerun every verification yourself and read what each PASS line actually compared.
- The engine scripts raise the host's `fs.inotify.max_user_instances` to 512 while they run and restore it; Marco accepted that. Envoy does not start at the default 128.
- The engine images are cached in the host's Docker; a full engine run takes about 15 minutes.
- This machine has containers and volumes from Marco's other projects (`supabase_edge_runtime_notes`, a kind cluster, a minio). Never remove what our scripts did not create.
- No remote exists. Do not push anywhere without asking.
- `link` probes `https://<ref>.<project_host>` on 443; on this machine 443 is bound only on the Tailscale address, so the probes fail and `link` still exits 0.

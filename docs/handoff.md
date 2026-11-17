# Handoff

Written 2026-11-17, second session.

## What happened

- Task 001 (spike 1, part 1) ran with `model-b`, one review round, merged to `main`. The unmodified CLI 3.2.0 works against our stub through a YAML profile with a plain `http://` API URL: `projects list` and `link` pass. Details and the leads that were wrong are in `spikes/cli-profile/FINDINGS.md`.
- Task 002 (spike 1, part 2) ran with `model-b-pro`, two review rounds, merged. `db push` works against stock `supabase/postgres:17.6.1.136`; with TLS on, the CLI sends `db.<ref>.<host>` as server name and does not verify the certificate.
- The research had the wrong Postgres pin (`17.12.0.000`); `research/phase-0.md` is fixed.
- Task 003 (spike 1, part 3) ran with `model-b`, one review round, merged. One router on 5432 serves two projects by TLS server name, TLS passed through, no certificate for clients to trust.
- Task 004 (spike 1, part 4) ran with `model-b-pro`, one review round, merged. `secrets` and `gen types` work; the CLI trusts our certificate on the tenant host through `NODE_EXTRA_CA_CERTS`.
- Task 005 (spike 1, part 5) ran with `model-b`, one review round, merged. `functions deploy` works in both modes and one stock Edge Runtime per project serves the uploads.
- Spike 1 passed. Summary of verified facts in `research/spike-1-cli.md`; architecture updated for the shared 5432. Marco gave the go on 2026-11-17.

## Do next

1. Task 006 (spike 2, part 1) is paused by Marco to save credits. `model-b-pro` timed out twice at 60 minutes without committing; an Opus subagent then got `verify.sh` running end to end with preloaded images (commit `1ee6988`) and drafted `FINDINGS.md`, and was stopped before its final run (WIP commit `740f8bc`). All on branch `task/006-engine-spike-two-projects`, worktree `.worktrees/006-engine-spike-two-projects`. No cluster is running. To resume: run `bash spikes/engine/verify.sh` once, finish `FINDINGS.md`, then review, record, merge.
2. Write 007 (supabase-js and the 0.8.3 to 0.8.4 upgrade).

## Things to know

- Talk to Marco in Italian. The repository is in English.
- Marco wants the loop driven without stopping, except for big problems or decisions that are his (license, remote, go or stop on a spike).
- No remote exists. Do not push anywhere without asking.
- This machine has Docker volumes from Marco's other projects (`supabase_edge_runtime_notes`). Never remove what our scripts did not create.
- `link` probes `https://<ref>.<project_host>` on 443; on this machine 443 is bound only on the Tailscale address, so the probes fail and `link` still exits 0.

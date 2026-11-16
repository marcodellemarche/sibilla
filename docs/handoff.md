# Handoff

Written 2026-11-16, second session.

## What happened

- Task 001 (spike 1, part 1) ran with `model-b`, one review round, merged to `main`. The unmodified CLI 3.2.0 works against our stub through a YAML profile with a plain `http://` API URL: `projects list` and `link` pass. Details and the leads that were wrong are in `spikes/cli-profile/FINDINGS.md`.
- Brief 002 (`db push` against a stock Postgres, with a relay on 5432 that logs TLS and server name) written and started with `model-b-pro`, worktree `.worktrees/002-cli-spike-db-push`.

## Do next

1. When 002 finishes: rerun its verification commands, review, record it in the comparison table in `status.md`, merge, move the brief to `tasks/done/`.
2. Write 003 from 002's findings (routing two projects on one 5432).

## Things to know

- Talk to Marco in Italian. The repository is in English.
- Marco wants the loop driven without stopping, except for big problems or decisions that are his (license, remote, go or stop on a spike).
- No remote exists. Do not push anywhere without asking.
- `link` probes `https://<ref>.<project_host>` on 443; on this machine 443 is bound only on the Tailscale address, so the probes fail and `link` still exits 0.

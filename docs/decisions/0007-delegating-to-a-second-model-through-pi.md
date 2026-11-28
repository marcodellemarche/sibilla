# 0007: Delegate implementation to a second model through pi

Date: 2026-11-16. Status: accepted.

## Decision

Implementation tasks run in the `pi` coding agent in print mode, one git worktree and one branch per task:

```sh
git worktree add .worktrees/NNN-slug -b task/NNN-slug
cd .worktrees/NNN-slug
timeout 45m pi -p --model <model> --session-id task-NNN \
  @docs/tasks/NNN-slug.md \
  "Implement this brief. Run its verification commands and stop when they pass."
```

A review round reuses the same `--session-id` and attaches the findings file. Tested with pi 1.5.2: the session id is created on first use and remembered on the next call.

## Details

- Text mode, not JSON: in JSON mode a failed run still exits 0.
- pi has no run-level timeout, hence `timeout`.
- pi runs commands without asking and as the local user. The worktree keeps it off the main checkout; a container is the next step if that proves too loose.
- The model is a second model served through pi, chosen per task.

## Consequences

The planner reruns every verification command after each round. The implementer's report is never the evidence.

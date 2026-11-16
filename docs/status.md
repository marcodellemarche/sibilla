# Status

Last updated: 2026-11-16.

## Where we are

Phase 0 (re-analysis) is done and approved. Phase 1 (repository and plan) is done. Spike 1 is in progress: part 1 (`projects list`, `link`) passed, part 2 (`db push`) is running.

| Item | State |
|---|---|
| Phase 0 re-analysis | done |
| Repository, docs, decisions 0001 to 0007 | done |
| Spike 1, part 1: profile, `projects list`, `link` | done, passed, see `spikes/cli-profile/FINDINGS.md` |
| Spike 1, part 2: `db push` against a real Postgres | running, brief `tasks/002-cli-spike-db-push.md` |
| Spike 2: engine | not started |
| Spike 3: Studio per project | not started |
| Test harness | not started |

## Next

1. Verify and review task 002 (`model-b-pro`).
2. Task 003: two projects on one 5432, routed by server name, if 002 shows the CLI sends one. Then `secrets set`, `gen types`, `functions deploy`.
3. Decide go or stop on spike 1 with Marco.

## Open questions

| Question | Who decides | Current lean |
|---|---|---|
| Engine: k3s with the community operator, or Docker Compose plus a daemon | planner, after spike 2 | undecided |
| License | Marco | Apache-2.0, same as most of upstream |
| Language of the platform API | planner | Go; the spike stub is in Go to try it |
| How to route Postgres port 5432 per project on one IP address | planner, in spike 1 | TLS server name routing, to be tested |
| Remote repository and visibility | Marco | none yet, local only |

## Implementer comparison

Default is `model-b`; some tasks go to `model-b-pro`. One row per task.

| Task | Model | Review rounds | Checks green on first run | Wall time | Notes |
|---|---|---|---|---|---|
| 001 | `model-b` | 1 | yes | 35 min + 3 min | Solid first pass, added an strace check nobody asked for (useful). Review found 6 small points: a hard strace dependency, two criteria that could not fail, a port clash with `supabase start`. All fixed in one round. |

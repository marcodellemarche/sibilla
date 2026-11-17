# Status

Last updated: 2026-11-16.

## Where we are

Phase 0 (re-analysis) is done and approved. Phase 1 (repository and plan) is done. Spike 1 is in progress: parts 1 (`projects list`, `link`) and 2 (`db push`) passed, part 3 (routing 5432 by server name) is running.

| Item | State |
|---|---|
| Phase 0 re-analysis | done |
| Repository, docs, decisions 0001 to 0007 | done |
| Spike 1, part 1: profile, `projects list`, `link` | done, passed, see `spikes/cli-profile/FINDINGS.md` |
| Spike 1, part 2: `db push` against a real Postgres | done, passed, the CLI sends `db.<ref>.<host>` as server name when Postgres offers TLS |
| Spike 1, part 3: two projects on one 5432 | running, brief `tasks/003-cli-spike-route-5432.md` |
| Spike 2: engine | not started |
| Spike 3: Studio per project | not started |
| Test harness | not started |

## Next

1. Verify and review task 003.
2. Then the rest of spike 1: `secrets set`, `gen types`, `functions deploy`.
3. Decide go or stop on spike 1 with Marco.

## Open questions

| Question | Who decides | Current lean |
|---|---|---|
| Engine: k3s with the community operator, or Docker Compose plus a daemon | planner, after spike 2 | undecided |
| License | Marco | Apache-2.0, same as most of upstream |
| Language of the platform API | planner | Go; the spike stub is in Go to try it |
| How to route Postgres port 5432 per project on one IP address | planner, in spike 1 | TLS server name routing: the CLI sends the name (task 002), a router is being tested (task 003) |
| Remote repository and visibility | Marco | none yet, local only |

## Implementer comparison

Default is `model-b`; some tasks go to `model-b-pro`. One row per task.

| Task | Model | Review rounds | Checks green on first run | Wall time | Notes |
|---|---|---|---|---|---|
| 001 | `model-b` | 1 | yes | 35 min + 3 min | Solid first pass, added an strace check nobody asked for (useful). Review found 6 small points: a hard strace dependency, two criteria that could not fail, a port clash with `supabase start`. All fixed in one round. |
| 002 | `model-b-pro` | 2 | yes | 40 min + 17 min + 2 min | One more attempt was lost to a network outage (45 min timeout, no changes) and rerun. First pass answered everything except the main question: Postgres refused TLS so no server name was seen, and the relay would have deadlocked on the TLS path. Also flagged that our research had the wrong Postgres pin. |

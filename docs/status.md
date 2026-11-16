# Status

Last updated: 2026-11-16.

## Where we are

Phase 0 (re-analysis) is done and approved. Phase 1 (repository and plan) is done. Next is spike 1.

| Item | State |
|---|---|
| Phase 0 re-analysis | done |
| Repository, docs, decisions 0001 to 0007 | done |
| Spike 1: CLI against our API | next, brief `tasks/001-cli-spike-stub-api.md` written, not started |
| Spike 2: engine | not started |
| Spike 3: Studio per project | not started |
| Test harness | not started |

## Next

1. Run task 001 with Model B (see `decisions/0007-delegating-to-model-b-through-pi.md`), verify, review.
2. Write the following spike 1 tasks from its findings: `db push` against a real Postgres including routing of `db.<ref>.<host>:5432`, then `secrets set`, `gen types`, `functions deploy`.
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

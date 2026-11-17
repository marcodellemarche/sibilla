# Status

Last updated: 2026-11-16.

## Where we are

Phase 0 (re-analysis) is done and approved. Phase 1 (repository and plan) is done. Spike 1 passed and Marco gave the go on 2026-11-17 (summary in `research/spike-1-cli.md`). Spike 2 (engine) is done, summary in `research/spike-2-engine.md`. Marco chose k3s with the community operator (decision 0008). Images can be pinned per project, so tenants can be upgraded one at a time. Spike 3 (Studio) is running.

| Item | State |
|---|---|
| Phase 0 re-analysis | done |
| Repository, docs, decisions 0001 to 0007 | done |
| Spike 1, part 1: profile, `projects list`, `link` | done, passed, see `spikes/cli-profile/FINDINGS.md` |
| Spike 1, part 2: `db push` against a real Postgres | done, passed, the CLI sends `db.<ref>.<host>` as server name when Postgres offers TLS |
| Spike 1, part 3: two projects on one 5432 | done, passed: a router reads the server name and passes TLS through to each project's Postgres |
| Spike 1, part 4: `secrets`, `gen types`, tenant probes on 443 | done, passed: the CLI trusts our certificate through `NODE_EXTRA_CA_CERTS` (or `SSL_CERT_FILE`) |
| Spike 1, part 5: `functions deploy` in both modes | done, passed: one stock Edge Runtime per project serves both upload shapes |
| Spike 1 go or stop | go, 2026-11-17 |
| Spike 2, part 1: two projects on k3d with the community operator | running, brief `tasks/006-engine-spike-two-projects.md` |
| Spike 2, part 3: images pinned per project, one project upgraded at a time | done, passed: the `pod` overlay pins images per project and survives reconciles; upgrading one project left the other's pods untouched |
| Spike 3: stock Studio per project behind the console | running, brief `tasks/009-studio-spike-behind-console.md` |
| Test harness | not started |

## Next

1. Verify and review task 009 (spike 3).
2. Then the test harness (`roadmap.md`).

## Open questions

| Question | Who decides | Current lean |
|---|---|---|
| License | Marco | Apache-2.0, same as most of upstream |
| Language of the platform API | planner | Go; the spike stub is in Go to try it |
| Edge Runtime version: follow the CLI's bundler tag or the self-hosted stack's | planner, before milestone 2 | undecided; they differ today (`v1.79.1` and `v1.77.9`) |
| Remote repository and visibility | Marco | none yet, local only |

## Implementer comparison

Default is `model-b`; some tasks go to `model-b-pro`. One row per task.

| Task | Model | Review rounds | Checks green on first run | Wall time | Notes |
|---|---|---|---|---|---|
| 001 | `model-b` | 1 | yes | 35 min + 3 min | Solid first pass, added an strace check nobody asked for (useful). Review found 6 small points: a hard strace dependency, two criteria that could not fail, a port clash with `supabase start`. All fixed in one round. |
| 002 | `model-b-pro` | 2 | yes | 40 min + 17 min + 2 min | One more attempt was lost to a network outage (45 min timeout, no changes) and rerun. First pass answered everything except the main question: Postgres refused TLS so no server name was seen, and the relay would have deadlocked on the TLS path. Also flagged that our research had the wrong Postgres pin. |
| 003 | `model-b` | 1 | yes | 5 min + 2 min | Fast and correct on the hard part (protocol details, found and fixed two real bugs on its own). Review asked only for a pre-handshake timeout, case-insensitive names and a clearer refusal message. |
| 004 | `model-b-pro` | 1 | yes | 27 min + 4 min | Good result, but the final message was empty and a few FINDINGS claims came from reading, not running (one was wrong). Review also caught a readiness race in the scripts since task 002 that made `verify-db.sh` fail about half the time. |
| 005 | `model-b` | 1 | yes | 29 min + 17 min | Strong pass. The one wrong conclusion (one runtime per function) came from not checking how upstream runs functions; the review pointed at upstream and Model B proved one runtime per project. Also fixed a path traversal in the stub's upload handling and a cleanup bug nobody asked about. |
| 007 | `model-b` | 1 | no | 90 min (timed out after committing) + 43 min | Committed before the timeout this time. First version had a check that could not fail and a port-forward bug that looked like data loss; both fixed in one round. Planner corrected one untested claim in FINDINGS. |
| 008 | `model-b-pro` | 1 | yes | 58 min + 13 min | Good analysis of the operator code. One check could not fail (a jsonpath that never iterated pods), fixed in one round. |

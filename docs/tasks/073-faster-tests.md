# 073: Faster and cheaper verification

## Goal

CI costs a few minutes per push instead of an hour, and the full e2e suite is clearly shorter, with the same coverage of what matters.

## Context

- The investigation of 2026-11-30 measured the cost: 58 CI runs in two days took about 1,970 run-minutes; every push to `main` runs the whole `make e2e` (41 to 56 minutes) with no cancellation of older runs and no filter for docs-only commits; about 16 full project stacks are created per e2e run; fixed waits cost minutes (300 `pg_sleep(1)` writes in a backup test, a 2-minute fetch timeout, real 30 s console polls). Its findings go in `docs/research/test-suite-speed.md` (part of this task).
- How verification works today: `docs/testing.md`, the `Makefile`, `scripts/`, the e2e runner and files, `.github/workflows/`.

## Scope

1. **CI triggers.** On every push and pull request: only `check`, with `paths-ignore` for `docs/**`, `**.md` and `spikes/**`, and a `concurrency` group per ref with `cancel-in-progress`. `e2e`: nightly (skipped when `main` has no commit since the last green nightly), `workflow_dispatch` and tags. Timeout 75 minutes until the suite is shorter.
2. **Backup files.** `backups` and `backup-key` share one source project and one first base backup; WAL segments forced with `pg_switch_wal()` instead of timed writes; a short fetch timeout for the corrupted-object restore.
3. **One console project creation** instead of four: one file keeps create and delete, the others use the suite's project.
4. **One site-only project** carried through add and remove backend by the CLI, then the API, then the console; `no-backend` keeps the restore.
5. **A fake clock** (Playwright `page.clock`, or a poll interval the test environment sets) for the 30 s console polls.
6. **Console tests that already mock the API** move to `demo-test` or vitest, so they run without a cluster; screenshot tests at both widths and schemes only in `demo-test`. If `demo-test` then fits in a few minutes, it joins `make check` or the `check` job.
7. **env-up.** Image import in the background while the rest proceeds; a Go build cache on CI; no rebuild of an image whose content tag did not change.
8. **`make e2e-core`:** the files that use only the shared project, as the local gate before a merge.
9. **API refusals as Go tests** against `internal/pgtest` where the e2e only checks a refusal (another organization's 404, bad archives, unknown key ids, the password lock), removing the e2e duplicates.
10. **The install check "a server without room for the images is refused"** no longer depends on the free disk of the host that runs it.
11. **Docs:** `docs/research/test-suite-speed.md` with the measurements and the plan; `docs/testing.md` describes what runs where and when.

## Out of scope

- Running the suite in parallel lanes (a later task, after this one is measured).
- `upgrade-test`, `box-e2e`, `vm-e2e` content. Product code, except what a test needs to be faster (for example a poll interval read from the environment).
- Task 072 runs in parallel on `task/072-apps-platform` and adds an `apps` e2e file: do not touch it; expect a small merge in the e2e runner.

## Acceptance criteria

- [ ] The workflow files do what scope item 1 says.
- [ ] No test that checked a behaviour is gone without that behaviour being checked elsewhere (list each removed or moved test and where its check lives now, in the report).
- [ ] `make check` passes.

## Verification

Run only `make check` (and `make demo-test` if you changed it). Do not run `make e2e`, `make env-up` or the box and VM suites: the planner runs the full suite once after merging, and fixes forward. Work on the branch `task/073-faster-tests`, small commits, plain imperative subjects, no trailers.

## Report

What changed per item, the estimated time saved per item, the list of removed, merged or moved tests with where each check lives now, and what could not be verified without running the suite.

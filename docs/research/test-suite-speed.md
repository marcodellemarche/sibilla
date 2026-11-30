# Where verification time goes

Measured on 2026-11-30 on the amd64 development machine and from the GitHub Actions history (`gh run list`, `gh run view`). What is measured says so; the rest is an estimate and says so too. Task 073 acts on it.

## CI before task 073

- 58 runs between 2026-11-28 and 2026-11-29 took about 1,972 run-minutes: 13 green, 38 failed, 7 cancelled.
- Every push to `main` ran the whole `make e2e`, with no concurrency group: four pushes between 23:05 and 23:08 on 11-28 each ran about 52 minutes.
- Green e2e jobs took 41 to 56 minutes against `timeout-minutes: 60`; 7 were cancelled by it.
- Of 39 e2e jobs that did not pass, 30 failed in `make e2e`, mostly one assertion, and the next pushes failed the same way.
- 387 of 710 non-merge commits since 2026-11-17 touch only `docs/`, `*.md` or `spikes/`.

## env-up

| | runner (one run) | this machine (three runs) |
|---|---|---|
| `k3d image import` | 138 s | 95 s, 196 s, 387 s (the last while `upgrade-test` ran) |
| `sibilla-api` image build | 89 s (no Go build cache) | 14 to 17 s |
| `sibilla-console` image build | 36 s | 3 to 10 s |
| job start to first test | about 13 minutes | |

A rebuild of an unchanged `sibilla-api` image is already a hit of Docker's layer cache: 0.83 s, after 66.7 s for the first build of a new worktree. Skipping it by a content tag would save nothing locally, and a runner starts with no image to skip. The Go build cache that the Dockerfiles mount stays on the runner that made it; keeping it between runs needs a third-party action, which task 073 left out.

The preloaded images are about 5.4 GB uncompressed (studio 1.33 GB, postgres 1.24 GB, storage-api 0.9 GB). Each one lives twice, in the host's Docker and in the node's containerd after a tar import, which is most of the ~19 GB on disk (estimate).

## The suite

The cold run of 2026-11-29: 3,758 s in all, 49.7 minutes of tests, 200 tests in 32 files.

| File | Seconds |
|---|---|
| backups | 720 |
| backup-key | 451 |
| no-backend | 321 |
| console-no-backend | 196 |
| console-studio | 189 |
| console-exit | 151 |
| domains | 130 |
| console-app | 129 |
| sibilla | 117 |
| console | 111 |
| functions | 102 |
| realtime | 81 |
| the other 20 files | 1 to 75 each, about 280 in all |

About 16 full project stacks come up per run: the suite's project, one each in `console`, `console-app`, `console-studio`, `console-exit` (and one deleted while it comes up), `sibilla` (a backend added), `domains`, three in `no-backend`, one in `console-no-backend`, two each in `backups` and `backup-key`. The tests a bring-up dominates add up to about 21 minutes.

Fixed waits:

- the S3-away backup test wrote 300 rows with `pg_sleep(1)` between them: 256 s;
- the corrupted-object restore waited out `--fetch-timeout 2m`: 145 s;
- five console tests waited for the real 30 s poll: about 150 s.

## make check

17.8 s on a warm cache, `go test -count=1 ./...` alone 38 s, about 1 to 2 minutes on a runner. The install check "a server without room for the images is refused" passed or failed with the free disk of the machine that ran it.

## The plan

1. `check` on every push and pull request, with docs ignored and older runs of a ref cancelled; `e2e` nightly when `main` moved, by hand and on tags. Most of the minutes.
2. The backup files share a project and its first base backup, force WAL segments with `pg_switch_wal()`, and the corrupted-object restore gets a short fetch timeout. About 9 minutes.
3. One project created through the console instead of four. About 5 minutes.
4. One site-only project carried through adding and removing a backend. About 3 minutes.
5. A fake clock for the console's 30 s polls. About 2.5 minutes.
6. Console tests that already mock the API, and the screenshots at both widths and schemes, against the demo instead of the cluster.
7. env-up: the image import overlapped with the rest, a Go build cache on CI, no rebuild of an unchanged image. 3 to 6 minutes on a runner.
8. `make e2e-core`, the files on the shared project only, as the local gate.
9. API refusals as Go tests against `internal/pgtest`.
10. The disk check of the install made independent of the host.

Estimated monthly cost after: `check` about 13 non-docs pushes a day at 2 minutes, about 800 minutes; nightly e2e at about 30 minutes, about 900. Before: about 30,000 (two days extrapolated).

Not verified here: the size of the private-repository runners (2 CPUs and 7 GB according to GitHub's documentation as remembered) and the account's monthly allowance.

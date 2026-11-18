# 010: `make check` and the first Go skeleton

## Goal

`make check` exists at the repository root and is the one fast command that says whether the code is fine: format, lint, static analysis, unit tests. It runs every check, reports every failure with the file and the tool that found it, and exits non-zero if any failed. A self-test proves that deliberately broken changes fail it with output that names the cause.

## Context

- Read `AGENTS.md`, `docs/testing.md` and `docs/decisions/0009-platform-api-in-go.md`.
- There is no product code yet. Everything under `spikes/` is throwaway, has its own Go modules, and is not checked by `make check`.
- Installed on this machine: Go 1.27.3, Node 24, GNU Make 4.4.1, Docker, curl. Not installed: shellcheck, golangci-lint. Do not install anything system-wide; tools the checks need are pinned and fetched into a gitignored cache in the repo.
- The roadmap's exit criterion for the harness: a deliberately broken change fails `make check` with output that names the cause.

## Scope

1. A Go module at the root: `go.mod` with `module sibilla` and `go 1.27`.
2. `cmd/sibilla-api/`: a minimal server, standard library only. `GET /healthz` answers `200` with body `ok`; any other path `404`. The listen address comes from a `-addr` flag (default `127.0.0.1:8080`). One unit test for the handler with `net/http/httptest`. Nothing more: no Management API routes yet.
3. `Makefile` with a `check` target (the default target) that runs the steps in the table below, in order, and keeps going after a failure. Each step prints a header line naming it. At the end, one summary line per step (`PASS gofmt`, `FAIL go vet`, ...), then exit non-zero if any step failed. A failing step shows the tool's own output (file, line, message), not just an exit code.
4. `scripts/check-selftest.sh` and a `check-selftest` target: copies the tracked files into a temporary directory, checks that `make check` passes on the unchanged copy, then for each break in the second table applies it to a fresh copy, runs `make check`, and asserts that the exit code is non-zero, that the summary marks the expected step `FAIL`, and that the output names the broken file. One `PASS` or `FAIL` line per case; exits non-zero if any case failed. Removes the temporary directories on exit, also on failure.

| Step | What it runs |
|---|---|
| `gofmt` | lists unformatted Go files in the root module, not under `spikes/` or `.worktrees/` |
| `go vet` | `go vet ./...` |
| `staticcheck` | `staticcheck ./...`, pinned to an exact release (newest that supports Go 1.27 and is at least two weeks old), run with `go run honnef.co/go/tools/cmd/staticcheck@<version>` or built into the cache |
| `shellcheck` | every tracked `*.sh` outside `spikes/`, with a pinned release downloaded into the cache and its SHA-256 checked against a value written in the repo |
| `go test` | `go test ./...` |

| Break applied by the self-test | Expected `FAIL` step |
|---|---|
| a Go file with wrong formatting | `gofmt` |
| a `fmt.Printf` with a wrong verb for its argument | `go vet` |
| something staticcheck reports and go vet does not, for example an unused unexported function | `staticcheck` |
| a unit test that fails | `go test` |
| a shell script with an unquoted variable that shellcheck flags | `shellcheck` |
| a Go file that does not compile | at least `go vet`, naming the file |

5. The cache directory (for example `.cache/`) is gitignored.
6. Update `docs/testing.md`: the "Today" section describes `make check`, what each step does, how to add a step, and `make check-selftest`. Keep the "Planned" rows that are still planned.

## Out of scope

- Anything under `spikes/`, and the spikes' own checks.
- TypeScript, Node, the end-to-end suite, the local cluster, CI. Later briefs add them to `make check`.
- golangci-lint or any other linter beyond the four tools above.
- Real API routes, configuration files, a database.

## Acceptance criteria

- [ ] `make check` passes on a clean checkout of the branch and prints one `PASS` line per step.
- [ ] `make check` runs a second time without network access to the tool downloads (the cache is reused).
- [ ] `make check-selftest` passes and prints one `PASS` line per break above, plus one for the clean copy.
- [ ] Each break's `FAIL` output, as shown by the self-test, contains the broken file's path and the tool's message. The self-test prints that output on a failing case.
- [ ] `go run ./cmd/sibilla-api -addr 127.0.0.1:18081 &` then `curl -s 127.0.0.1:18081/healthz` prints `ok`.
- [ ] The pinned versions and the shellcheck checksum are written once, at the top of the Makefile or in one script, not repeated.
- [ ] Nothing downloaded or built is committed; `git status --porcelain` is empty after both targets ran.
- [ ] `docs/testing.md` updated as in scope item 6.

## Verification

```sh
make check
make check-selftest
go run ./cmd/sibilla-api -addr 127.0.0.1:18081 & sleep 3; curl -s 127.0.0.1:18081/healthz; kill %1
git status --porcelain
```

## Report

In your final message: the output of `make check` and `make check-selftest`, the versions you pinned and why, and anything surprising. Commit your work on the current branch with a short English subject. Do not push.

# Testing

How to verify anything. This file grows with the harness; today it only describes what exists.

## Today

`make check` is the one fast command that says whether the code is fine. It runs every step, even when an earlier one fails, prints a header and the tool's own output for each, then one `PASS` or `FAIL` line per step, and exits non-zero if any step failed.

| Step | What it runs | Covers |
|---|---|---|
| `gofmt` | `gofmt -l` on the Go files of the root module | formatting |
| `go vet` | `go vet ./...` | suspicious constructs, including code that does not compile |
| `staticcheck` | `staticcheck ./...`, pinned | static analysis `go vet` does not do |
| `shellcheck` | every tracked `*.sh` outside `spikes/`, pinned | shell scripts |
| `go test` | `go test ./...` | unit tests |

`spikes/` and `.worktrees/` are not checked: the spikes are throwaway and have their own modules.

The pinned versions are `SHELLCHECK_VERSION`, `SHELLCHECK_SHA256` and `STATICCHECK_VERSION` at the top of the `Makefile`, and nowhere else. They live in `.cache/`, which is gitignored: the first `make check` fetches staticcheck through the Go module proxy and the shellcheck release from GitHub, verifies its SHA-256, and every run after that reuses the cache without network access.

To add a step, add a block to the `check` recipe in the `Makefile`: print a header, run the tool so its own output reaches the terminal, then call `record <step name> <exit code>`. The summary line and the exit code follow from that. A tool that has to be downloaded goes in `.cache/` with its version at the top of the `Makefile`.

`make check-selftest` proves the checks can fail. It copies the repository into a temporary directory, checks that `make check` passes on the unchanged copy, then applies one break at a time to a fresh copy: wrong formatting, a wrong `Printf` verb, an unused function, a failing test, an unquoted variable in a shell script, and a file that does not compile. For each it asserts that `make check` exits non-zero, that the summary marks the expected step `FAIL`, and that the output names the broken file. It prints one `PASS` or `FAIL` line per case, prints the whole `make check` output of a failing case, removes its temporary directories on exit, and exits non-zero if any case failed.

Spikes verify themselves with one script each, `spikes/<name>/verify.sh`, which exits 0 only when every pass criterion holds and prints which criterion failed otherwise. They are not part of `make check`.

## Planned

| Layer | Command | Covers |
|---|---|---|
| Everything fast | `make check` | format, lint, typecheck, unit tests, fast integration tests |
| End to end | `make e2e` | a local environment, a created project, real clients: supabase-js, the `supabase` CLI, a mail catcher for magic links |
| CI | same two commands | nothing CI-only |

## Rules for failure output

- A failing check names what failed and shows the relevant output, not just an exit code.
- A test that needs a service says which one was unreachable.
- No retries that hide a flaky test.

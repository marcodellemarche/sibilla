# 036: The `sibilla` CLI

## Goal

A `sibilla` binary signs in to a platform once and then runs every command of the pinned official CLI against it, unmodified, with nothing else to set up. The install bundle carries it, and the e2e suite runs its backend steps through it.

## Context

Read `docs/decisions/0019-own-cli-not-a-fork.md` (why we wrap and never fork) and, in `docs/design/system.md`, the whole of "The terminal" and "Voice": they are the specification of everything the CLI prints, and `docs/design/terminal-preview.sh` is the reference for how it looks. Where this brief and the design system disagree, stop and say so.

Go, one module at the root (`go.mod`, decision 0009); other servers live in `cmd/`. `golang.org/x/term` is already a dependency; add no other. Every version pin is in `deploy/versions.env`, parsed by `deploy/versions.go`, and tests in `deploy/versions_test.go` keep pins and their copies equal (`MCP_SERVER_VERSION` and `e2e/package.json` is the example to follow).

A platform lives under one domain (`docs/install.md`): the API is `api.<domain>`, the console `console.<domain>`, a project `<ref>.<domain>`, its database `db.<ref>.<domain>:5432`. A port, when there is one, is the same for all of them (the local environment is `https://sibilla.localhost:18443`). So the platform address a person types, `https://<domain>[:port]`, is enough to derive everything; no discovery route is needed.

### What the planner measured on the official CLI 3.2.0 (2026-11-23, linux-arm64)

- The release archives are `https://github.com/supabase/cli/releases/download/v3.2.0/supabase_3.2.0_<os>_<arch>.tar.gz` and hold one file, `supabase`, about 140 MB. SHA-256 of the archives, from the release's `checksums.txt`: linux amd64 `fb88b175a817563505be02c60872060bcb8d5c869a1aa5656eaeb085d4a2f1e4`, linux arm64 `cd9b4b6c5b04c6fb68c8bf6b35a7ed2924b6671cda263613fd8a7273b9fa167b` (downloaded and checked), darwin amd64 `0b02ac63d6400b3f238a442c3d2aa72d2977b3a5dcd3f2e679095a004733102e`, darwin arm64 `c9e27cdaf848f216879df0a354fca96c7e5ac0d1527d934b730ec62ba348b86d`.
- The npm package in `e2e/node_modules` carries the same binary: `e2e/node_modules/@supabase/cli-linux-<arm64|x64>/bin/supabase`.
- `--profile <file>` is accepted before the subcommand. With two `--profile` flags the last one wins, in both spellings (`--profile x`, `--profile=x`), and a flag wins over `SUPABASE_PROFILE`. `SUPABASE_API_URL` does not override the profile. A `.env` or `supabase/.env` with `SUPABASE_PROFILE`, `SUPABASE_ACCESS_TOKEN` or `SUPABASE_API_URL` does not override the flag and the environment.
- `SUPABASE_ACCESS_TOKEN` in the environment is the token; it must look like `sbp_` and 40 hex digits, which our tokens do.
- The first line of `supabase --version` on stdout is the bare version (`3.2.0`); it takes about 0.7 s. Without `SUPABASE_NO_UPDATE_NOTIFIER=1` it also advertises an upgrade, which our users must not be told to make. Telemetry goes off with `SUPABASE_TELEMETRY_DISABLED=1` and `DO_NOT_TRACK=1`.
- `supabase whoami` asks `GET /v1/profile` and fails on our answer. The Management API's schema (`V1ProfileResponse_Output` in `https://api.supabase.com/api/v1-json`) is `{gotrue_id, primary_email, username}`, all required strings; ours is `{id}` (`handleProfile` in `cmd/sibilla-api/mcp.go`).
- A certificate authority the system does not trust works with `NODE_EXTRA_CA_CERTS` (spike 1).
- `projects`, `link`, `login`, `logout`, `whoami` are also official subcommands.

## Scope

1. **`GET /v1/profile`** answers the Management API's shape: `gotrue_id` the user's id, `primary_email` and `username` both the user's email. Nothing else needs `id` today; check, and remove it.

2. **Pins.** `SUPABASE_CLI_VERSION=3.2.0` and the four archive checksums in `deploy/versions.env` (and its parser); a test that `e2e/package.json` pins the same version.

3. **`cmd/sibilla`**, for linux and darwin on amd64 and arm64, `CGO_ENABLED=0`. The terminal part (which stream has color, symbols, the spinner, tables, errors, prompts, the banner) is a package of its own, `internal/terminal`, because the site deploys and later commands reuse it. The version is set at link time and is `dev` otherwise. Commands of our own:

   | Command | What it does |
   |---|---|
   | `sibilla` | the banner and the help on stdout, exit 0; also `help`, `--help`, `-h` (the banner only on a terminal, as the design says) |
   | `sibilla version`, `--version` | its version and the official CLI version it is pinned to |
   | `sibilla login [--address <url>] [--token <t> or --token-stdin] [--ca <file>]` | asks what is missing (only on a terminal), checks the token with `GET /v1/profile`, then writes the configuration and prints the success line with the email |
   | `sibilla logout` | removes the configuration; not signed in is a success that says so |
   | `sibilla whoami` | the email and the platform address, from a live `GET /v1/profile` |
   | `sibilla projects` with no arguments but `--json` | the table of the design system, from `GET /v1/projects`; the status words of the design system's Status table; an unknown status is shown as it came |
   | `sibilla link <name-or-ref>` | finds the project by exact ref, else by exact name, and runs the official `link --project-ref <ref>`, keeping any further arguments. No such project, or two projects with that name: an error, the second listing the refs |

   `login`, `logout`, `whoami`, `projects` and `version` take `--json` and print one JSON document each (`login` and `whoami`: `{"address":...,"email":...}`; `projects`: an array of `{"name","ref","status","url"}` with the same status word as the table; `logout`: `{"signed_in":false}`). An unknown flag or argument to one of our commands is exit code 2.

   The address: a bare domain gets `https://`; `http://` is refused (the token would travel in clear), so is a path, a query, credentials or an empty host; a trailing slash is dropped; the host is lowercased. The client never follows a redirect, has timeouts, and reads a bounded body. A 401 says the token was refused and points at the console's access tokens page; a TLS error from an unknown authority points at `--ca`; an address that does not answer as a platform says so and names the host it asked.

4. **The configuration** lives in `$SIBILLA_CONFIG_DIR`, else `$XDG_CONFIG_HOME/sibilla`, else `~/.config/sibilla`: the platform (`platform.json`: address, email), the official CLI's profile (`profile.yaml`: `name: sibilla`, `api_url`, `dashboard_url`, `project_host` without the port), the token (`token`) and, with `--ca`, a copy of that PEM file (`ca.crt`, refused when it holds no certificate). The directory is 0700 and every file 0600 also when they already exist with wider modes; each file is written to a temporary name and renamed. A failed login changes nothing on disk. A login without `--ca` removes the `ca.crt` of an earlier one. A user's answer is never pasted into the YAML or the JSON unescaped. The token is never printed, logged, or put on a command line.

5. **The pass-through.** Any other first argument (`projects` with arguments and `link` without a project name included) runs the official CLI with every argument as given, after `--profile <config dir>/profile.yaml`, in place of our process (`syscall.Exec`), so streams, signals and the exit code are its own. Its environment is ours with `SUPABASE_ACCESS_TOKEN`, `SUPABASE_TELEMETRY_DISABLED=1`, `DO_NOT_TRACK=1`, `SUPABASE_NO_UPDATE_NOTIFIER=1`, and `NODE_EXTRA_CA_CERTS` set to our `ca.crt` when there is one. Rules:
   - `SUPABASE_ACCESS_TOKEN` and `SUPABASE_PROFILE` of the caller never reach it: a token for one platform must not be sent to another.
   - `--profile` or `--profile=...` anywhere before a `--` is refused with exit code 2 and a hint to run `supabase` itself: the last flag wins, so it would send the platform's token somewhere else.
   - Not signed in: exit code 1 and a hint to run `sibilla login`. Nothing runs, so nothing can fall back to supabase.com. Only when `--help` or `-h` is among the arguments before a `--` does it run signed out, with no profile and no token.
   - A `NODE_EXTRA_CA_CERTS` the caller already has and that is not ours: when we have a `ca.crt`, the child must trust both, so the two files are joined in one private file.

6. **Finding the official CLI.** `SIBILLA_SUPABASE_CLI=<path>` when set: the binary's own `--version` must be the pin, checked on each run, otherwise an error with both versions. Else the copy in the cache (`$XDG_CACHE_HOME`, else `~/.cache`, then `sibilla/supabase-cli/<version>-<os>-<arch>/supabase`). Else it is downloaded once from the release, with a step on stderr, its SHA-256 checked against the pin before anything is unpacked, only the one file taken out, bounded in size, and renamed into place, so an interrupted or wrong download is never run and two first runs at once do not break each other. A platform with no pin, a failed download and a wrong checksum each have an error of their own that names `SIBILLA_SUPABASE_CLI` as the way out. `supabase` from `PATH` is never used.

7. **The bundle.** `make dist` builds `sibilla` for the four platforms into `cli/sibilla-<os>-<arch>`, in `SHA256SUMS`; `docs/install.md` lists them and says how to put one on a laptop and sign in. `install.sh` keeps working and installs nothing new on the server. A `make cli` target builds the host's own into `.cache/bin/sibilla`.

8. **The e2e suite** runs its backend steps through `sibilla`: `run.ts` builds it (`make cli`) and `e2e/src/cli.ts` runs it with `SIBILLA_SUPABASE_CLI` pointing at the npm binary (so nothing is downloaded), signing in per token with `login --address --token-stdin --ca` into a private temporary configuration directory, removed at the end. The tests keep asserting what they assert today. The official CLI alone, with a profile file and `SUPABASE_ACCESS_TOKEN`, must stay proven too: the tests on refused tokens and one `projects list` and `link` in `e2e/test/api.test.ts` run it directly. A new `e2e/test/sibilla.test.ts`:
   - `login` with a wrong token exits 1, writes nothing, and stdout is empty; with the right one `whoami --json` answers the suite's email; the files' modes are 0600 and the directory's 0700.
   - `projects --json` lists the suite's project with its ref, `healthy` and a URL that answers; `projects` piped has no escape sequence.
   - `link <project name>` in a copy of `e2e/supabase` links it (the ref file is written), and an unknown name exits 1.
   - a passed-through command's exit code and stdout are the official CLI's own (one that succeeds, one that fails).
   - `--profile` is refused with 2; signed out, `db push` exits 1 and runs nothing; a caller's `SUPABASE_ACCESS_TOKEN` and `SUPABASE_PROFILE` pointing elsewhere change nothing.
   - `sibilla whoami` and the official `whoami` both succeed (the second proves `/v1/profile`).

9. **Unit tests** in Go for what has branches: the address rules, the color rules (per stream: `NO_COLOR` empty and not, `TERM=dumb`, not a terminal, `--json`), the symbols by locale, the table widths, the errors in both forms, the argument routing (ours, passed through, `--profile` before and after `--`, `--help`), the child's environment, the configuration's modes and atomicity, the download (an `httptest` server: good, wrong checksum, truncated, an archive with another or an oversized file), and the banner's colors equal to `--sib-ridge-green` and `--sib-ridge-blue` in `docs/design/tokens.css`.

10. **Docs.** `docs/spec/cli.md` (commands, configuration, pass-through rules, finding the official CLI, exit codes); `docs/spec/projects.md` or wherever `/v1/profile` is described; `docs/testing.md`; `docs/install.md`. `docs/design/system.md` only where an implementation fact makes a sentence false: say which in the report.

## Out of scope

- `deploy`, `rollback` and anything about sites: the next task. The help does not mention them.
- Several platforms at once (named contexts), a browser login, the system keyring, Windows, shell completion, self-update.
- Revoking the token on `logout`: the person made it in the console, and revokes it there.
- The console's own hints (`--profile sibilla-local`): another task.
- Vendoring the official CLI in the bundle, or changing it in any way.

## Acceptance criteria

- [ ] `make check` and `make check-selftest` pass; the four cross builds compile (`make dist` builds them; if `make dist` is too heavy here, run the four `go build` lines it runs and say so).
- [ ] `make env-up`, then `make e2e` passes with the new tests and every earlier one.
- [ ] From a clean `XDG_CACHE_HOME`, a real download: `sibilla --help` style command `sibilla db --help` fetches the archive, and a second run does not.
- [ ] Deliberate breaks, each reverted: the child keeps the caller's `SUPABASE_ACCESS_TOKEN`; `--profile` is let through; the checksum is not compared; the token file is written 0644. Each fails a named test: say which.
- [ ] `sibilla` run under a pseudo-terminal (`script -qec`) shows the banner, and the login prompts do not echo the token.
- [ ] `make env-down` at the end.

## Verification

```bash
make check
make check-selftest
make env-down; make env-up
make e2e
make env-down
```

This host has 2 cores and 11 GB of memory; `make env-up` takes about 20 minutes. Do the Go part first, with `go test ./...`, and commit it before any cluster. Run the sequence above once, not several times: the planner reruns it from scratch. Never run a global Docker prune; keep at least 5 GB free on `/` and stop if you cannot. Never touch the containers `app-server-1`, `app-postgres-1`, `app-caddy-1` or the GitHub Actions runner. Never print a token in a log or in the report.

If you are blocked (nobody answers questions during this run), stop and write what blocks you in the report.

## Report

What you built and where; which test failed on each deliberate break; what the real download printed and how long it took; the binary's size; any place where the design system could not be followed as written; anything upstream that did not behave as this brief says; what you did not do.

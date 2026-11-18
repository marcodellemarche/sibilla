# Testing

How to verify anything. This file grows with the harness; today it describes `make check` and the local environment.

## Local environment

`scripts/env.sh`, driven through Make targets, brings up everything a project needs on a development machine: a k3d cluster `sibilla-dev`, the pinned community operator, the Mailpit mail catcher, one namespace per project and one host name per project. `deploy/versions.env` holds every pinned version; scripts read it and nothing else.

Prerequisites: Docker, kubectl, helm, curl, awk, jq; `*.sibilla.localhost` resolving to the loopback address (systemd-resolved does this by default); host port 18000 free. k3d is downloaded into `.cache/`, verified by checksum, nothing is installed system-wide. Port 443 is taken on the host, which is why the ingress answers on 18000.

| Target | What it does |
|---|---|
| `make env-up` | Creates the cluster and its components. Idempotent: when everything is healthy it says so and exits 0 without recreating. |
| `make env-status` | One line per component, non-zero when anything is unhealthy. |
| `make env-project-create NAME=<name>` | Installs a project in namespace `<name>`, waits until ready, prints its URL, publishable key and a keys file under `.cache/local-env/`. |
| `make env-project-delete NAME=<name>` | Removes the project, its namespace and its keys file. |
| `make env-smoke` | Creates a project `smoke`, does a full magic-link login through Mailpit against it, deletes it. One `PASS`/`FAIL` line per step. |
| `make env-down` | Deletes the cluster and everything it created, restores the host, removes the cache entries of the environment. |

The host change: the environment raises `fs.inotify.max_user_instances` to 512 through the privileged node container when it is lower (Envoy aborts at the Linux default 128, and the limit is per user on the whole host, not namespaced). It prints `HOST CHANGE`, saves the original value under `.cache/local-env/inotify-original`, and `make env-down` restores it. After `env-down` the value is what it was before, and no container, volume or network named `sibilla-dev` is left.

Projects answer at `http://<name>.sibilla.localhost:18000`; a client on the host uses the publishable key as `apikey`. Mailpit's UI and query API are at `http://mail.sibilla.localhost:18000` (`/api/v1/messages`), and every project's auth sends its mail there with `GOTRUE_MAILER_AUTOCONFIRM=false`, so sign-ups and magic links really produce an email whose links point back at the project URL. The keys file `.cache/local-env/project-<name>.env` holds `PROJECT_URL`, `PUBLISHABLE_KEY`, `SECRET_KEY`, `JWT_SECRET` and `DB_PASSWORD` for tests.

The environment exists for `make e2e` (next) and local development; the ingress is a convenience until the front proxy exists. `env-up` takes about 10 minutes with the images already in the host's Docker, and about a minute more otherwise, most of it image import.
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

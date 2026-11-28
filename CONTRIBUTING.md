# Contributing

Thanks for looking. Sibilla is small and young, so a short issue before a large change saves both of us time.

## Build and test

| Command | What it does | What it needs |
|---|---|---|
| `make check` | Format, vet, staticcheck, shellcheck, the install's preflight tests, Go unit and store tests, the end-to-end suite's type check, the design tokens and the console's build and tests. One `PASS` or `FAIL` line per step. | Go, Node with npm, Docker (the store tests start a Postgres container). The first run needs the network to fetch the pinned tools and the npm dependencies; later runs do not. |
| `make env-up` | The whole platform on your machine in a k3d cluster, at `https://console.sibilla.localhost:18443`. `make env-down` removes it. | Docker, kubectl, helm, curl, jq, openssl, `*.sibilla.localhost` resolving to loopback, and host ports 18443, 18000, 12345, 5432 and 16443 free. About 30 GB of free disk and some minutes. |
| `make e2e` | The end-to-end suite against the local environment: the official CLI, `supabase-js`, Mailpit and the console in a real browser. It runs `env-up` first. | What `env-up` needs. Playwright's Chromium is downloaded into `.cache/` on the first run. |
| `make box-e2e` | The same suite against the real install, on a throwaway server in a container. | Docker with privileged containers, the local environment down, host ports 18443, 18080, 5432 and 6443 free, and a 40 GiB sparse disk file under `.cache/`. |

[docs/testing.md](docs/testing.md) has every target and how to verify anything.

## Shape of a change

- One change is one reviewable thing. Say what it does and why, and how you verified it (the commands and what they printed).
- Never modify an upstream image. Wrap it, configure it, or put a proxy in front of it.
- Pin every upstream version: image tag, CLI version, chart version. No `latest`.
- Never commit secrets. Generated keys and certificates stay out of git.
- Do not use "Supabase" in product names, binaries, packages or domains. It is only used to say what we are compatible with.
- Everything in the repository is in English. Code is written for humans: clear names, small units, comments only for what the code cannot show.
- A change that touches behaviour comes with a test that fails without it.

Decisions live in [docs/decisions/](docs/decisions/), one per file. A change that goes against one should say so and propose a new decision.

## Reporting a bug

Open an issue with the Sibilla version (`sibilla --version`, or the bundle name), the server's OS and architecture, what you ran, what you expected and what happened, with the exact error. Logs help: `sudo k3s kubectl logs -n sibilla-system deploy/sibilla-api` on the server.

## Security issues

Do not open a public issue. See [SECURITY.md](SECURITY.md).

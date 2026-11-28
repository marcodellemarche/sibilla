# 052: Deploy a site from GitHub Actions

## Goal

An app's repository deploys its built site to its Sibilla project on every push, with a few lines in a workflow:

```yaml
- uses: <owner>/sibilla/actions/deploy@v1
  with:
    address: https://sibilla.example.com
    token: ${{ secrets.SIBILLA_TOKEN }}
    project: my-app
    dir: dist
```

## Context

- `sibilla deploy <dir> --project <p>` already does the deploy and prints where it is live, with `--json` for a script (`docs/spec/cli.md`, `cmd/sibilla`). `sibilla login --token-stdin` signs in without a prompt. A token comes from the console's access-token page.
- Today the `sibilla` binaries exist only inside the install bundle (`cli/sibilla-<os>-<arch>`, in `SHA256SUMS`). A runner needs to download one. The platform serves them itself: the console (or the API) answers `GET /cli/sibilla-<os>-<arch>` and `GET /cli/SHA256SUMS` with the binaries of the version it runs, without a token, so the CLI always matches the server. Decide which host serves them and say why; the image that serves them must carry the binaries, which today only the bundle does.
- The action lives in this repository as a composite action under `actions/deploy/` (no JavaScript build, no container). It downloads the CLI for the runner's OS and architecture from `<address>/cli/`, checks it against `SHA256SUMS`, signs in with the token from stdin (never on a command line, never in a log), runs `sibilla deploy --json`, and sets an output with the live URL and the deploy number. A platform with a certificate from an authority the runner does not trust takes an optional `ca` input (PEM text), passed as `--ca`.
- The repository is private today. Whether a private action can be used by another private repository of the same personal account, and how (a setting of the repository that holds it), is something to find in GitHub's documentation, link, and write in the docs; do not change any repository setting.
- The local environment answers on `https://*.sibilla.localhost:18443` with its own CA in `.cache/local-env/ca.crt`.

## Scope

1. The `/cli/` route with the binaries and checksums of the running version, and the image change that carries them; `docs/spec/` says what it answers.
2. `actions/deploy/action.yml` and the script it runs (shell, `shellcheck` clean), with inputs `address`, `token`, `project`, `dir`, optional `ca`, and outputs `url` and `number`.
3. A test that runs the action's script against the local environment, the way a runner would (download, check, login, deploy, outputs), including a refused download when a checksum does not match and a wrong token that fails with the platform's message and without printing the token.
4. `docs/install.md` or a new `docs/github-actions.md`: a complete workflow for a Vite app (build, then deploy), where the token goes, the private-repository question answered with a link.

## Out of scope

Builds on the platform, previews per pull request, webhooks, publishing the action to the Marketplace, making the repository public, any change to repository settings on GitHub, a release process.

## Acceptance criteria

- [ ] The test of point 3 passes in `make e2e`.
- [ ] The downloaded CLI's version is the server's.
- [ ] The token never appears in the action's output, also on a failure (the test checks).
- [ ] `make check` passes, `shellcheck` clean.

## Verification

```sh
make check
make e2e
```

From scratch (`make env-down` first). The local environment is one on this machine and another agent may need it: run every command that starts it inside `flock /home/dev/sibilla/.cache/env.lock <command>`, and nothing that starts it outside that lock. Run anything that starts Chromium with `env -u LD_LIBRARY_PATH`. Before every build `df -BG /` must show at least 30 GB free; below 15 GB stop and say so. Never prune Docker; containers not made by your scripts are not yours.

## Report

What was built, which host serves `/cli/` and why, the answer about private actions with its link, the result line of each verification command, and what you did not do.

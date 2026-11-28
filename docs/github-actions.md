# Deploy from GitHub Actions

A repository deploys its built site to its Sibilla project on every push, with a few lines in a workflow. The action is in this repository, `actions/deploy/`, as a composite action: no JavaScript build, no container.

## The workflow

For a Vite application, the whole file:

```yaml
name: Deploy

on:
  push:
    branches: [main]

jobs:
  deploy:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4

      - uses: actions/setup-node@v4
        with:
          node-version: 24
          cache: npm

      - run: npm ci
      - run: npm run build

      - uses: marcodellemarche/sibilla/actions/deploy@v1
        with:
          address: https://sibilla.example.com
          token: ${{ secrets.SIBILLA_TOKEN }}
          project: my-app
          dir: dist
```

The last step prints where the deploy is live and sets two outputs a later step can read:

```yaml
      - uses: marcodellemarche/sibilla/actions/deploy@v1
        id: deploy
        with:
          address: https://sibilla.example.com
          token: ${{ secrets.SIBILLA_TOKEN }}
          project: my-app
          dir: dist

      - run: echo "deploy ${{ steps.deploy.outputs.number }} is live at ${{ steps.deploy.outputs.url }}"
```

## The token

The token is an access token of the platform, made on the console's access-token page (`https://console.<domain>/access-tokens`). Put it in the repository's secrets as `SIBILLA_TOKEN` (Settings, Secrets and variables, Actions, New repository secret), and pass it as `token: ${{ secrets.SIBILLA_TOKEN }}`.

The action receives it as an environment variable and pipes it into `sibilla login --token-stdin`, so it is on no command line: a command line is in the runner's log. It is not in a file the job leaves behind either, and it is removed from the environment once the sign-in is done. A run that fails prints the platform's own message and never the token.

A token is per user, not per project, and it can reach every project that user is a member of. One token for the CI of an organization's repositories is therefore enough, and a token whose owner leaves the organization stops working: `sibilla logout` does not revoke it, the console's access-token page does.

## The inputs and the outputs

| Input | Required | What it is |
|---|---|---|
| `address` | yes | the platform's address, `https://sibilla.example.com`, the same thing `sibilla login --address` takes |
| `token` | yes | an access token, from the console's access-token page; keep it in a secret |
| `project` | yes | the project, by name or by ref |
| `dir` | yes | the built folder to deploy, the one that holds `index.html` |
| `ca` | no | the certificate authority that signs the platform's certificate, in PEM, when the runner does not trust it |

| Output | What it is |
|---|---|
| `url` | the address the deploy is live at |
| `number` | the deploy's number, which `sibilla rollback` takes |

`ca` is for a platform whose certificate comes from an authority the runner does not know, such as a test install with a certificate of its own. The PEM text goes in a secret and the workflow passes it whole:

```yaml
      - uses: marcodellemarche/sibilla/actions/deploy@v1
        with:
          address: https://sibilla.test.example.com
          token: ${{ secrets.SIBILLA_TOKEN }}
          project: my-app
          dir: dist
          ca: ${{ secrets.SIBILLA_CA }}
```

## Which host serves the CLI, and why

A runner needs a `sibilla` binary, and it has to be the one of the platform it deploys to: a CLI of another version would deploy to a platform that may not have the routes it calls. The platform serves its own, on the console:

```
https://console.<domain>/cli/SHA256SUMS
https://console.<domain>/cli/sibilla-linux-amd64
https://console.<domain>/cli/sibilla-linux-arm64
https://console.<domain>/cli/sibilla-darwin-amd64
https://console.<domain>/cli/sibilla-darwin-arm64
```

No session and no token: a runner that deploys has neither, and a published binary is not a secret.

The console and not the API, because the API's image is also the sites server and the sidecar in every project's pod, so every copy of it would carry four binaries it never serves. The console's image runs once per install. The files are in it at `/cli`, built by `deploy/console/Dockerfile` from the same sources and with the same version string as `make dist`'s bundle, and `SIBILLA_CLI_DIR` says where they are. `docs/spec/console.md` has the route's contract.

The action downloads the binary for the runner's machine, checks it against the platform's `SHA256SUMS`, refuses a binary that does not match, and asks the binary its version: a platform whose checksums, its own `X-Sibilla-Version` header and the binary's `sibilla version` do not all agree stops the run instead of deploying a CLI of an unknown version. Nothing else is downloaded: `deploy` is one of our own commands, so the 141 MB official Supabase CLI is not fetched.

## Using a private action from another private repository

This repository is private today. A private repository's actions are **not** reachable from another repository until the repository that holds them allows it: by default the access setting is **Not accessible**.

For a personal account, GitHub's answer is the setting **Accessible from repositories owned by 'USERNAME' user** under Settings, Actions, General, Access of the repository that holds the action (`marcodellemarche/sibilla`). Workflows in other repositories of the same user can then use `marcodellemarche/sibilla/actions/deploy@v1`, and only from private repositories. The same page documents it:

- [Sharing actions and workflows from your private repository](https://docs.github.com/en/actions/how-tos/reuse-automations/share-across-private-repositories)
- [Managing GitHub Actions settings for a repository](https://docs.github.com/en/repositories/managing-your-repositorys-settings-and-features/enabling-features-for-your-repository/managing-github-actions-settings-for-a-repository), section "Allowing access to components in a private repository"

Two consequences GitHub states on that page, worth knowing before turning it on: an outside collaborator of the other repository can indirectly reach this one, and can read the logs of the runs that use the action; and the runner gets a scoped installation token with read access to this repository, which expires after an hour.

Nothing in this repository changes that setting. Making the repository public, publishing the action to the Marketplace and releasing a `v1` tag are all out of scope for now, so the `uses:` line above works only once the setting is turned on and a `v1` tag exists: until then, a workflow can name a commit instead, `marcodellemarche/sibilla/actions/deploy@<commit>`.

## What the action does not do

- It does not build anything: the workflow builds the app, the action deploys the folder.
- No preview deploy per pull request, no webhooks, and no deploy of functions or migrations. `sibilla functions deploy` and `sibilla db push` run in a workflow step of their own, after a `sibilla link`.
- It runs on Linux and macOS runners, amd64 and arm64. A Windows runner is refused with a message, since the platform serves no Windows binary.

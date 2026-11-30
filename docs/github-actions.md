# Deploy from GitHub Actions

A repository deploys to its Sibilla project on every push, with a few lines in a workflow: a built folder, or an image the workflow built and pushed (decision 0027). The action is in this repository, `actions/deploy/`, as a composite action: no JavaScript build, no container.

## The workflow for a built folder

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

## The workflow for an image

The action does not build or push images: `docker/build-push-action` does, then the action deploys the image and waits until the app is ready, or fails the job with the platform's reason and the app's last lines. For a Next.js app with `output: "standalone"` in `next.config`, the whole file:

```yaml
name: Deploy

on:
  push:
    branches: [main]
    paths-ignore:
      - "**.md"
      - "docs/**"
  workflow_dispatch:

concurrency:
  group: deploy
  cancel-in-progress: true

permissions:
  contents: read
  packages: write

env:
  IMAGE: ghcr.io/my-org/my-app

jobs:
  deploy:
    # The server is arm64: a native runner builds the image without emulation.
    runs-on: ubuntu-24.04-arm
    timeout-minutes: 20
    steps:
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
        with:
          persist-credentials: false

      - uses: docker/setup-buildx-action@f87e5991a6d7451dcb8d9637bfbc97413f497069 # v4.4.1

      - uses: docker/login-action@8aa5831fb8d48d8f76594c7ddde61ae58019f550 # v4.8.0
        with:
          registry: ghcr.io
          username: ${{ github.actor }}
          password: ${{ secrets.GITHUB_TOKEN }}

      - uses: docker/build-push-action@c3c9e263c25d99ce0380d002d59b67737d91b0dc # v7.4.0
        with:
          context: .
          platforms: linux/arm64
          push: true
          tags: ${{ env.IMAGE }}:${{ github.sha }}
          cache-from: type=gha
          cache-to: type=gha,mode=max

      - uses: marcodellemarche/sibilla/actions/deploy@v1
        with:
          address: https://sibilla.example.com
          token: ${{ secrets.SIBILLA_TOKEN }}
          project: my-app
          image: ${{ env.IMAGE }}:${{ github.sha }}
          port: 3000
```

What keeps it cheap:

- `paths-ignore` skips a push that changes only docs, and `concurrency` cancels a run that a newer push makes useless.
- `timeout-minutes` stops a stuck build early instead of letting it run for hours.
- The `type=gha` cache keeps the `npm ci` and build layers between runs, so a push that changes only code rebuilds only the last layers.
- `GITHUB_TOKEN` pushes the image, so the workflow needs no registry secret, and `permissions` gives it only what it uses.
- Third-party actions are pinned to a commit, with the version in a comment.

For an amd64 server, `runs-on: ubuntu-24.04` and `platforms: linux/amd64`.

The image runs as a numeric user that is not root, or it does not start (`docs/spec/apps.md`). A Dockerfile for the Next.js standalone build:

```dockerfile
# syntax=docker/dockerfile:1
FROM node:24.22.2-bookworm-slim AS build
WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci
COPY . .
RUN npm run build

FROM node:24.22.2-bookworm-slim
WORKDIR /app
ENV NODE_ENV=production HOSTNAME=0.0.0.0 PORT=3000 NEXT_TELEMETRY_DISABLED=1
COPY --from=build --chown=1001:1001 /app/.next/standalone ./
COPY --from=build --chown=1001:1001 /app/.next/static ./.next/static
COPY --from=build --chown=1001:1001 /app/public ./public
USER 1001:1001
EXPOSE 3000
CMD ["node", "server.js"]
```

with a `.dockerignore` that leaves out `node_modules`, `.next` and `.git`. The app's runtime variables are set once with `sibilla app env set NAME=value`, not in the image.

### Once per project

A package pushed to ghcr.io is private the first time ([GitHub's container registry](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry)), so the platform needs a credential to pull it. Make a personal access token (classic), which is the kind GitHub Packages takes, with only `read:packages`, and give it to the project:

```sh
sibilla app registry set ghcr.io <github-user> --project my-app < token.txt
```

The token is read from stdin and never printed. A public package needs none.

A package first pushed by this workflow is linked to its repository, so the next runs can push to it. A package first pushed by hand, from a laptop, is not: open it on GitHub, Package settings, **Manage Actions access**, **Add repository**, and give the repository the Write role ([access control and visibility of a package](https://docs.github.com/en/packages/learn-github-packages/configuring-a-packages-access-control-and-visibility)).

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
| `dir` | one of the two | the built folder to deploy, the one that holds `index.html` |
| `image` | one of the two | an image already pushed, such as `ghcr.io/my-org/my-app:<commit>`; the step waits until it is live or failed |
| `port` | no | the port the image listens on; the platform's default is 3000 |
| `memory` | no | the image's memory in MiB; the platform's default is 512, and the install sets the maximum |
| `ca` | no | the certificate authority that signs the platform's certificate, in PEM, when the runner does not trust it |

| Output | What it is |
|---|---|
| `url` | the address the deploy is live at |
| `number` | the deploy's number, which `sibilla rollback` takes |

Both are set for either kind of deploy. `dir` and `image` together are refused, and so are `port` or `memory` with `dir`, before anything is downloaded.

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

- It does not build or push anything: the workflow builds the folder or the image, the action deploys it.
- No preview deploy per pull request, no webhooks, and no deploy of functions or migrations. `sibilla functions deploy` and `sibilla db push` run in a workflow step of their own, after a `sibilla link`.
- It runs on Linux and macOS runners, amd64 and arm64. A Windows runner is refused with a message, since the platform serves no Windows binary.

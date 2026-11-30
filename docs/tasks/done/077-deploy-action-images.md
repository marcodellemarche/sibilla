# 077: The deploy action deploys images too

## Goal

`actions/deploy` deploys an image as well as a built folder, so every repository deploys to Sibilla through the same action. Step 4 of decision 0027.

## Context

- The action today: `actions/deploy/action.yml` and what it runs (task 052): it downloads the `sibilla` CLI from the platform, checks it, logs in with a token and deploys a folder. Its tag `v1` is used by other repositories.
- Image deploys: `docs/spec/apps.md`, `docs/spec/cli.md` (`sibilla deploy --image`, `--port`, `--memory`, the wait for ready or failed).
- A workflow that deploys an image today does by hand what the action does: `/home/marcodellemarche/francescaferretti/.github/workflows/deploy.yml` (read it, do not change it).

## Scope

1. A new input `image`, exclusive with `dir`, plus optional `port` and `memory`; the step waits for the deploy like the CLI does and fails the job with the platform's reason when the deploy fails. Outputs: the deploy number and the site's address, for both kinds.
2. The action does not build or push images: the README shows a complete workflow for a Next.js standalone app with `docker/build-push-action` (arm64 runner, `type=gha` cache, push to ghcr.io with `GITHUB_TOKEN`), then this action, with CI cost hygiene (paths filters, concurrency, timeout, pinned actions, minimal permissions). It explains the one-time setup: a pull credential for a private image (`sibilla app registry set`), and that a package first pushed from a workflow is linked to its repository, while one first pushed by hand needs "Manage Actions access".
3. The action's own test (whatever task 052 set up) covers the new input with a fake platform.
4. The tag: say in the report whether the change is backward compatible and can move `v1`; do not move or push any tag.

## Out of scope

Building images in the action, project-scoped tokens, any API change.

## Verification

Only `make check`. Branch `task/077-deploy-action-images`, small commits, plain imperative subjects, no trailers.

## Report

What changed, the example workflow, whether `v1` can move, `make check` result.

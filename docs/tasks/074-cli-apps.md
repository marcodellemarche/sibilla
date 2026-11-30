# 074: Apps in the `sibilla` CLI

## Goal

An owner deploys, configures and debugs an app with `sibilla` alone. Step 2 of the plan in decision 0027.

## Context

- Decision 0027 and `docs/spec/apps.md` (task 072) define the routes: image deploys on `POST /platform/projects/{ref}/site/deploys` with a JSON body, `GET /site/deploys/{number}` with `state` and `reason`, `pending` on `GET /site`, rollback answering 202 for an image, `/app/env`, `/app/registry`, `/app/logs`.
- The CLI today: `docs/spec/cli.md`, `cmd/sibilla`. `sibilla deploy <dir>` and `sibilla rollback [number]` exist for files.

## Scope

1. `sibilla deploy --image <reference> [--port N] [--memory MiB]`: sends the image deploy, then waits for the deploy to be `ready` or `failed` (printing the state as it changes, the reason on failure, exit code non-zero), with `--no-wait` to return at once. `sibilla rollback` waits the same way when the target is an image.
2. `sibilla app env list`, `sibilla app env set NAME=value ...` (also `NAME` alone reading the value from stdin, so a secret stays out of shell history), `sibilla app env unset NAME ...`.
3. `sibilla app registry set <registry> <username>` reading the token from stdin, `sibilla app registry show`, `sibilla app registry clear`.
4. `sibilla app logs [--tail N] [--previous]`.
5. Deploy history and status show the kind, image (short digest), state and reason.
6. Unit tests against a fake API; an e2e step in the existing `sibilla` CLI e2e file or the `apps` file that drives the same app through the CLI (written, not run).
7. `docs/spec/cli.md` updated.

## Out of scope

The console, the GitHub action, any change to the API routes (if a route is missing or wrong, stop and say so).

## Verification

Only `make check`. Do not run `make e2e`, env-up or the box and VM suites. The "install preflight" step of `make check` may fail on a host with more than 300 GiB free; that is known and fixed in task 073, ignore it. Branch `task/074-cli-apps`, small commits, plain imperative subjects, no trailers.

## Report

What was done, the commands and their output on success and failure, `make check` result, anything surprising.

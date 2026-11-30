# 075: Apps in the console

## Goal

The console's Site page shows and runs an app. Step 3 of the plan in decision 0027.

## Context

- Decision 0027 and `docs/spec/apps.md` (task 072) define the routes: deploys of kind `image` with `image`, `digest`, `port`, `memory_mib`, `state`, `reason`; `pending` on `GET /site`; rollback answering 202 for an image; `/app/env` (names only), `/app/registry`, `/app/logs`.
- The console: `docs/spec/console.md`, `docs/design/system.md` (the look; use its tokens and components, nothing new unless needed), `cmd/sibilla-console`. Its API proxy may need the new routes allowed: check.
- Marco's UI rules: no explanatory prose in the UI, labels and data only; mobile first at 390 px; both color schemes; every control works.

## Scope

1. The Site page lists image deploys next to file deploys: the image with a short digest, the state (pending, ready, failed with its reason), rollback to either kind.
2. When the live deploy is an image: the app's variables (names and when set; add, replace and remove, with values entered and never shown back), the registry credentials (registry and user, set and clear), and the last log lines with a refresh and a previous-container switch.
3. Deploying an image from the console is not needed: the CLI and CI do that.
4. Tests in the console's unit tests and in the demo platform (`make demo-test`) with an app deploy in its data; console e2e steps written, not run.
5. `docs/spec/console.md` updated.

## Out of scope

The CLI, the API routes (if one is missing or wrong, stop and say so), the GitHub action.

## Verification

Only `make check` and `make demo-test`. Do not run `make e2e`, env-up or the box and VM suites. The "install preflight" step of `make check` may fail on a host with more than 300 GiB free; known, fixed in task 073, ignore it. Branch `task/075-console-apps`, small commits, plain imperative subjects, no trailers.

## Report

What was done, screenshots' paths at 390 and 1440 px in both schemes, `make check` and `make demo-test` results, anything surprising.

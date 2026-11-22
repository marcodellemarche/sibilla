# 0016: The Edge Runtime follows the CLI's bundler tag

Date: 2026-11-21. Status: accepted by the planner (Marco left this choice to the planner for milestone 2).

## Decision

Every project's Edge Runtime runs the tag the pinned CLI bundles functions with, not the operator's default. Today that is `supabase/edge-runtime:v1.79.1` for CLI 3.2.0; the operator 0.8.4 defaults to `v1.77.9`. The tag is one line in `deploy/versions.env`, set per project through the chart values like every other image pin, and a check fails when it differs from the tag inside the pinned CLI.

## Why

- `functions deploy` in its default mode ships an eszip built by the CLI's bundler image. A runtime reads eszips written by its own version and older ones; nothing promises that an older runtime reads a newer bundler's output. Running the bundler's version (or newer) removes that gap for the CLI we test with.
- The `--use-api` mode ships plain sources, which any runtime version reads, so it does not pull the other way.
- The hosted platform keeps the CLI's tag close to what it serves, so following the CLI is also what a user's functions were written against.
- Spike 2 showed images can be pinned per project and upgraded one project at a time, so leaving the operator's default for this one image costs one values entry.

## Consequences

- We run an Edge Runtime tag the operator release was not tested with. The end-to-end suite deploys and calls functions on every run, which is what catches a break between the operator's main service and the runtime.
- Bumping the CLI pin means bumping the runtime pin in the same change; the check makes that impossible to forget.
- A user running a newer CLI than ours can still produce an eszip our runtime does not read. The fix is to bump our pins; `--use-api` is the workaround until then.
- The image is preloaded like the other project images, so the first deploy pulls nothing.

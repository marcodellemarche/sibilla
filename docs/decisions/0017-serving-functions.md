# 0017: How a project serves its deployed functions

Date: 2026-11-21. Status: accepted by the planner.

## Decision

Each project runs one stock Edge Runtime (the operator's `EdgeRuntime` component, image pinned by decision 0016) with three changes made through the chart values, none to the image:

- Our own main service, mounted from a ConfigMap and selected with the container's `--main-service`. It starts from the operator 0.8.4 main service (same routing, same JWT checks, same worker options) and changes only what serving uploads needs: an eszip function is served from its bytes with `maybeEszip`, a source function from its directory with `servicePath`; `verify_jwt` is read per function; the worker pool key is the function's slug and version, so the next request after a deploy runs the new version; the project's secrets are added to each worker's environment.
- A sidecar from our own API image (a subcommand of the API binary, so no new image ships) that keeps a local copy of the project's functions and secrets. It polls the platform API with a token that can read only that project's functions and secrets, and writes each new version next to the old ones before switching a manifest, so a request never sees half a deploy.
- The platform API is where functions live (task 029): the sidecar is a cache that can be thrown away with the pod.

## Why

- The stock main service serves only source directories (`docs/research/edge-runtime.md`). Turning an eszip back into sources with `unbundle` needs the brotli layer removed first, writes `../_shared` outside the directory it was given, and drops what the bundle carried from npm and JSR, so the runtime would fetch dependencies again at serve time. Serving the bytes with `maybeEszip`, which the spike proved, runs exactly what the CLI built.
- A pool key per version makes a deploy visible on the next request with no restart of the pod, and an old worker drains on its own.
- `verify_jwt` is a per-function setting in the Management API; the stock main service has one switch for all functions.
- Secrets read from a file at worker creation change with `secrets set` and no restart, like on the hosted platform.
- Polling keeps the API free of any connection to project pods, and a sidecar restart or a pod reschedule rebuilds everything from the API.

## Consequences

- We own a main service of a few hundred lines that tracks the operator's. When the operator is bumped, diff its main service against ours and carry over its fixes; the end-to-end suite deploys and calls functions on every run.
- Every project pod polls the API. The interval and an `ETag`-style check keep that cheap; it is a cost to revisit with many projects.
- Project pods can reach the platform API inside the cluster. There is no network isolation between namespaces yet (spike 2), so this adds no new path, but the per-project token is what keeps one project from reading another's functions.

## Update, task 030 review

The worker pool key is the slug, the version and the secrets revision, not the slug and version alone: a worker's environment is fixed when the worker starts, so a `secrets set` with no deploy has to move the key for the next request to see the new value. The secrets revision is a digest the sidecar writes into the manifest, so no secret value ever reaches the key.

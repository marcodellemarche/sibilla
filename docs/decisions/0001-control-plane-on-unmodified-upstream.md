# 0001: Build the control plane on unmodified upstream images

Date: 2026-11-16. Status: accepted.

## Decision

We do not fork, patch or rebuild any Supabase service. We run the published images at pinned versions and build only what is missing around them: the platform API, the console, the functions deploy service.

## Why

- Every project that patched upstream (Studio forks, rebuilt Postgres images) fell behind within months.
- Upstream ships a self-hosted release roughly monthly, often with security fixes. Staying on stock images makes an upgrade a version bump plus a test run.
- All licenses allow it: Apache-2.0, MIT and the PostgreSQL license.

## Consequences

- When an image cannot do what we need, we wrap it (config, sidecar, proxy) or drop the feature. We do not patch it.
- We pin to the official self-hosted release set, not to individual latest tags.

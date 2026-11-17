# 0008: The engine is k3s with the community operator

Date: 2026-11-17. Status: accepted by Marco.

## Decision

Projects run on k3s, one namespace per project, created and kept running by the unmodified `supabase-community/supabase-kubernetes` operator. Sibilla's control plane creates and changes the operator's custom resources; it does not start containers itself. We do not build a Docker Compose engine.

## Why

Spike 2 (`../research/spike-2-engine.md`) showed the operator, unmodified, doing the work an engine needs: generated keys and secrets, database init and migrations, readiness, rolling image updates. A stock supabase-js app worked against it, and an upgrade from `0.8.3` to `0.8.4` kept data and users with 32 seconds not ready. With Compose plus a daemon we would write all of that ourselves. Network isolation and upgrade orchestration are missing in both options, so they do not tip the choice.

## Consequences

- We add a default-deny NetworkPolicy per project namespace, opening only what each project needs.
- Upgrades are ours to orchestrate: a snapshot first, one project at a time, and a readiness check stricter than the operator's `Ready` condition, which stays `True` during a rollout.
- The install raises the host's `fs.inotify.max_user_instances` (512 works); Envoy does not start at the default 128.
- The operator is `v1alpha1`. We pin its chart version, run it in the end-to-end suite, and read its release notes on every bump.
- k3s costs about 1.5 GiB of fixed memory on top of about 0.9 to 1.2 GiB per idle project.
- Each project's images can be pinned through the components' `pod` overlay (verified in task 008), so we can upgrade tenants one at a time. The control plane should generate those pins from a table per upstream release, not by hand.

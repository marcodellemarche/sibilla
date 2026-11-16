# 0004: One full stack per project, no shared services yet

Date: 2026-11-16. Status: accepted.

## Decision

Sibilla is multi-tenant: one installation, many isolated projects. In the first version every project gets its own instance of every service (gateway, Auth, PostgREST, Realtime, Storage, Studio, Postgres). No service is shared between projects.

Left out of the default project: Supavisor (direct connections instead) and Logflare. imgproxy and Edge Runtime are opt-in per project.

## Why

The target is a handful of projects per server. Sharing services buys density we do not need yet and costs code tied to upstream internals:

| Service | State of its multi-tenant mode |
|---|---|
| Realtime | Real tenants API, per-tenant keys |
| postgres-meta | Stateless, connection passed per request |
| Storage | Works, but documented only by the source code |
| Edge Runtime | A mechanism, not a mode: needs our own main worker, and all workers share one process and one memory budget |
| Gateway (Envoy) | Static config with one key set |

## Consequences

- Isolation is strong: separate processes and databases per project.
- Memory per project is higher. Our estimate is 700 to 900 MB idle, not measured yet; spike 2 measures it.
- If memory becomes the limit, share in this order: Realtime, postgres-meta, Storage. Edge Runtime last, and never between tenants that do not trust each other.
- Studio's log explorer stays empty without Logflare.

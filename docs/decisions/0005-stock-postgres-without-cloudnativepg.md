# 0005: Run the stock Postgres image the way upstream does, without CloudNativePG

Date: 2026-11-16. Status: accepted for the single-server version.

## Decision

Each project's Postgres is the unmodified `supabase/postgres` image started through its own entrypoint, one instance per project, with WAL-G (already in the image) for backups to object storage. We do not use CloudNativePG for now.

## Why

CloudNativePG ignores the image's entrypoint, its `postgresql.conf` and its init scripts. To use it we would keep our own copy of Supabase's settings, roles and migrations and update it on every image bump. The only known recipe is from April 2025 on an older image.

## Consequences

- No automatic failover and no replicas. A crashed database restarts; a lost disk means a restore.
- Backups and restore are ours to wire and test.
- CloudNativePG stays the candidate for a later high-availability tier.

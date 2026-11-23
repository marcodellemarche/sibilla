# 0019: Our own `sibilla` CLI, not a fork of the Supabase CLI

Date: 2026-11-23. Status: accepted by Marco.

## Decision

We write a small CLI of our own, `sibilla`, in Go like the rest of our servers (decision 0009). It does two things:

1. Makes the official CLI comfortable against Sibilla: `sibilla login` writes the CLI profile and keeps the access token, and Supabase commands (`sibilla db push`, `sibilla functions deploy`, ...) run the pinned official CLI with `--profile` and the token in its environment. The official CLI itself stays unmodified and remains usable on its own.
2. Adds what Supabase has no command for: site deploys and rollbacks, and later whatever else the platform offers beyond Supabase.

It has its own look from the design system (Sibillini theme), never Supabase's name or logo, with `--json` output and `NO_COLOR` respected so scripts and agents can use it.

## Why not fork the Supabase CLI

- The official CLI working unchanged is why Sibilla won the hosting experiment of November 2026 (`../../spikes/product-experiments/results/b.md`); a fork would ask every user and every agent to install ours instead.
- Upstream rewrote the CLI in TypeScript in 2026 and changes it every week; a fork is a second product to keep in step.
- What we met is small: after a deploy the CLI prints a supabase.com dashboard link instead of the profile's, and the profile is a file written by hand. The first can be proposed upstream, the second disappears when `sibilla login` writes the profile.

## Consequences

- One more binary to build, sign and ship with the install bundle, for the host architectures we support.
- The pinned official CLI version is part of `deploy/versions.env`, and `sibilla` checks it is the one it runs.
- Messages the official CLI prints with supabase.com links stay as they are.

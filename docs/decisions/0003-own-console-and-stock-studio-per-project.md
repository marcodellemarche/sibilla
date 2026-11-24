# 0003: Our own console, plus one stock Studio per project

Date: 2026-11-16. Status: accepted.

## Decision

We write a small console for organizations and for creating, listing and deleting projects. Each project runs the published `supabase/studio` image in its normal self-hosted mode, and the console links to it.

We do not run Studio in platform mode (`NEXT_PUBLIC_IS_PLATFORM=true`).

## Why not platform mode

- The published image is built for self-hosted mode only. The flag is inlined at build time, so platform mode means rebuilding from source for every hostname.
- Platform mode talks to a private API: 311 paths in the generated types, no published spec, about two changes a week over the last year.
- It calls billing endpoints on load and always shows hCaptcha on sign-in.
- Studio is moving from Next.js to TanStack Start, so existing rebuild recipes already broke.
- The two attempts we found: one dead since 2024, one three weeks old and limited to the database.

## Consequences

- Users get our console for the project list and upstream's Studio inside a project. The two do not look alike.
- We must put authentication in front of each Studio and hand the console session over to it. Spike 3 checks this.
- One Studio container per project costs memory. Starting it on demand is an option if that matters.

## Update, 2026-11-23

Marco wants the project to feel like one app, and finds Studio inside an iframe a workaround. The candidate is Supabase's Platform Kit: React components for the database, auth, storage, secrets and logs that talk only to the Management API, which we implement. It needs a spike before it can replace or sit next to the stock Studio (`../roadmap.md`, Later). Until then this decision holds.

## Update, 2026-11-24

The spike ran. The stock Studio stays and goes inside our console, made to look like a part of it: decision 0021. Platform Kit gives one page.

# Vision

## What

Bring a server, run one command, get a console. In the console you create projects. Each project is an app's backend, isolated, with its own database, auth, REST API, realtime, storage, functions and Studio, and it can also serve the app's web frontend. From your laptop, the official `supabase` command-line tool (CLI) links to a project, pushes migrations and deploys functions exactly as it does against supabase.com, and our own small CLI, `sibilla`, logs you in and deploys the frontend.

## Why

Self-hosted Supabase is one project per installation. The upstream docs say so: it "runs as a single project" and "Studio doesn't support multiple organizations or projects". Whoever wants one project per app runs one full stack per app by hand, with no single console and no CLI integration.

About fifteen small projects try to fill that hole with a console that starts containers. None of them exposes an API compatible with the Supabase Management API, so the CLI works with none of them. That API is what we build first.

A Supabase backend is half an app: the frontend usually goes to Vercel or Netlify, which nobody can self-host. A general platform like Coolify serves the frontend well and runs Supabase as a template, but knows nothing about it: no Management API, functions copied by hand, the database behind an SSH tunnel. We tried both on a real app (Notes) in November 2026; the results are in `../spikes/product-experiments/results/`. Sibilla won on the backend, Coolify on the frontend. So we add the frontend too, starting small.

## For whom

First, one developer (plus friends and family) who wants their apps, backend and frontend, on a server they own. A handful of projects per server, not hundreds. Later, small companies with the same need.

Not yet: billing, untrusted tenants, hundreds of projects per server. The data model still carries organizations, quotas and an audit trail from day one, so these can come later without a rewrite.

## What we build and what we do not

```mermaid
flowchart TB
  subgraph ours[We build]
    console[Console]
    api[Platform API<br/>subset of the Management API]
    cli[sibilla CLI<br/>login, deploy]
    deploy[Functions and site deploys]
  end
  subgraph upstream[Upstream, unmodified]
    pg[Postgres]
    auth[Auth]
    rest[PostgREST]
    rt[Realtime]
    st[Storage]
    studio[Studio]
    edge[Edge Runtime]
    supacli[supabase CLI]
  end
  ours --> upstream
```

| Principle | Meaning |
|---|---|
| Control plane only | We never fork or patch a Supabase service, the CLI included. |
| The CLI is the contract | If `supabase link`, `db push` and `functions deploy` work unchanged, we are compatible. Our `sibilla` CLI wraps it and adds what Supabase has no command for; it never replaces it. |
| One project, one app | Backend and frontend of an app live in one project, wired together: the site knows its backend's URL and key without copy and paste. |
| Start small | Static sites with atomic deploys and rollback first. Builds from git, previews and server-rendered apps only when a real app asks for them. |
| Follow upstream releases | We pin to the official self-hosted releases and test upgrades. |
| Object storage is pluggable | Any S3-compatible store works. the S3 provider is a first-class option, never a requirement. |

The look has its own design system, themed on the Sibillini mountains: close enough to Supabase that its users feel at home, distinct enough to be ours.

## Reasons this could be a bad idea

We keep them in view on purpose.

- Demand is modest. The best direct attempt has 231 stars after four years.
- Upstream moves fast. In 2026 alone: Postgres 17, Kong replaced by Envoy, the CLI rewritten in TypeScript.
- The CLI redirect we depend on (`--profile` with a file) is a development feature with a planned replacement.
- Coolify (Apache-2.0, about 66k stars) already hosts frontends and runs a Supabase template; Appwrite (BSD-3) is backend plus Sites in one product, without Postgres you can write SQL against. Hosting frontends puts us next to both. We win only where Supabase compatibility matters.
- For three apps, Supabase Cloud plus Vercel is good enough.

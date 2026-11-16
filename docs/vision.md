# Vision

## What

Bring a server, run one command, get a console. In the console you create Supabase projects. Each project is isolated and has its own database, auth, REST API, realtime, storage and Studio. From your laptop, the official `supabase` command-line tool (CLI) links to a project, pushes migrations and deploys functions, exactly as it does against supabase.com.

## Why

Self-hosted Supabase is one project per installation. The upstream docs say so: it "runs as a single project" and "Studio doesn't support multiple organizations or projects". Whoever wants one project per app runs one full stack per app by hand, with no single console and no CLI integration.

About fifteen small projects try to fill that hole with a console that starts containers. None of them exposes an API compatible with the Supabase Management API, so the CLI works with none of them. That API is what we build.

## For whom

First, one developer (plus friends and family) who wants one isolated project per app on a server they own. A handful of projects per server, not hundreds.

Not yet: billing, untrusted tenants, hundreds of projects per server. The data model still carries organizations, quotas and an audit trail from day one, so these can come later without a rewrite.

## What we build and what we do not

```mermaid
flowchart TB
  subgraph ours[We build]
    console[Console]
    api[Platform API<br/>subset of the Management API]
    deploy[Functions deploy service]
  end
  subgraph upstream[Upstream, unmodified]
    pg[Postgres]
    auth[Auth]
    rest[PostgREST]
    rt[Realtime]
    st[Storage]
    studio[Studio]
    edge[Edge Runtime]
  end
  ours --> upstream
```

| Principle | Meaning |
|---|---|
| Control plane only | We never fork or patch a Supabase service. |
| The CLI is the contract | If `supabase link`, `db push` and `functions deploy` work, we are compatible. |
| Follow upstream releases | We pin to the official self-hosted releases and test upgrades. |
| Object storage is pluggable | Any S3-compatible store works. the S3 provider is a first-class option, never a requirement. |

## Reasons this could be a bad idea

We keep them in view on purpose.

- Demand is modest. The best direct attempt has 231 stars after four years.
- Upstream moves fast. In 2026 alone: Postgres 17, Kong replaced by Envoy, the CLI rewritten in TypeScript.
- The CLI redirect we depend on (`--profile` with a file) is a development feature with a planned replacement.
- For three apps, Supabase Cloud or one Coolify template per app is good enough.

If the first spike fails (see `roadmap.md`), we stop.

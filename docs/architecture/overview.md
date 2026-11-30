# Architecture overview

This is the target for the first usable version. Boxes marked "open" depend on a spike; see `../status.md`.

## Components

```mermaid
flowchart LR
  user[CLI, SDKs, browser] --> proxy[Front proxy<br/>routes by subdomain]
  proxy --> api[Platform API]
  proxy --> console[Console]
  api --> state[(Platform database<br/>orgs, projects, tokens, audit)]
  api --> engine[Engine:<br/>k3s + community operator]
  engine --> a
  engine --> b
  proxy --> a
  proxy --> b
  proxy --> sites[Sites server<br/>every project's site]
  sites --> state
  sites --> app[App of a project<br/>its own image, fenced]
  engine --> app
  subgraph a[Project A]
    a1[Envoy, Auth, PostgREST,<br/>Realtime, Storage, Studio]
    a2[(Postgres)]
  end
  subgraph b[Project B]
    b1[Envoy, Auth, PostgREST,<br/>Realtime, Storage, Studio]
    b2[(Postgres)]
  end
```

| Component | Ours or upstream | Job |
|---|---|---|
| Front proxy | upstream software, our config | TLS, routing `<ref>.<host>` to the right project, `api.<host>` to the platform API |
| Platform API | ours | The subset of the Management API the CLI needs, plus what the console needs. It also runs the reconciler, which drives each project through its lifecycle |
| Reconciler | ours, in the platform API process | Reads the projects in `creating` and `deleting` from the platform database and calls the engine for each. See `../spec/projects.md` |
| Console | ours | A React application served as static files by a Go server that keeps the session and the access token, plus three small pages the server writes itself (not found, the Studio hand-off and its failures). It is a client of the platform API only, and the one key it reads for a page is a project's secret key, on a route of its own that a person asks for. See `../spec/console.md` |
| Sites server | ours, `sibilla-api serve-sites` | Serves each project's static site on `<ref>.site.<host>`: a Deployment of its own from the API's image, with no Kubernetes account and a read-only database session, so public traffic does not go through the process that drives the cluster. See `../spec/sites.md` |
| App | the owner's image, our fence | A project's site served by an image its owner built, in the namespace `sibilla-app-<ref>`, apart from the project's stack: Pod Security `restricted`, and a NetworkPolicy that lets in only the sites server and lets out only DNS, Traefik and the internet. The sites server proxies the site's hosts to it. See `../spec/apps.md` |
| Engine | upstream community operator on k3s, our config | Turns "project X should exist" into running containers, one namespace per project. See `../decisions/0008-engine-k3s-with-community-operator.md` |
| Project stack | upstream | The official self-hosted services, one set per project |
| Studio proxy | ours, in the platform API | The project's stock Studio on `<ref>.studio.<host>`: the ticket hand-off, the Envoy credential added server side, the console's look on a page in a frame, and `frame-ancestors` naming the console alone. See `../spec/console.md` |

## Tenancy

A project is the unit of isolation. Each project gets its own instance of every service and its own Postgres. Nothing in a project stack is shared with another project. See `../decisions/0004-one-stack-per-project.md` for why, and for the order in which services could be shared later.

```mermaid
flowchart TB
  org[Organization] --> p1[Project]
  org --> p2[Project]
  p1 --> k1[Own keys and JWT secret]
  p1 --> d1[Own Postgres]
  p1 --> s1[Own services]
  p1 --> o1[Own prefix or bucket<br/>in object storage]
```

## Request flow

```mermaid
sequenceDiagram
  participant App as App (supabase-js)
  participant Proxy as Front proxy
  participant Envoy as Project Envoy
  participant Svc as Auth / PostgREST / Storage / Realtime
  participant PG as Project Postgres
  App->>Proxy: https://<ref>.<host>/rest/v1/todos + apikey
  Proxy->>Envoy: route by <ref>
  Envoy->>Envoy: check apikey
  Envoy->>Svc: /rest/v1 -> PostgREST
  Svc->>PG: query as the role in the token
  PG-->>App: rows allowed by row-level security
```

The platform itself is upgraded by one command, `sudo ./install.sh --upgrade` from a newer bundle (decision 0022, `../install.md`). It replaces the API, which is a `Recreate` Deployment because two APIs at once are two reconcilers, applies the platform's manifests and leaves the schema forward only. The projects follow by themselves: the API records a generation of its own (its image plus a digest of what the engine renders a project from), every live project is behind it, and the reconciler brings them forward one at a time with one Helm upgrade each. A project left behind is retried every five minutes and never holds up the others.

The CLI takes two paths: HTTPS to `api.<host>` for the Management API, and a direct Postgres connection to `db.<ref>.<host>:5432` for migrations. Port 5432 is shared by all projects: the router (`cmd/sibilla-router`) reads the TLS server name and passes the TLS stream through to that project's Postgres, which runs with TLS on and a certificate the engine generated for it. The route is computed from the name alone, so the router keeps no state and needs no Kubernetes access; a plaintext connection has nothing to route by and is refused with a Postgres error. See `../decisions/0013-database-router.md` and `../research/spike-1-cli.md`.

## Project lifecycle

The names in the diagram are the store's; a client sees the Management API's, mapped below. The reconciler is what moves a project from `creating` to `healthy`, from `removing_backend` to `no_backend` and from `deleting` to `deleted`; the routes only write the first status and the steps into `creating`, `removing_backend` and `deleting`. The API, as it starts, moves a project whose stack is missing from the cluster to `awaiting_restore`, and `sibilla-api admin restore --into` takes it to `creating` again with its backend restored (decision 0028).

```mermaid
stateDiagram-v2
  [*] --> Creating: POST /v1/projects
  [*] --> NoBackend: POST /v1/projects, backend false
  NoBackend --> Creating: POST /platform/projects/{ref}/backend
  NoBackend --> Deleting: DELETE /v1/projects/{ref}
  Creating --> Healthy: the reconciler reads the engine's Ready
  Creating --> Failed: engine failed, or 15 minutes in creating (from the add, for an added backend)
  Healthy --> Upgrading: new pinned release
  Upgrading --> Healthy
  Healthy --> Deleting: DELETE /v1/projects/{ref}
  Failed --> Deleting
  Healthy --> RemovingBackend: DELETE /platform/projects/{ref}/backend
  Creating --> RemovingBackend
  Failed --> RemovingBackend
  RemovingBackend --> NoBackend: the reconciler took the final copy and removed the namespace
  RemovingBackend --> Deleting
  Healthy --> AwaitingRestore: the API starts and the namespace is missing
  NoBackend --> AwaitingRestore: admin restore --into
  AwaitingRestore --> Creating: admin restore --into installed the stack
  AwaitingRestore --> Deleting
  Deleting --> Deleted: the reconciler removed the namespace
  Deleted --> [*]
```

| Store | Management API |
|---|---|
| `creating` | `COMING_UP` |
| `healthy` | `ACTIVE_HEALTHY` |
| `failed` | `INIT_FAILED` |
| `upgrading` | `UPGRADING` |
| `deleting` | `GOING_DOWN` |
| `deleted` | not found |
| `no_backend` | `INACTIVE` |
| `removing_backend` | `PAUSING` |
| `awaiting_restore` | `RESTORING` |

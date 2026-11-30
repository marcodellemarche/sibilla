# 0020: How a project serves its site

Date: 2026-11-24. Status: accepted by the planner; Marco confirmed the host on 2026-11-24 (a readable name instead of the ref is a later task).

## Decision

- **Host.** A project's site answers on `<ref>.site.<domain>`, next to its API on `<ref>.<domain>` and its Studio on `<ref>.studio.<domain>`. One wildcard Ingress for `*.site.<domain>` sends them all to one server.
- **Where deploys live.** In the platform database, like functions (decision 0017): a numbered deploy per project, its list of paths, and the file bodies once each by SHA-256 within the project. Every deploy is kept; a deleted project's are removed with it.
- **What is uploaded.** One gzipped tar of the built folder in one request, under `/platform/` because the Management API has no such route (decision 0014). The deploy, its files and the move of the live pointer are one transaction, so a visitor sees all of the old deploy or all of the new one, and a broken upload changes nothing.
- **Rollback** moves the live pointer to an earlier deploy, in one row. Nothing is copied or rebuilt.
- **Who serves.** `sibilla-api serve-sites`, a Deployment of its own from the API's image: no Kubernetes account, a read-only database session, its own connection pool. Public traffic does not go through the process that drives the cluster.
- **How a path is found.** The file; `path/index.html` (with a redirect to the trailing slash); `path.html`; the deploy's own `404.html` with status 404 when it has one; otherwise, for a browser navigation, `/index.html` with status 200 (a single-page app). Anything else is 404. There is nothing to configure.
- **Caching.** Every file has its SHA-256 as `ETag` and is revalidated on each use, so a rollback is visible on the next request; a file whose name carries a content hash (Vite, webpack, esbuild, Next.js's `_next/static/`) is `immutable` for a year instead, since only the revalidated HTML points to it (task 080). Traefik compresses.
- **The auth default.** A project whose owner set no auth URLs has its site address as `site_url`, and the site and the project URL in the allow list, so a sign-in link from the site lands back on it with nothing to set.

## Why

- The site host mirrors the Studio's, which already works with the wildcard DNS record and with both certificate sources. A single label such as `<ref>-site.<domain>` would be covered by the existing wildcard certificate, but a wildcard Ingress for it would also match every other host, and an Ingress per project for a Service in another namespace is not possible.
- Serving from the project's own stack (a Storage bucket behind Envoy) would need an upstream component to do single-page fallback and atomic switches, and would put the site inside the owner's data.
- Postgres gives the atomic switch, the history and later the backups in the place the platform already has. The cost is the size of the database: the limits (100 MiB and 5000 files per deploy, 25 MiB per file) keep it in proportion to a handful of apps. Object storage can take the bodies later without changing the routes.
- One tar is the least a client can do. Uploading only the missing files is an optimisation the content-addressed bodies leave open.

## Consequences

- A certificate the operator brings needs a third name, `*.site.<domain>`; `install.sh` checks it. A certificate issued per project gains the site host. Projects that exist already get it through the same Helm upgrade that gives them the new auth default, started by the migration.
- A site runs its owner's code on a host under the platform's domain, like functions do. Cookies of the console, API and Studio are host-only, so it cannot read them, but it can set a cookie for the parent domain. Fine while tenants are trusted (`../vision.md`); a separate domain for sites is the answer when they are not.
- A page left open across a deploy may ask for a file only the previous deploy had, and gets a 404 rather than the single-page fallback, because only navigations fall back.
- Nothing limits how many deploys a project keeps (`../backlog.md`).

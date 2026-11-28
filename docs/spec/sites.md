# Sites

A project's static site: the upload, the routes, the lookup and the headers. Decision 0020 is the design; this file is what a client and an operator see. A person deploys with `sibilla deploy <dir>` and goes back with `sibilla rollback [number]`, which build the archive this file describes and check it before sending it: `spec/cli.md`.

## Where a site answers

`https://<ref>.site.<domain>`, next to the project's API on `<ref>.<domain>` and its Studio on `<ref>.studio.<domain>`. One wildcard Ingress for `*.site.<domain>` and one Ingress per project (below) send every site to `sibilla-sites`, a Deployment of its own that runs the API's image with `serve-sites`. It has no Kubernetes account, no mounted service account token, a read-only root file system and a read-only database session with a pool of ten connections.

A custom domain (below) reaches the same server. A host that is neither a site's nor under the platform's domain is looked up among the custom domains on each request, so a domain works as soon as its Ingress does, with no restart; everything else in this file holds for it as it does for `<ref>.site.<domain>`. An IP address is never looked up, which keeps the probe off the database.

The server is `sibilla-api serve-sites`, which takes `SIBILLA_DATABASE_URL`, `SIBILLA_LISTEN_ADDR` and `SIBILLA_PROJECT_DOMAIN` and nothing else. Its readiness probe is `GET /healthz`: that path, on a host that is not a site's, answers `ok` once the sites tables can be read and 503 before, so the pod is not ready before the API has migrated. Every other path on such a host is the platform's 404, so a stray record or a wildcard certificate cannot make the server look like it serves something there. There is no liveness probe: a database outage restarts nothing.

## The site's own Ingress

Every project that is not `deleting` or `deleted`, one in `creating` included, has one Ingress in `sibilla-system`, `sibilla-site-<ref>`, labelled `sibilla.dev/project-site=true` and `sibilla.dev/site-project=<ref>`, with `sibilla-sites` on port 80 as its backend and `<ref>.site.<domain>` as its one host. With an issuer it carries the `cert-manager.io/cluster-issuer` annotation and one `tls` entry for that host with the Secret of the Ingress's own name, so the site's certificate is its own and does not go with the project's namespace. With the operator's own certificate (a wildcard for `*.<domain>`, `*.studio.<domain>` and `*.site.<domain>`) it carries neither. The sites' compression is its only other annotation.

The create route writes it at once and the delete route removes it at once; the reconciler keeps the set in line with the database on every pass (every 5 s), creating the missing ones, putting back the ones that differ and deleting the ones of a project that is going away. A deleted project leaves its certificate's Secret behind, like a custom domain does.

The project's own Ingress (`internal/engine/values-project.yaml.tmpl`) names `<ref>.<domain>` and `<ref>.studio.<domain>` only. A project that had the site host on its certificate loses it on its next Helm upgrade, which is its platform move after the upgrade that brought this, and the reconciler runs no Helm upgrade on an installed project (no move, no setting) until the Certificate `sibilla-site-<ref>` is ready: the site keeps the project's certificate until its own is there. A project whose site cannot get one waits, and the reconciler logs why.

The API's account may write exactly this shape: decision 0012, the policy `sibilla-engine-domains-only` in `deploy/platform.yaml`.

## Custom domains

A site also answers on up to 5 hosts its owner brings, such as `app.example.com`, each with its own certificate (decision 0023). A host belongs to at most one project of the whole platform.

| Route | Answer |
|---|---|
| `GET /platform/projects/{ref}/site/domains` | 200 `{"domains": [...]}`, oldest first |
| `POST /platform/projects/{ref}/site/domains` | body `{"host": "app.example.com"}`; 201 with the domain |
| `DELETE /platform/projects/{ref}/site/domains/{host}` | 204 |

They are behind the token, the organization check and the `healthy` check of the other site routes. A domain is `{"host", "url", "state", "reason", "created_at", "dns": {"type", "name", "value"}}`. `state` is `waiting` (for the DNS record or the certificate), `ready` or `failed`, and `reason` is cert-manager's own words when it is not ready: the HTTP-01 challenge's while it is being tried (`no such host` until the record is set), the certificate's otherwise, and the failure's message when the last issuance failed. cert-manager tries a failed one again by itself, after a backoff. `dns` is the record to set: a `CNAME` from the host to `<ref>.site.<domain>`. A zone's apex cannot hold a CNAME, so for `example.com` itself the record is an `A` to the address that name resolves to.

The host is lower-cased and a final dot dropped. Refused with 400, with a message that says why: an empty host, a wildcard, an IP address (IPv4, IPv6, or a name whose last label is all digits), a scheme, a path or a port, a single label, a label that is not 1 to 63 letters, digits and hyphens or starts or ends with a hyphen, more than 253 characters, a letter outside ASCII (an international name goes in its `xn--` form), and the platform's domain or any host under it. 409: a host that is a domain of this project or of another one, a project that has 5 domains already, and an install with no certificate issuer (one whose certificate is the operator's own: nothing can issue one for a host it does not know). A `DELETE` of a host the project does not have is 404.

The audit log gets `site.domain_added` and `site.domain_removed`, each with the host. A deleted project's domains go in the transaction that marks it deleted, and their routing goes as soon as it is `deleting`.

Each domain is one Ingress in `sibilla-system` that sends the host to `sibilla-sites` and asks the install's issuer for its certificate; the routes write it at once, and the reconciler puts it back on its next pass (every 5 s) if it goes missing or is changed. Adding a domain changes nothing of the project's sign-in addresses: a magic link to the domain needs it in the allow list (`spec/console.md`, Settings).

## What is stored

Five tables in the platform database (decision 0010), all keyed by the project's ref.

| Table | What it holds |
|---|---|
| `site_deploys` | one row per deploy: its `number` (from 1, never repeating), `created_at`, `created_by` (a user, or null), `files` and `bytes` |
| `site_files` | one row per file of a deploy: its `path`, the SHA-256 of its content and its size, with a foreign key to the body it names |
| `site_bodies` | one row per distinct content within the project, `bytea` stored out of line, so a range read fetches only the range |
| `project_sites` | one row per project: which deploy is live, or null |
| `site_domains` | one row per custom domain: the `host` (the key, so a host has one project), `created_at`, `created_by` |

The bodies are content-addressed: two deploys that ship the same file keep one copy. A body is never shared between projects, and a file always names a body its own project holds. A deploy is stored in one transaction with the move of the live pointer, so a visitor sees all of one deploy or all of the other, and an upload that fails halfway leaves nothing. Every deploy is kept; nothing limits how many. A deleted project's site rows and bodies go with it, in the transaction that marks it deleted.

## Routes

Every route is behind the access token and the organization check of `spec/projects.md`: another organization's project and an unknown ref are 404. Every route also needs the project to be `healthy` and answers 409 otherwise.

| Route | Answer |
|---|---|
| `GET /platform/projects/{ref}/site` | 200 `{"url", "live": <number or null>, "deploys": [...]}`, newest first, at most 100 deploys |
| `POST /platform/projects/{ref}/site/deploys` | the body is a gzipped tar, `Content-Type: application/gzip`; 201 with the deploy and `"url"` |
| `POST /platform/projects/{ref}/site/rollback` | body empty, `{}` or `{"number": n}`; 200 with the deploy now live and `"url"` |

A deploy in a list is `{"number", "created_at"` (RFC 3339), `"created_by"` (an email or null), `"files", "bytes", "live"}`.

`rollback` without a number moves to the highest deploy below the live one. It is 404 when the deploy does not exist ("deploy 7 does not exist", "there is no deploy before 1"), and 409 when the named deploy is live already ("deploy 2 is live already") or when nothing is live ("nothing is live yet"). A rollback moves one row: nothing is copied and nothing is rebuilt, so it is visible on the next request.

Both writes check the project's status again inside the transaction, under the project's lock: the route checked it when the request arrived, and an upload takes minutes, so a deploy that would land on a project that became `deleting` or `deleted` is refused with 409 instead of leaving bodies nobody removes.

The audit log gets `site.deployed` with the number, the files and the bytes, and `site.rolled_back` with `from` and `to`. Nothing else about a deploy reaches the log.

## What an upload may hold

One gzipped tar of the built folder itself: `index.html` has to be at its root. The limits are ours, and keep the platform database in proportion to a handful of apps:

| Limit | Value |
|---|---|
| the compressed body | 100 MiB |
| the unpacked archive | 100 MiB |
| everything else gzip produces: headers, PAX records, padding | 24 MiB on top |
| one file | 25 MiB |
| files in a deploy | 5000 |
| a path | 1024 bytes |

A refusal is 400, or 413 for a size, and its message names the path. The rules, which are `internal/siterules` so the API and the CLI apply the same ones:

- directories are skipped; anything else that is not a regular file is refused (a symlink, a device, a hard link);
- a leading `./` is dropped;
- a path that is absolute, not valid UTF-8, longer than 1024 bytes, holds a backslash or a control character, or has an empty, `.` or `..` segment is refused;
- so is a segment starting with `.` other than a first segment `.well-known`, the top-level folder `_sibilla` (the platform's own), and a path that appears twice;
- a truncated or corrupt archive is refused, and so is data after its end beyond the padding tar writes.

The body is spooled to a temporary file, which is removed always, before the database transaction starts: a slow client holds no connection, and a spool that cannot be written is our 500, not the client's 400.

The archive is then walked twice, from the spool. The first walk checks every entry and takes each file's digest, holding one file at a time. The second is the store asking for the bodies it does not hold yet, one at a time, in archive order: nothing keeps the whole archive in memory. Every byte that comes out of gzip is counted, so an archive of directory entries or long headers, which compresses a thousand times, stops at the limit with 413 rather than being walked for as long as it can be padded. The compressed body is bounded separately as it arrives, so a client cannot fill the disk with it either.

## How a path is found

In order, and nothing to configure:

1. the file itself;
2. `path/index.html`, answered with a 308 to the trailing slash and the query kept, so a relative link inside the page resolves inside it;
3. `path.html`;
4. the deploy's own `404.html`, with status 404, when the deploy has one;
5. for a navigation, `/index.html` with status 200, so a single-page app answers its own routes;
6. otherwise the platform's own 404 page.

A navigation is a request whose `Accept` header contains `text/html`. A script, an image or a fetch that finds nothing gets a 404 rather than the app's shell. A path under `_sibilla` is never served out of a deploy and never falls back. A path under `.well-known` is served when the deploy holds it and is a 404 when it does not: it never becomes the app's shell nor the deploy's own `404.html`.

The redirect can never leave the host: the path is cleaned before it is used, so `//evil.example/..` is a path on this host and not a `Location` a browser reads as another host. The `Location` is the escaped path, so a folder named `a?b`, `a#b` or `50% off` redirects to that folder and not to another address. A 308 is cached for good by a browser, so it carries the same `Cache-Control` and `X-Content-Type-Options` a file does and a later deploy is not stuck behind it. A percent-encoded slash, a backslash and a NUL find nothing rather than erring. A percent-encoded path, a name with spaces and a name with non-ASCII letters work.

The same 404 answers a ref that does not exist, a project with no live deploy and a project that is `deleting` or `deleted`: one small HTML page, `Cache-Control: no-store`. Every other status is served, `upgrading` included, so an upgrade does not take a site down.

## The response

| Header | Value |
|---|---|
| `Content-Type` | from a table of our own, since the image has no system table: web types, fonts, images, media, `webmanifest`, `wasm`, `map`; text types carry `charset=utf-8`; `application/octet-stream` otherwise |
| `ETag` | the quoted SHA-256 of the file |
| `Cache-Control` | `public, max-age=0, must-revalidate` (`no-store` on the platform's own 404) |
| `X-Content-Type-Options` | `nosniff` |
| `Content-Length` | the file's size, or the range's |

`If-None-Match` is answered with 304, and `Range` is honoured. A body is fetched 256 KiB at a time and the reader keeps that chunk for the smaller reads `io.Copy` makes, so a 25 MiB file costs one chunk of memory and about a hundred queries, not eight hundred. A client that goes away stops the queries, which carry the request's context. A 404 is always a whole 404: the deploy's own `404.html` is never a 304 and never a range of it, and the answer carries no `ETag`. Every file is revalidated on each use, so a rollback is visible on the next request. Traefik compresses.

`GET` and `HEAD` only: anything else is 405 with `Allow: GET, HEAD`. Errors are logged; requests are not.

## The auth default

A project whose owner set no auth URLs has its site address as `site_url`, and the site and the project URL in the allow list (`<site>/**`, `<project URL>`), so a sign-in link from the site lands back on it with nothing to set. Stored settings are untouched. The migration that adds the tables bumps the auth revision of every project that is not deleted, so the reconciler brings each existing project to the new default.

## Sites of projects without a backend (planned)

Planned, not built: decision 0026 is the design, `spec/projects.md` has the project's side. Nothing in this section is true of the code yet.

### The site in every status

The site routes (`site`, `site/deploys`, `site/rollback`, `site/domains`) answer for a project in any status but `deleting` and `deleted`, where today they need `healthy` (`siteProject` in `cmd/sibilla-api/sites.go`, and the checks under the lock in `internal/store/sites.go` and `internal/store/domains.go`). A project that has no backend, is getting one, is losing one or failed to get one deploys, rolls back and gains domains like a healthy one. Serving is unchanged: `LiveSiteFor` already serves every status but those two.

### The second host of the site's Ingress

The site's own Ingress is built (above). While the project is `no_backend`, it gains a second host, `<ref>.<domain>`, in its rule and in its `tls` entry. A status change writes the Ingress at once as well, so `<ref>.<domain>` leaves the site's Ingress as soon as a backend is asked for and before the project's own Ingress claims it, and comes back as soon as the backend is gone. Two Ingresses never name the same host. The admission policy then allows that second host, exactly the ref under `.<domain>`, and nothing else.

### The answer on `<ref>.<domain>`

A request whose host is `<ref>.<domain>`, for a 20-letter ref, is the API's address of a project with no backend. `serve-sites` answers it whatever the method and the path:

- `OPTIONS` with 204, `Access-Control-Allow-Origin: *`, `Access-Control-Allow-Methods` and `Access-Control-Allow-Headers` naming what the request asked for, so a browser lets the real request go;
- anything else with 503, `Content-Type: application/json`, `Cache-Control: no-store`, `Access-Control-Allow-Origin: *`, and `{"code": "no_backend", "message": "project <ref> has no backend"}`; for a project that is `creating`, which can meet this host for the seconds before the Ingress changes, the message says the backend is coming up.

The status is read on each request with the server's read-only session, like a site's. A ref that is not a project, or one that is deleting or gone, gets the platform's 404 as today. This is the only host that is not a site's that `serve-sites` answers, and the only place it takes a method other than `GET` and `HEAD`.

supabase-js should turn that 503 into an error that carries the message, from REST, auth and `functions.invoke` alike: not verified here, the second task of decision 0026's plan checks each client in the e2e suite and writes down what it shows. Realtime opens a WebSocket, which this answer refuses, and retries on its own schedule.

### Removed with the project, kept with the backend

A deleted project's site rows go in the transaction that marks it deleted, as today. A removed backend touches none of them: the deploys, the bodies, the live pointer and the domains stay.

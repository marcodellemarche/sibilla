# 0026: Projects that are only a site

Date: 2026-11-28. Status: proposed by the designer of task 061, for Marco to decide the open questions at the end.

## Decision

- **One project, a backend that comes and goes.** A project is its ref, its name, its organization, its site, its custom domains and who may reach it. The backend (the namespace, the operator's Helm release, Postgres, auth, PostgREST, Realtime, Storage, Studio, the functions runtime) is something a project has or does not have. A project can be created without one, get one later, and lose it again, and its ref, its site address, its domains and its deploys never change through any of it.
- **One status column, two new values.** The store's `status` keeps describing the backend while the project is live, and the project itself once it goes away. It gains `no_backend` (the project is live, nothing runs in the cluster for it) and `removing_backend` (the reconciler is taking the stack down, the project stays). The Management API publishes them as `INACTIVE` and `PAUSING`, two values of its own status enum: `INACTIVE` is the one the official CLI's `link` already refuses with a clear message.
- **The site never waits for the backend.** The site routes (deploys, rollback, domains) work in every status but `deleting` and `deleted`, and the sites server already serves every status but those two (`LiveSiteFor` in `internal/store/sites.go`). A project that is coming up can take a deploy.
- **The site gets a certificate of its own.** Every live project gets one Ingress in `sibilla-system`, written by the reconciler like a custom domain's (decision 0023), that names `<ref>.site.<domain>` and asks the install's issuer for its certificate. Today that name is on the certificate of the project's own Ingress, in the project's namespace (`internal/engine/values-project.yaml.tmpl`), which a project without a backend does not have.
- **An absent backend answers.** While a project has no backend, the same Ingress also names `<ref>.<domain>` and sends it to the sites server, which answers every method there with 503 and a JSON body that says the project has no backend, with the CORS headers a browser needs to read it. supabase-js should then get an error with that message instead of a TLS failure or a hang (to be checked in the e2e suite).
- **Adding a backend is a create on the same ref.** The row moves to `creating` and the reconciler installs the stack exactly as for a new project. The keys are born then; the site address, the domains, the deploys and the sign-in addresses stay.
- **Removing a backend is a delete of the stack, not of the project.** It needs the project's name typed back, takes a final copy of the database first, then removes the namespace and every row that belonged to the stack. The site, the domains, the deploys and the sign-in settings stay. The project ends in `no_backend`.
- **The final copy is the backup archive, closed.** With backups on (decision 0024), the removal forces a WAL switch, waits for the spool to reach S3 and for `wal-g wal-verify integrity` to say `OK`, and records that it did before anything is deleted. The archive then holds the database up to its last commit and the keys, and `sibilla-api admin restore` brings it back into a new project as it does today. A new backend on the same ref writes to an archive of its own, never into the old one.
- **Our own routes for our own actions.** `POST /platform/projects/{ref}/backend` adds a backend and `DELETE /platform/projects/{ref}/backend` removes it. A create asks for no backend with `"backend": false` in the body of `POST /v1/projects`, a field the official schema does not have and the official CLI never sends.
- **The backend routes refuse in one voice.** Every route that needs the stack (keys, signing keys, auth config, storage and pooler config, login roles, secrets, types, SQL, migrations, functions, Studio, backups) answers 409 with one message naming the project and how to add a backend.

## Why

- The owner's direction is one project identity. Everything a site needs is already keyed by the project's ref in the platform database (`site_deploys`, `site_files`, `site_bodies`, `project_sites`, `site_domains`) and served by `sibilla-sites`, which needs no namespace. So a project without a backend is mostly the absence of work: no row in `creating`, no Helm release.
- One status column keeps every reader as it is. The sites server, the domain sync (`internal/store/domains.go`, "not in deleting, deleted"), `install.sh`'s wait (`scripts/install.sh`, the query on `creating`, `deleting`, `upgrading`), the console's `healthy()` and the CLI's status words all read that one column. Two columns would be cleaner on paper and would change all of them, while the Management API publishes one status anyway.
- `INACTIVE` is what the official tools already understand. The pinned CLI 3.2.0's `link` reads `GET /v1/projects/{ref}` and, on `INACTIVE`, stops with `project is paused` and a suggestion to open the dashboard (found in the strings of the pinned linux-amd64 binary, the one `sibilla` downloads and checks by SHA-256). On any other status but `ACTIVE_HEALTHY` it prints a warning and goes on, into routes that fail one by one.
- The site's certificate has to outlive the backend. With Let's Encrypt there is no wildcard (HTTP-01, decision 0018), and the only certificate that names `<ref>.site.<domain>` is the project's own, which goes with the namespace. Giving every project the site's Ingress, not only the ones without a backend, means adding and removing a backend never touches the site's certificate.
- Answering on `<ref>.<domain>` is what turns "a crash or a hang" into a message. Without it, a browser asking a project with no backend meets Traefik's default certificate (the platform's, which does not name the host) and supabase-js gets `Failed to fetch` with nothing to read.
- The archive is already the copy the platform knows how to verify and restore. A `pg_dump` would be a second format, a second tool in a pod and a second restore path. The archive is restorable to the second with the keys, which a dump is not.

## Alternatives considered

- **A separate "site" kind, with no path to a backend.** Its own table and refs, or projects of a different type forever. It is simpler on day one, but moving a site into a project later changes its address, its domains and its deploys' owner, and every site route and table would need a second key. The owner wants the path to a backend.
- **A backend that is always there, scaled to zero.** It keeps the data and the keys, so adding it back is instant. But the operator owns the Deployments and puts the replicas back, the volume and the namespace stay (the disk is not saved), nothing wakes a stack on the first request (that is an activator like Knative's, which we do not have), and every platform move still runs Helm on it. It saves memory and nothing else, at the cost of a component.
- **The official `pause` and `restore` routes.** The pinned CLI's generated client defines `POST /v1/projects/{ref}/pause` and `POST /v1/projects/{ref}/restore` (same binary; no command of the CLI was found calling them). On the hosted platform a paused project keeps its database. Ours is gone after a removal, so serving `pause` for it would tell a tool that its data is safe when it is not. A real pause, with the data kept, can come later on top of this same state machine.
- **Two status columns, one for the project and one for the backend.** Cleaner, and rejected for the reason above: every reader changes and the API still publishes one value.
- **A `pg_dump` file as the final copy.** Portable, and loadable into any Postgres. It is listed below as an open question, because the archive covers restoring and a dump only covers leaving.

## Consequences

- Every live project gets one more Ingress and, with an issuer, one more certificate: two per project while it has a backend, until the project's template stops naming the site host (the plan's first task does both). Each is one Let's Encrypt certificate, counted against the 50 a week of the platform's registered domain.
- The API's account writes a second shape of Ingress in `sibilla-system`, so decision 0012 and the admission policy of decision 0023 get an update: a name `sibilla-site-<ref>`, hosts that are exactly `<ref>.site.<domain>` and `<ref>.<domain>` for a 20-letter ref, `sibilla-sites` on port 80 as the only backend, and its own Secret.
- `serve-sites` answers a host that is not a site's for the first time, and a method other than `GET` and `HEAD` there.
- A site built with a backend's keys stops working against a new backend: the keys are new, and the site has to be built and deployed again.
- The old archive of a removed backend stays in the bucket for good: retention runs in the sidecar (`docs/spec/projects.md`, Backups), and the sidecar went with the stack. The same is true today of a deleted project.
- Realtime has no message to give: a WebSocket to a project with no backend is refused, and realtime-js retries on its own schedule.
- The 5432 router keeps no state and reads no database (decision 0013), so `psql` with a password against a project with no backend gets a closed connection, not a Postgres error. The CLI does not get that far: it asks for a login role first, which answers 409.

## Plan

Each task is one reviewable change, in this order. The numbers are given when each brief is written.

1. **The site's own Ingress.** Every live project gets `sibilla-site-<ref>` in `sibilla-system` with its site host and, with an issuer, its certificate; the reconciler keeps the set in line with the database like the domain Ingresses; the admission policy allows that shape and nothing more; the project's template stops naming the site host, through the next platform move. Acceptance: on the local environment every existing project's site keeps a valid certificate across the move, and the policy refuses each wrong shape in the e2e suite.
2. **Projects without a backend.** The two statuses and their migration, `"backend": false` on create, the one 409 on every backend route, the site routes in any live status, the reconciler leaving `no_backend` alone, `INACTIVE` and `PAUSING` in the API, and `<ref>.<domain>` answered by the sites server while there is no backend. Acceptance: a project created without a backend has no namespace, deploys and serves its site with a valid certificate, the official CLI's `link` stops with its paused message, and supabase-js reads the 503's message.
3. **Adding a backend.** `POST /platform/projects/{ref}/backend`, the deadline counted from the add, the applied revisions set to the current ones and the sync token row cleared in the same transaction. Acceptance: in the e2e suite a site-only project with a live deploy and a custom domain gets a backend, its site address and deploys are unchanged, and the CLI links, pushes a migration and deploys a function.
4. **Removing a backend.** `DELETE /platform/projects/{ref}/backend` with the name, the closed archive recorded before the delete, the backend's own archive path, the stack's rows dropped, Studio sessions ended, `install.sh` waiting for `removing_backend`. Acceptance: in the e2e suite a removed backend leaves the site serving throughout, `admin restore` brings its last commit back into a new project, and a second backend on the same ref has new keys and an archive of its own.
5. **The console.** The switch in the new project dialog, the menu and pages of a project without a backend, Add backend, Remove backend, the two new status words in the design system. Acceptance: the console's e2e files create a site-only project, deploy to it, add and remove its backend, at 390 px and in both color schemes.
6. **The CLI.** `sibilla create`, `sibilla backend`, `add` and `remove`, `sibilla link` for a project with no backend, the status words. Acceptance: the e2e suite does the whole life of a site-only project through `sibilla` alone.

## Decided by Marco (2026-11-28)

- Without backup settings a removal is allowed when the person says so explicitly (`"without_copy": true`, and the dialog says the data is lost); with backups on, the final copy is required.
- The closed and verified archive is the final copy; no `pg_dump` file.
- `max_projects` counts backends, not projects: a project with no backend does not count.
- Function code goes with the backend; the sign-in addresses and the mail stay.
- The status word is `site only`, in the success color.
- `<ref>.<domain>` answers a clear 503 for a project with no backend, with its own certificate.
- A backend that never became healthy (coming up or failed) is removed without a final copy: it never served a request (2026-11-29).
- Before the final copy is closed, the platform stops every way of writing to the database, so no acknowledged write is lost (2026-11-29, task 071).

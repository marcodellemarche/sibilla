# 037: Site deploys on the platform

## Goal

The platform takes a built static site as one upload, serves it over HTTPS on `<ref>.site.<domain>`, keeps every deploy and goes back to an earlier one at once. A sign-in from that site works with no auth setting to make. The `sibilla deploy` and `sibilla rollback` commands are the next task; here the routes are driven with `curl`, Go tests and the e2e suite.

## Context

Read `docs/decisions/0020-site-deploys.md` first: it is the design, and this brief only adds the details. Where the two disagree, stop and say so.

- The platform API is `cmd/sibilla-api`: routes in `server.go`, the project checks in `projects.go` (`projectForUser`), functions in `functions.go` as the model for uploads, auth settings in `authconfig*.go`. The same binary already has a second mode, `functions-sync` (`main.go`, `functions-sync.go`).
- State is `internal/store` (migrations in `internal/store/migrations/`, audit rows in the same transaction, `lockProject`, `requireMember`). `store.Open` applies the migrations; the sites server must not.
- The engine is `internal/engine`: `Host`, `StudioHost`, `PublicURL` in `engine.go`, the Ingress `tls` hosts in `values-project.yaml.tmpl`, which `deploy/dev/values-project.yaml` mirrors (a test compares them).
- Manifests: `deploy/platform.yaml` and `deploy/https.yaml`, filled by `scripts/manifests.sh`. Traefik is the one k3s v1.37.2+k3s1 ships. `scripts/install.sh` polls Traefik's `tlsstores.traefik.io` CRD because `kubectl wait` fails at once on a CRD with no status; any other Traefik CRD we start using is polled the same way there.
- The wildcard Ingress to copy is `sibilla-studio` in `deploy/platform.yaml`.

## Scope

1. **Store.** Migration `0006_sites.sql`: deploys keyed by `(project_ref, number)` with who made them, when, file count and total bytes; their files (path, SHA-256, size); bodies keyed by `(project_ref, sha256)`, `bytea` with storage `external` (so `substring` reads only the part it needs); one row per project naming the live deploy. Foreign keys throughout, and a check on paths like the one in `0003_functions.sql`. The same migration adds 1 to `auth_revision` of every project that is not deleted (item 6). Operations, each with its audit event in its transaction: create a deploy and make it live (`site.deployed`; numbers start at 1 and never repeat, under the project lock), roll back (`site.rolled_back`, with from and to), read a project's site and its latest 100 deploys. `MarkProjectDeleted` also removes the project's site rows and bodies.

2. **Routes** on the API, with the same token and project rules as the functions routes (another organization's or an unknown project 404, not healthy 409):

   | Route | Answer |
   |---|---|
   | `GET /platform/projects/{ref}/site` | 200 `{"url", "live": <number or null>, "deploys": [...]}`, newest first. A deploy is `{"number", "created_at" (RFC 3339), "created_by" (email or null), "files", "bytes", "live"}` |
   | `POST /platform/projects/{ref}/site/deploys` | the body is a gzipped tar, `Content-Type: application/gzip` (anything else is 415); 201 with the deploy and `"url"` |
   | `POST /platform/projects/{ref}/site/rollback` | body empty, `{}` or `{"number": n}`; 200 with the deploy now live and `"url"`. Without a number it is the highest number below the live one. 404 when there is no such deploy, 409 when it is live already or nothing is live, each with a message that says which |

   Upload rules, each refusal a 400 (413 for the sizes) naming the path: at most 100 MiB compressed, 100 MiB unpacked, 25 MiB per file, 5000 files. Directories are skipped; anything else that is not a regular file is refused. A leading `./` is dropped; a path that is absolute, not UTF-8, longer than 1024 bytes, holds a backslash or a control character, or has an empty, `.` or `..` segment is refused. So is a segment starting with `.` other than a first segment `.well-known`, the top-level folder `_sibilla` (reserved), and a path that appears twice. `index.html` at the root is required, with a message that says to upload the built folder itself. A truncated or corrupt archive, and data after its end beyond tar padding, are refused. The compressed body is spooled to a temporary file (removed always) before the database transaction starts, so a slow client holds no connection; unpacked data is never held whole in memory, one file at a time at most. A compressed bomb stops at the limit, it is not unpacked first.

   The audit of a deploy names its number, files and bytes, nothing else.

3. **`sibilla-api serve-sites`**: takes `SIBILLA_DATABASE_URL`, `SIBILLA_LISTEN_ADDR` and `SIBILLA_PROJECT_DOMAIN` only. Its pool is bounded and its sessions are read-only (`default_transaction_read_only` as a connection parameter). `GET /healthz` on any host that is not a site host answers `ok` when the sites tables can be read, 503 otherwise, so it is not ready before the API has migrated. Routing is by `Host`, parsed as strictly as `studioRef` (share one function; hosts compare case-insensitively).
   - `GET` and `HEAD` only, 405 with `Allow` otherwise.
   - A project with no live deploy, one that is `deleting` or `deleted`, and a ref that does not exist get the same 404 with one small plain HTML page.
   - The lookup order of decision 0020. A path that is not found under `.well-known/` or `_sibilla/` never falls back. A navigation is a request whose `Accept` contains `text/html`. The redirect to the trailing slash is 308, keeps the query, and can never leave the host (`//evil.example/..` as a path must not become a `Location` a browser reads as another host). `/index.html` is served as it is. Percent-encoded paths and names with spaces or non-ASCII letters work; a NUL or an encoded slash finds nothing rather than erring.
   - The response: `Content-Type` from a fixed table in our code (the image has no system table; web types, fonts, images, media, `webmanifest`, `wasm`, `map`; text types with `charset=utf-8`; `application/octet-stream` otherwise), `ETag` the quoted SHA-256, `Cache-Control: public, max-age=0, must-revalidate` (`no-store` on our own 404), `X-Content-Type-Options: nosniff`, `Content-Length`, `If-None-Match` answered with 304, `Range` honoured (`http.ServeContent` over a reader that fetches 256 KiB at a time, so a 25 MiB file and a slow reader cost one chunk of memory, and no connection is held while the client reads).
   - One request reads one deploy: the live pointer is read once.
   - `ReadHeaderTimeout` and `IdleTimeout` are set. Errors are logged, requests are not.

4. **Manifests.** A `sibilla-sites` Deployment (the API image, argument `serve-sites`, no mounted service account token, non-root, read-only root file system, no added capabilities), its Service, and an Ingress for `*.site.<domain>` with Traefik's `compress` middleware (a `Middleware` resource and the Ingress annotation). `scripts/env.sh` and `scripts/install.sh` wait for it, `make env-status` has its line, `make env-api` restarts it, and an existing install that is upgraded gets it. Check in the pinned Traefik's documentation and source what its entrypoint read timeout does to an upload that takes longer than it (the default is 60 s in Traefik 3): the `websecure` entrypoint must let an upload of 10 minutes through, set in `deploy/https.yaml` if it does not already.

5. **Certificates.** The project's Ingress asks for the site host too. The `--tls-cert` check in `install.sh`, the VM's certificate (`scripts/vm.sh`) and `docs/install.md` gain `*.site.<domain>`.

6. **The auth default.** With no stored settings, `site_url` is the site address and `uri_allow_list` is `<site address>/**,<project URL>`. Stored settings are untouched. The reconciler applies the bumped revision of existing projects with no change of its own, and that same upgrade gives their Ingress the site host; check that a project in `creating` while the migration runs also ends with nothing pending.

7. **Go tests** next to the code, against the real Postgres of `internal/pgtest` where the store is involved: every upload refusal, a deploy that fails halfway leaves nothing, two concurrent deploys get two numbers, the body shared by two deploys is stored once and a project never reads another's, rollback and its refusals, deletion removes the bodies, the lookup table (one table-driven test covering each rule and each refusal), the headers, a range, a 304, the redirect that cannot leave the host, the host parsing, the auth default and that the reconciler applies it.

8. **e2e**, `e2e/test/sites.test.ts` on the suite's shared project, the archives built with `tar` in a temporary directory:
   - before any deploy the site answers 404, and `GET .../site` says `live: null`;
   - a deploy of a small single-page app answers 201; the address it returns serves `index.html`, a script with its type, a deep link with `Accept: text/html` (200, the index) and a missing script (404), all over HTTPS with the local CA and no other TLS setting;
   - a text file large enough comes back with `Content-Encoding: gzip` when asked and the bytes are equal;
   - a second deploy is visible on the next request, the first one's own file is gone; `rollback` brings the first back on the next request; a second `rollback` is 409 or 404 as the rule says; `rollback` to number 2 goes forward again;
   - while deploys alternate, a reader polling two files that hold the same version marker never gets an answer that is neither version, nor an error;
   - an archive with `../x`, one with a symlink and one without `index.html` are each 400, and the live site does not change;
   - another organization's user gets 404 on the three routes;
   - a magic link asked for through supabase-js **with no `emailRedirectTo`** lands on the site address with an `access_token`, and with `emailRedirectTo: <site>/welcome` on that page. Adjust `auth-config.test.ts` to the new default.
   It leaves the project usable for the files after it.

9. **Docs.** A new `docs/spec/sites.md` (routes, rules, limits, lookup, headers), `docs/spec/projects.md` (auth default), `docs/architecture/overview.md` (the component, the host), `docs/install.md`, `docs/testing.md`, and the `<site address>` in `docs/design/system.md` (and its preview, if it repeats it) becomes the real host shape.

## Out of scope

- The `sibilla` CLI and the console.
- `_headers`, `_redirects`, custom domains, previews, builds, deleting a deploy, a quota on kept deploys, compression other than Traefik's.
- Giving the site its project's URL and key at run time.
- New Go dependencies, new images, changes to upstream images or charts.
- `docs/status.md`, `docs/handoff.md`, `docs/backlog.md` (the planner's).

## Acceptance criteria

- [ ] `make check` and `make check-selftest` pass.
- [ ] `make e2e` passes on an environment created with this branch, every earlier test included.
- [ ] An upload slowed to take more than 70 s (`curl --limit-rate`) succeeds on the local environment; the same on the Traefik setting before your change, if you had to change it, is cut. Paste both.
- [ ] `kubectl -n sibilla-system auth can-i` is not needed: the sites pod has no token file (`ls` of the mount in the pod spec, paste the relevant lines of `kubectl get pod -o yaml`).
- [ ] Deliberate breaks, each reverted, each failing a named test: the live pointer moved outside the transaction before the files are written; the fallback given to every request; the tar limit counted on compressed bytes only; the symlink accepted; the auth default left at the project URL.
- [ ] `make env-down` is not run; leave the environment up.

## Verification

```bash
make check
make check-selftest
make env-up
make e2e
```

This host has 2 cores and 11 GB of memory; `make env-up` takes about 20 minutes and needs 25 GB free on `/` before it starts (check `df -h /`; stop and say so if there is less). Do all the Go work with its tests first, then `make env-up` once, then `make env-api` for later changes. The planner reruns everything from scratch twice after you, so run each long command once. Never run a global Docker prune. Never touch the containers `app-server-1`, `app-postgres-1`, `app-caddy-1` or the GitHub Actions runner. Never use a throwaway change to a running cluster as the way something works: the manifests are the way.

## Report

What was built, what was not; what Traefik's read timeout does, with the source you opened; the pasted evidence above; which test failed on each deliberate break; anything upstream that did not behave as this brief says; every choice you made that the brief leaves open.

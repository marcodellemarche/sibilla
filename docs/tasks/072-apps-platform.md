# 072: Apps on the platform

## Goal

A project's site can be served by a container image its owner built: a deploy names an image, the platform runs it fenced in a namespace of its own, and `sibilla-sites` proxies the site's host and custom domains to it. This is step 1 of the plan in decision 0027.

## Context

- Decision 0027 (`docs/decisions/0027-apps.md`) is the source. Read all of it before starting; where this brief and the decision disagree, stop and say so.
- Sites today: decision 0020, decision 0023, decision 0026 and `docs/spec/sites.md`. The deploy history (`site_deploys`, `project_sites`), the routes (`cmd/sibilla-api/sites.go`, `site-upload.go`), the server (`cmd/sibilla-api/serve-sites.go`, `serve-sites-file.go`) and the site Ingress (`site-ingress.go`).
- The cluster permissions and their admission policies: decision 0012 (read every update) and `deploy/platform.yaml`. The engine is `internal/engine`; how it creates and labels a project namespace is `ensureNamespace` and `ProjectNamespace` in `engine.go`. The fence of task 071 (`internal/engine/fence.go`) is a NetworkPolicy example.
- The reconciler (`cmd/sibilla-api/reconciler.go`) keeps the cluster in line with the database every 5 s; the app must be reconciled the same way, so a deleted Deployment or a changed Secret comes back.
- First real user: a Next.js 16 standalone app (`node server.js` on port 3000) that uses Draft Mode cookies, a POST webhook calling `revalidateTag`, redirects by `Host`, `next/image` and streamed responses. Keep that case working in the e2e test with a small image of your own.

## Scope

1. **Image deploys.** `POST /platform/projects/{ref}/site/deploys` also accepts a JSON body `{"image": "<reference>", "port": 3000, "memory_mib": 512}` (port and memory optional, defaults 3000 and 512). The platform resolves a tag to a digest through the registry's API with the project's pull credentials if any (a Go library such as `github.com/google/go-containerregistry`, pinned), and stores the digest on a new deploy row kind. A reference that does not resolve is 400 with the registry's reason. The deploy is created in state `pending`; the live pointer moves only when the app is ready (below). File deploys stay exactly as they are. Rollback to an image deploy runs that image again; rollback to a file deploy removes the app.
2. **The app's namespace and fence.** `sibilla-app-<ref>`, labelled `sibilla.dev/app=true` and `pod-security.kubernetes.io/enforce=restricted` (pinned version label too). Inside: one Deployment (1 replica, `maxUnavailable: 0`, the image by digest, the port, a TCP readiness probe, memory request and limit, a small CPU request, `automountServiceAccountToken: false`, a security context that meets `restricted`), one Service, one Secret of variables, an image pull Secret when the project has credentials, and a default-deny NetworkPolicy that allows ingress only from `sibilla-sites` pods and egress only to DNS (kube-dns) and to addresses outside the cluster's pod and service ranges, the node addresses and `169.254.169.254`. The app must still reach its own project's public API address: find how on k3s with Traefik and ServiceLB, and test it.
3. **Permissions.** A new ClusterRole bound per app namespace by the engine (as `sibilla-project` is), the namespace create and delete extended to `sibilla.dev/app=true`, and the admission policies extended so the account can act only in namespaces with that label and cannot create a pod spec that breaks the fence (Pod Security does most of it). Update decision 0012 with a short "Update, task 072" section.
4. **Readiness and failure.** The reconciler watches a pending deploy: ready within 5 minutes moves the live pointer in one transaction; otherwise the deploy is `failed` with a reason (image pull error, crash loop with the last 20 log lines, not ready) and the previous deploy keeps serving. `GET` of a deploy shows `kind`, `image`, `state` and `reason`.
5. **The proxy.** In `serve-sites`, a host whose live deploy is an image is proxied to `http://app.sibilla-app-<ref>.svc:<port>`: any method and body, streaming without buffering, WebSocket upgrades, the original `Host` plus `X-Forwarded-For`, `-Proto`, `-Host`. Headers and status from the app pass through. An app that is not answering gives a 502 page. `sibilla-sites`'s own NetworkPolicy, if any, and the app's fence must let exactly this through. The sites server keeps its read-only database session and no Kubernetes account: it finds the port in the database.
6. **Variables.** `GET /platform/projects/{ref}/app/env` (names and `updated_at`, never values), `PUT /platform/projects/{ref}/app/env` with `{"set": {"NAME": "value"}, "unset": ["NAME"]}`. Names are shell variable names; a total size limit. Applied to the Secret, and the app restarts (a checksum annotation).
7. **Pull credentials.** `PUT /platform/projects/{ref}/app/registry` with `{"registry", "username", "password"}`, `DELETE` to clear, `GET` returns registry and username only.
8. **Logs.** `GET /platform/projects/{ref}/app/logs?tail=200&previous=false`, plain text from the app's container.
9. **Limits.** `memory_mib` up to the install setting `max_app_memory` (MiB, default 2048), 400 above it. Wherever install settings are defined and documented, add it.
10. **Lifecycle.** Deleting a project removes its app namespace. A project's backend being added or removed does not touch the app. Upgrading the install (`install.sh --upgrade`) keeps apps running.
11. **Audit.** `site.deployed` keeps working for image deploys (with the image); `app.env_changed` (names only) and `app.registry_changed`.
12. **Tests.** Unit tests for the routes, the validation, the proxy (methods, streaming, upgrade, headers, 502), the deploy states and the reconciler. One e2e test file `apps` that builds a tiny image locally, imports it into the cluster's registry path the local environment already uses for its own images (or serves it from a throwaway registry inside the test), deploys it, checks the proxy over the site host and a custom domain, a POST, a cookie, a redirect by host, a variable, the logs, a failing image that leaves the previous deploy live, rollback to files and back, and that the app cannot reach the platform database's Service nor the API's.
13. **Docs.** A new `docs/spec/apps.md` (what a client and an operator see: routes, states, the fence, limits, what an image must do: numeric non-root `USER`, listen on `0.0.0.0:<port>`); `docs/spec/sites.md` points to it where the live deploy is an image; `docs/architecture/overview.md` gains the app namespace.

## Out of scope

- The `sibilla` CLI, the console, the deploy GitHub action (steps 2 to 4 of the plan).
- Building images anywhere. Persistent volumes. More than one replica. A registry in the install.

## Acceptance criteria

- [ ] An image deploy runs fenced in `sibilla-app-<ref>`, goes live only when ready, and its site host and custom domains are proxied to it, as the scope says.
- [ ] A failing image leaves the previous deploy serving, with a reason on the failed one.
- [ ] The app cannot reach cluster addresses; it can reach the internet and its project's public API.
- [ ] The API's account cannot create or change anything in a namespace without `sibilla.dev/app=true`, nor a pod that breaks `restricted` (shown by tests against the admission policy where the e2e already does that for domains).
- [ ] `docs/spec/apps.md` exists and decision 0012 has its update.
- [ ] `make check` passes.

## Verification

Run only:

```sh
make check
```

Do not run `make e2e`, `make upgrade-test`, `make box-e2e`, `make vm-e2e` or `make env-up`: the planner runs the slow suites once, after the merge. Write the `apps` e2e file so it is ready for that run. Work on the branch `task/072-apps-platform`, commit in small steps with plain imperative subjects and no trailers.

## Report

What was done, the routes and their answers, how the app reaches its project's public API, what the NetworkPolicy allows, what you could not verify without the cluster, and anything surprising.

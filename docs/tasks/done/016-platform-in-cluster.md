# 016: The platform API and its database run in the local environment

## Goal

`make env-up` also brings up the platform: its Postgres and the `sibilla-api` image built from this repository, running in the cluster with the permissions the engine needs, reachable at `http://api.sibilla.localhost:18000`. A bootstrap command creates the first user, organization and access token. One authenticated route, `GET /v1/organizations`, proves that a token reaches the store end to end. The project routes come in the next brief.

## Context

- Read `AGENTS.md`, `docs/testing.md`, `docs/architecture/overview.md`, decisions `0009`, `0010` and `0011`, and the packages `internal/store` (state, `Authenticate`, `SystemActor`), `internal/engine` (what the API will call next) and `deploy` (the pins embedded from `deploy/versions.env`).
- The local environment: `scripts/env.sh` with `make env-up`, `env-status`, `env-down`; k3d cluster `sibilla-dev`, Traefik ingress on host port 18000, `*.sibilla.localhost` resolves to the loopback address; images are pulled into the host's Docker and imported with `k3d image import`; Mailpit lives in namespace `sibilla-system` with an Ingress. Follow the same patterns.
- Every version is pinned once in `deploy/versions.env`. The build image (official `golang`, the exact 1.27.x tag in `go.mod` or the newest that is at least two weeks old) and the runtime base image (a distroless static image, pinned by tag and digest) go there too.
- The engine creates namespaces, installs a Helm chart that creates the operator's custom resources (group `core.supabase.io`) and an Ingress, reads secrets and pods, and deletes namespaces. Helm keeps its release records as secrets in the project namespace. The API's ServiceAccount needs exactly that, cluster-wide, and nothing more.
- What the CLI expects (`docs/research/spike-1-cli.md`): bearer tokens shaped `sbp_` plus 40 hex characters; an organization in the Management API is `{"id": "<slug>", "name": "<name>"}`, and `GET /v1/organizations` returns a list of those. Responses must match the published schema strictly.
- No secret in git: the platform database password is generated at `env-up` into a Kubernetes secret; the bootstrap token goes to a file under `.cache/local-env/` with mode 600.

## Scope

1. `Dockerfile` (or `deploy/api/Dockerfile`) building `cmd/sibilla-api` as a static binary on the pinned build image and copying it into the pinned runtime image, running as non-root.
2. `cmd/sibilla-api`: configuration from environment variables (`SIBILLA_DATABASE_URL`, `SIBILLA_LISTEN_ADDR`, and what the engine `Config` needs: project domain, public URL scheme and port, ingress class, SMTP host, port and sender). At start it opens the store (which applies the migrations) and serves:

| Route | Answers |
|---|---|
| `GET /healthz` | 200 `ok` once the store answers a ping, 503 otherwise |
| `GET /v1/organizations` | with a valid token, the organizations of the token's user as `[{"id": slug, "name": name}]`; 401 with a JSON error body for a missing, malformed, unknown, revoked or expired token |

   Requests are logged one line each (method, path, status, duration), never with the token.
3. `sibilla-api admin bootstrap --email <e> --org-slug <s> --org-name <n> --max-projects <k> --token-name <t>` (same binary, a subcommand): creates the user and the organization if they do not exist, issues a new token as that user and prints only the token on stdout. Acting as `store.SystemActor` where the store requires it.
4. `deploy/dev/platform.yaml` (or several files): in `sibilla-system`, the platform Postgres as a StatefulSet with a volume, its Service, the API Deployment with readiness on `/healthz`, its Service, an Ingress for `api.sibilla.localhost`, a ServiceAccount with a ClusterRole and binding limited to what the engine needs. Images come from `deploy/versions.env` the way Mailpit's does.
5. `scripts/env.sh`: `up` builds the API image with Docker, imports it into the node and deploys the platform after the operator and Mailpit, then waits until `/healthz` answers 200 through the ingress. `status` adds a line for the platform database and one for the API. A new subcommand and Make target `env-api` rebuilds and redeploys only the API image (for development), and `env-bootstrap EMAIL=<e>` runs the bootstrap in the API pod and writes the token to `.cache/local-env/platform-token`.
6. Tests: unit tests for the token middleware and the organizations handler against the store (with `internal/pgtest`), including each 401 case and that the token never appears in a log line. A script `scripts/platform-smoke.sh` and Make target `platform-smoke` against a running environment: bootstrap, `GET /v1/organizations` with the token returns the bootstrapped organization, without it 401, then delete the API pod and the database pod and check the same token still works after they are back (state survives restarts).
7. `docs/testing.md`: a short section on the platform in the local environment, `env-api`, `env-bootstrap` and `platform-smoke`.

## Out of scope

- Project routes, the reconciler that drives the engine, `link`, the CLI profile. Next brief.
- The console, sign-in for people, TLS, the 5432 router.
- High availability of the platform database, backups.
- Changes under `spikes/`, `e2e/` or `.github/`.

## Acceptance criteria

- [ ] From no environment, `make env-up` ends with the platform ready and `make env-status` shows the platform database and the API healthy.
- [ ] `curl -s http://api.sibilla.localhost:18000/healthz` prints `ok`.
- [ ] `make platform-smoke` passes, including the restart part.
- [ ] `kubectl auth can-i` as the API's ServiceAccount says yes to each permission the engine needs and no to something it does not need (for example `create clusterroles`); the check is part of `platform-smoke`.
- [ ] The token is never written to a log: grep the API pod's logs for it after the smoke test.
- [ ] Every image is pinned once in `deploy/versions.env`; the runtime image by digest.
- [ ] `make check`, `make check-selftest` and `make e2e` still pass.
- [ ] `make env-down` leaves nothing behind; `git status --porcelain` is empty.

## Verification

```sh
make check
make env-down; make env-up
make env-status
curl -s http://api.sibilla.localhost:18000/healthz
make platform-smoke
make e2e
make check-selftest
make env-down
git status --porcelain
```

Commit as soon as `env-up` brings the platform up once. Before you stop, run `make env-down`.

## Report

In your final message: the output of `env-status` and `platform-smoke`, the images and digests you pinned, the ClusterRole rules and why each is there, anything in this brief that was wrong, and anything surprising. Commit your work on the current branch with a short English subject. Do not push.

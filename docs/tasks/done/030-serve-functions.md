# 030: Serve deployed functions from each project's Edge Runtime

## Goal

A function deployed with the official CLI, in either mode, answers on the project's URL under `/functions/v1/<slug>`, and supabase-js `functions.invoke` reaches it. A redeploy, a `secrets set` and a `functions delete` take effect within seconds without restarting anything by hand, and `verify_jwt` is honoured per function.

## Context

- Read `AGENTS.md`, `docs/testing.md`, `docs/spec/functions.md`, `docs/spec/projects.md`, decisions 0011, 0012, 0016 and `docs/decisions/0017-serving-functions.md` (the design this task builds), `docs/research/edge-runtime.md`, and part 5 of `spikes/cli-profile/FINDINGS.md` with the spike's main service `spikes/cli-profile/fnmain/index.ts`.
- Task 029 stores every deploy in the platform database (`internal/store/functions.go`): `FunctionsForProject`, `FunctionBody` (the eszip as uploaded, `EZBR` plus brotli) and `FunctionFiles` (the `--use-api` sources under their workdir-relative paths). Secrets live in the Secret `sibilla-secrets` in the project's namespace, one key per name (`internal/engine/access.go`).
- The project chart has an `EdgeRuntime` component, disabled today in `internal/engine/values-project.yaml.tmpl` and `deploy/dev/values-project.yaml` (a test keeps the two in step). Its `pod` value is a strategic merge overlay on the operator's Deployment: containers merge by name, but `args` and `volumes` lists replace the operator's, so whatever the operator sets there has to be repeated (see how `singleDatabase.pod` does it for Postgres). Read the operator's rendered Edge Runtime Deployment in a running project (`kubectl get deploy -o yaml`) before writing the overlay, and the chart example `examples/functions-git-sync.yaml` inside `deploy/charts/supabase-project.tgz`.
- The operator 0.8.4 main service is embedded in its image, not in the chart: `docker create ghcr.io/supabase-community/supabase-operator:v0.8.4`, export it, and read the TypeScript in the `manager` binary (`strings`), or find it in the operator's source at tag `v0.8.4` (link what you read). It mounts it at `/home/deno/functions/main/index.ts` with `memory-pressure.ts` and `deno.jsonc`, and runs `start --main-service /home/deno/functions/main` with other flags you must keep.
- The operator's Envoy already routes `/functions/v1/` to the Edge Runtime when the component is enabled, with CORS and basic auth turned off on that route.
- What the stock runtime does, verified (`docs/research/edge-runtime.md` and the spike): `servicePath` serves a source directory whose root has `index.ts`; an eszip is served only through `maybeEszip` with an explicit `poolKey`; `maybeEszip` takes the plain eszip, so check whether it accepts the `EZBR` brotli form as uploaded or needs it decompressed (`github.com/andybalholm/brotli` v1.2.0 is what the spike used; adding it to the root module is fine).
- The API's image is built by `scripts/env.sh` and served from the local registry; the API knows nothing of its own image today. The API pod runs in `sibilla-system`; project pods can reach its Service inside the cluster.
- This host is arm64 with 2 cores and 11 GB. `make e2e` passes on it. The Edge Runtime image is multi-arch.

## Scope

1. The main service, in the repository (for example `deploy/functions-main/index.ts`), derived from the operator 0.8.4 one with a comment naming that source: routing, JWT checks and worker options as upstream; the function's code from the local copy the sidecar keeps (eszip through `maybeEszip`, sources through `servicePath` at the function's root, with an entrypoint at the root that imports the uploaded entrypoint if the layout needs it); `verify_jwt` per function (a function with `verify_jwt` false is called without a token; the default is true, as on the hosted platform); the pool key is slug plus version; the project's secrets added to the worker environment. An unknown or removed function is 404.
2. The sidecar: a subcommand of the API binary (`sibilla-api functions-sync`, so no new image ships) that polls the API every 2 seconds, skips the download when nothing changed, writes a new version next to the old ones, switches a manifest atomically, removes versions no manifest names, and writes the secrets. It must survive the API being down (keep serving what it has, retry) and start from an empty volume.
3. An internal route on the API for the sidecar, outside `/v1` and `/platform`, behind a per-project token the engine generates into a Secret in the project's namespace when it creates the project and the API stores only as a hash. A token reads its own project's functions and secrets and nothing else (another project's ref is 404). It never accepts a user's access token, and a user's token never works on it.
4. The engine: the `EdgeRuntime` component enabled with the image of `EDGE_RUNTIME_IMAGE` (decision 0016), our main service from a ConfigMap, the sidecar container with the API image, the token Secret, and a shared volume. `EDGE_RUNTIME_IMAGE` joins the preloaded images. The image the sidecar runs is the API's own, passed to the API by its configuration in `deploy/platform.yaml` (local environment and install alike).
5. Unit tests: the internal route (token scoping, a user token refused, the no-change answer), the sync (a new version appears only once complete, a removed function goes, secrets are written, the API down keeps the old copy), the engine values (component enabled, image pinned, flags the operator needs kept).
6. e2e, in `e2e/test/functions.test.ts` next to the task 029 tests, with supabase-js `functions.invoke` and plain `fetch` on the project URL: both functions answer after a default-mode deploy (one proves the sibling import, one the `_shared` import); a `--use-api` deploy of changed code is served within 15 seconds; `secrets set` makes a value visible to a function within 15 seconds; a function with `verify_jwt = false` in `e2e/supabase/config.toml` answers with no `Authorization` header while one with the default answers 401 without it and 200 with the anon key; `functions delete` makes the function 404 within 15 seconds.
7. `docs/spec/functions.md`: how a function is served, the internal route, the limits (poll interval, what happens while the API is down). `docs/testing.md`: the new tests. `docs/decisions/0012-api-cluster-permissions.md` if the API needs new permissions in project namespaces (ConfigMaps, for instance): say what and why.

## Out of scope

- Per-function import maps, `static_patterns`, `functions download`, `functions serve`, function logs.
- Network isolation between projects, a limit on functions per project, the console.
- The VM targets and `make dist` changes beyond what the new configuration value needs (`make dist` must still build).
- `docs/vision.md`, `docs/roadmap.md`, `AGENTS.md`, decisions 0002, 0003, 0014: do not edit them. If something there is wrong, say it in the report.

## Acceptance criteria

- [ ] `make e2e` passes twice in a row on this host with the new tests, the second on the running environment.
- [ ] Prove the redeploy test can fail: one run with the pool key set to the slug alone makes it fail; report the output.
- [ ] Prove the token scoping: a `curl` with project A's sync token on project B's internal route, and one with a user's access token, are both refused; show the commands and answers (create a second project with `make env-project-create` for this).
- [ ] Show that a sidecar restart (`kubectl delete pod` of the Edge Runtime) comes back serving the same functions with no deploy.
- [ ] No function code, secret value or sync token appears in the API's logs or the audit log (show the check).
- [ ] `make check`, `make check-selftest`, `make platform-smoke`, `make env-smoke` and `make dist` pass; `git status --porcelain` is empty; `make env-down` leaves nothing behind.

## Verification

```sh
make check
make env-down; make env-up
make env-smoke
make e2e
make e2e
make platform-smoke
make check-selftest
make dist
make env-down
git status --porcelain
```

Commit as soon as one function answers end to end, then keep committing. Write exploration into a script or a test rather than poking a kept cluster for long. Before you stop, run `make env-down`. Keep at least 5 GB free on `/` (`df -h /` before pulling images). Never prune Docker globally (`docker builder prune`, `docker system prune`, removing images you did not pull in this task). Never touch the containers `app-server-1`, `app-postgres-1`, `app-caddy-1`, their images and volumes, or the GitHub Actions runner service on this host. If you are blocked (a decision only Marco can take, a broken host), stop and write it in the report: nobody can answer questions during the run.

## Report

In your final message: the summary lines of both `make e2e` runs, where the operator's main service came from and what you changed in ours (a short diff summary), whether `maybeEszip` takes the `EZBR` form, the operator flags you had to repeat, the redeploy proof, the token proof, the restart check, the log check, anything in this brief or in decision 0017 that was wrong, and anything surprising. Commit your work on the current branch with a short English subject. Do not push.

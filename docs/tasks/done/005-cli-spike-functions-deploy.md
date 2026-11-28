# 005: CLI spike, part 5: `functions deploy` in both modes, and running what it uploads

## Goal

Prove or disprove two things. First, the unmodified official `supabase` command-line tool (CLI) 3.2.0 runs `functions deploy` against our stub in both modes: bundled locally with Docker (the default) and with `--use-api`. Second, what it uploads can be served by the unmodified upstream Edge Runtime image without the hosted platform. When this is done, `spikes/cli-profile/verify-functions.sh` runs all of it and reports per criterion. This is the last part of spike 1.

This is a spike. A clear "it does not work, and here is exactly why" is a valid result.

## Context

Parts 1 to 4 live in `spikes/cli-profile/`. Read `FINDINGS.md` first. In short: the CLI works against our stub through `profile.yaml`; `link`, `db push`, `secrets` and `gen types` pass; the CLI trusts our certificate through `NODE_EXTRA_CA_CERTS`; the npm package launches a native binary.

Facts read from the CLI source (`supabase/cli`, commit `4606333`, `apps/cli/src/commands/functions/deploy/SIDE_EFFECTS.md`) and from our phase 0 research (`docs/research/phase-0.md`), never run by us. Treat them as leads and report any that are wrong:

- Without a name, it deploys every function under `supabase/functions/`. It asks for consent (default No) before the first upload; `--yes` should cover it.
- Default mode bundles locally: `docker run` of an Edge Runtime image (it tries ECR, then GHCR, then Docker Hub), with a Deno cache volume `supabase_edge_runtime_<project_id>`. Then it creates or updates each function with `POST /v1/projects/{ref}/functions` or `PATCH /v1/projects/{ref}/functions/{slug}`, after `GET /v1/projects/{ref}/functions`. It may also call `PUT /v1/projects/{ref}/functions` (bulk update, only status 200 checked).
- The bundled body has content type `application/vnd.denoland.eszip`: the bytes `EZBR` followed by a brotli-compressed eszip. The Edge Runtime does not read that wrapper; the eszip inside is what it understands.
- `--use-api` sends `POST /v1/projects/{ref}/functions/deploy` as multipart: a `metadata` JSON part and `file[]` parts with the sources.
- `--use-api`, `--use-docker` and `--legacy-bundle` are mutually exclusive. A stopped Docker daemon falls back to `--use-api` with a warning.
- The Edge Runtime image has `start`, `bundle` and `unbundle` commands and no deploy API.

Upstream image: `supabase/edge-runtime:v1.77.9`, from the self-hosted stack `self-hosted/v0.8.4`. Run it unmodified. Record in `FINDINGS.md` which image and tag the CLI's own Docker bundler pulled, and from which registry.

Local facts: Docker 29.9.3, Go 1.27, Node 24. This machine already has Docker volumes from other projects (for example `supabase_edge_runtime_<name>`): never remove a volume or container the scripts did not create. Set `project_id` in the spike's `config.toml` to a name starting with `sibilla-spike-`, so the CLI's cache volume carries it. `<anything>.sibilla.localhost` resolves to `127.0.0.1`. The Go standard library has no brotli decoder: for this spike you may add `github.com/andybalholm/brotli` at an exact version to the module that needs it, and nothing else.

## Scope

Everything goes under `spikes/cli-profile/`.

1. Stub: the functions routes above, shaped from `https://api.supabase.com/api/v1-json`, keeping each function's metadata and uploaded bytes in memory and writing every upload to a directory given by a flag, so the script can inspect it.
2. A small Go program or stub mode that turns each upload into something the Edge Runtime can serve: for the bundled mode, strip `EZBR` and decompress; for `--use-api`, lay the uploaded sources out as a functions directory.
3. `verify-functions.sh`: one project, two functions under `supabase/functions/` (one plain `Deno.serve` that returns a fixed text, one that imports a local module from a sibling file); runs both deploy modes; prepares each upload; starts `supabase/edge-runtime:v1.77.9` on the result; calls each function over HTTP; removes every container and volume it created on exit, also on failure (including the CLI's Deno cache volume); prints one `PASS`, `FAIL` or `SKIP` line per criterion; exits non-zero if any failed.
4. `FINDINGS.md`: a part 5 section with what worked, what did not, every lead above that was wrong, every request the stub did not expect, and what a functions service in Sibilla would have to do.

## Out of scope

- Function secrets at runtime, JWT verification, the API gateway in front of functions.
- `functions serve`, `functions download`, `functions delete` beyond what `deploy` calls itself.
- Patching the CLI or the Edge Runtime image. Needing it is a finding.
- Any file outside `spikes/cli-profile/`.

## Acceptance criteria

- [ ] `verify-functions.sh` runs from a clean checkout with only Go, Node, Docker and network access to the npm registry, Docker Hub and the registries the CLI's bundler pulls from.
- [ ] Criterion A: `functions deploy --yes` in the default mode exits 0, and the stub received one upload per function with the content type and the first bytes it logged.
- [ ] Criterion B: `functions deploy --use-api --yes` exits 0, and the stub received the multipart upload with both functions' sources, including the imported sibling module.
- [ ] Criterion C: a second default-mode deploy of an unchanged function exits 0; the script prints which calls it made (update, skip or re-upload).
- [ ] Criterion D: the Edge Runtime image serves both functions from the default-mode uploads, and each HTTP call returns the expected text.
- [ ] Criterion E: the same from the `--use-api` uploads.
- [ ] Criterion F: the stub log has no `UNHANDLED` line, or each one is listed and explained in `FINDINGS.md`.
- [ ] `verify.sh`, `verify-db.sh`, `verify-routing.sh` and `verify-secrets-types.sh` still pass.
- [ ] No container or volume created by any script is left behind, pass or fail.
- [ ] No secrets, certificates, uploads, `node_modules` or build output committed.
- [ ] `gofmt -l spikes/cli-profile` prints nothing; `go vet ./...` passes in every Go module under `spikes/cli-profile/`; `go test -race ./...` passes in `relay/`.

If a criterion cannot be met, do not weaken it or work around it. Leave it failing and explain it in `FINDINGS.md`.

## Verification

```sh
gofmt -l spikes/cli-profile
for m in spikes/cli-profile/*/go.mod; do (cd "$(dirname "$m")" && go vet ./...) || echo "vet failed in $m"; done
(cd spikes/cli-profile/relay && go test -race ./...)
bash spikes/cli-profile/verify.sh
bash spikes/cli-profile/verify-db.sh
bash spikes/cli-profile/verify-routing.sh
bash spikes/cli-profile/verify-secrets-types.sh
bash spikes/cli-profile/verify-functions.sh
docker ps -a --filter name=sibilla-spike- --format '{{.Names}}'   # prints nothing
docker volume ls --format '{{.Name}}' | grep sibilla   # prints nothing
```

## Report

In your final message: the line for each criterion, which bundler image the CLI pulled and from where, and the three most important things added to `FINDINGS.md`. Commit your work on the current branch with a short English subject. Do not push.

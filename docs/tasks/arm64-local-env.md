# The local environment and the checks on arm64

## Goal

`make check`, `make env-up`, `make env-smoke`, `make e2e` and `make env-down` pass on an arm64 Linux host, and keep passing on the amd64 GitHub Actions runners. Every tool we download is chosen by architecture and verified against a pinned checksum for that architecture.

## Context

The machine you run on is an arm64 Linux server (`uname -m` prints `aarch64`): 2 cores, 11 GB RAM, about 8 GB free on `/`. It has qemu user emulation registered for x86_64 (`/proc/sys/fs/binfmt_misc/qemu-x86_64`), so an amd64 binary or image does not fail at once: it runs slowly and can crash later. That hides mistakes. Check the architecture of what you run with `file` and `docker image inspect --format '{{.Architecture}}'`, do not trust "it ran".

What is amd64-only today:

- `scripts/env.sh`, `download_k3d`: always downloads `k3d-linux-amd64` and reads the expected checksum from the release's `checksums.txt` at run time, so the checksum is not pinned. It also returns early when `.cache/local-env/bin/k3d` exists, whatever its architecture. On this machine that file is an amd64 binary today (`file .cache/local-env/bin/k3d`); `make env-up` crashed inside k3d after one minute while creating the cluster.
- `scripts/fetch-shellcheck.sh` and the `Makefile`: the shellcheck archive is `linux.x86_64`, with one checksum. It is cached as `.cache/shellcheck-0.11.0/shellcheck`, which is an amd64 binary here too; `make check` passed only through qemu.
- `.github/workflows/ci.yml`: the `e2e` job downloads `kubectl` and `helm` for `linux-amd64` with no checksum.

What is already fine (the planner checked each with `docker buildx imagetools inspect`): every image in `deploy/versions.env` is a multi-arch index with a `linux/arm64` entry, including the two pinned by digest (`SIBILLA_API_RUNTIME_IMAGE`, `CLI_SHADOW_POSTGRES_IMAGE`), plus `K3S_IMAGE`, `MAILPIT_IMAGE`, `PLATFORM_POSTGRES_IMAGE`, `SIBILLA_API_BUILD_IMAGE` and every `PRELOAD_IMAGES` entry. `staticcheck` is built with `go install`, so it is native. The `supabase` npm package downloads its CLI binary for the host on install. kubectl 1.37.2 and helm 4.3.1 are installed on this machine through nix.

The cache key of the CI jobs hashes `Makefile` and `deploy/versions.env`; when you add the arm64 checksums there the caches roll over, which is fine.

There is a k3d cluster `sibilla-dev` (containers `k3d-sibilla-dev-*`) left over from the crashed run. Our scripts created it, so remove it with the fixed `make env-down` before your first `make env-up`.

## Scope

1. Pick the architecture once from `uname -m` (`x86_64` maps to `amd64`, `aarch64` and `arm64` map to `arm64`, anything else fails with a clear message), in the scripts that download tools.
2. k3d: download `k3d-linux-<arch>` and check it against a SHA-256 pinned in `deploy/versions.env`, one variable per architecture (for example `K3D_SHA256_AMD64`, `K3D_SHA256_ARM64`). Take both values from the release's `checksums.txt` for `v5.9.0` and confirm them by hashing the files you download. Cache the binary under a path that contains the version and the architecture, so a stale binary of another version or architecture is never reused.
3. shellcheck: the same, with the `linux.x86_64` and `linux.aarch64` archives of 0.11.0 and one pinned checksum each in the `Makefile`. Update the Makefile comment that says a new version needs the x86_64 checksum. The cached install directory must contain the architecture.
4. `scripts/check-selftest.sh`: if it refers to the shellcheck path or the checksum, keep it working.
5. CI: download `kubectl` and `helm` for the runner's architecture and check each against a pinned SHA-256 per architecture, in the workflow's `env`. Take the checksums from the official `.sha256` files (`https://dl.k8s.io/release/<v>/bin/linux/<arch>/kubectl.sha256`, `https://get.helm.sh/helm-<v>-linux-<arch>.tar.gz.sha256sum`) and confirm by hashing.
6. Make `make env-up`, `make env-smoke` and `make e2e` pass here. Fix whatever else breaks on arm64 along the way, inside the repository. Any image or binary that turns out to have no arm64 build: stop and report it, do not swap it for another one.

## Out of scope

- `docs/status.md` and `docs/handoff.md`: do not edit them.
- Changing any pinned version or image. If something only works with a different version, stop and report.
- New features, refactors of the scripts beyond what arm64 needs.
- Adding arm64 runners to CI.

## Constraints on this machine

- Keep at least 2 GB free on `/`. Run `df -h /` before pulling images. The images of one project plus the platform take several GB, and the node keeps its own copy after `k3d image import`. If the run does not fit, you may make `scripts/env.sh` write the shadow Postgres tar (`.cache/local-env/shadow-postgres.tar`, only needed as the CI cache) only when `CI` is set, and say so in the report. Do not delete anything else to make room.
- Never prune Docker globally (`docker system prune`, `docker builder prune`, `docker image prune`). Remove only what our scripts created (`k3d-sibilla-dev-*`, images in `deploy/versions.env`, `sibilla-api`, `sibilla-router`).
- Do not touch the containers `app-server-1`, `app-caddy-1`, `app-postgres-1`, `app-migrate-1`, `db-mcp-server`, their images and volumes, nor the `actions.runner.*` systemd service.
- The machine has 2 cores: a full `make e2e` may take much longer than the 15 minutes it takes on amd64. Commit as soon as the code changes are done and `make check` passes, before the long runs. Do not explore by hand in a kept cluster.
- Run `make env-down` when you are done, even if something failed.

## Acceptance criteria

- [ ] `file` on the cached k3d and shellcheck binaries prints `ARM aarch64` here.
- [ ] A wrong pinned checksum makes the download fail with a clear message (prove it once for k3d and once for shellcheck by editing the value locally, then restore it).
- [ ] An existing cached binary of the other architecture is not reused (the new cache paths make this hold; show it).
- [ ] The four amd64 and arm64 checksums of k3d and shellcheck, and the four of kubectl and helm, match the files you hashed.
- [ ] `make check` passes here; `make check-selftest` passes here.
- [ ] `make env-up`, `make env-smoke`, `make e2e` pass here, then `make env-down` leaves no `k3d-sibilla-dev-*` container.
- [ ] Every pod in the cluster runs an arm64 image: show `docker exec k3d-sibilla-dev-server-0 crictl images` or the node's `kubernetes.io/arch` label and the image architectures you checked.
- [ ] Nothing amd64 is left as the only option: `grep -rn 'amd64\|x86_64' scripts Makefile .github deploy` shows only per-architecture choices.

## Verification

```bash
uname -m
make env-down
make check
make check-selftest
df -h /
make env-up
make env-smoke
make e2e
make env-down
file .cache/local-env/bin/* .cache/shellcheck-*/shellcheck
```

## Report

What changed and why, the checksums and where you took each one, how long `make env-up` and `make e2e` took here, the free disk at the fullest point, what broke on arm64 besides the downloads and how you fixed it, and anything you could not verify.

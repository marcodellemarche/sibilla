# 056: Signed releases and a one-command upgrade

## Goal

`make release VERSION=X.Y.Z` builds the amd64 and arm64 bundles from a tagged commit, signs their checksums and publishes them as a GitHub release. On a server, `sudo sibilla-upgrade X.Y.Z` (or with no version, the latest release) downloads the bundle, checks the signature and the checksum, unpacks it into its own folder and runs `install.sh --upgrade`. A bundle unpacks into a folder named after itself.

## Context

- `scripts/dist.sh` builds `dist/sibilla-<version>-<arch>.tar.gz`. The version is `git describe --tags --exclude 'v[0-9]*' --always --dirty`: the `v*` tags belong to the GitHub Action in `actions/deploy` (`docs/github-actions.md`) and must never become the platform's version. Releases are tagged `X.Y.Z`, without a `v`. The tarball today has no top folder (`tar -C "$work" -czf "$archive" .`), and `scripts/box.sh`, `scripts/vm.sh`, `scripts/upgrade-test.sh` and the docs unpack it into a folder they make first.
- `scripts/install.sh --upgrade` (decision 0022, `docs/install.md` "Upgrading") refuses an older bundle by its build date, keeps the settings, dumps the platform database first and goes back by itself on failure. `scripts/upgrade-test.sh` installs the bundle of an older commit in the box (default `9a657a1`, which has no top folder: the test must keep working with it), fills a project and upgrades to this tree's bundle.
- The repository is `github.com/marcodellemarche/sibilla`, private today, public at `1.0.0`. `gh` is installed and signed in on the build machine. There is no CI (GitHub Actions is down on the owner's account): releases are made from a developer's machine.
- Signatures: OpenSSH signatures (`ssh-keygen -Y sign` / `-Y verify`, namespace `sibilla-release`). Every Ubuntu server has `ssh-keygen`, so the server needs no new tool, and nothing is downloaded to verify. The release key is an ed25519 key kept outside the repository; `make release` reads its path from `SIBILLA_RELEASE_KEY` (default `~/.local/state/sibilla/release-key`) and refuses to run without it. Its public half is committed as `deploy/release-signers` in the `allowed_signers` format, principal `release@sibilla`:

  ```
  release@sibilla namespaces="sibilla-release" ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAINVXwLkN2k2dMy7AC8lH8DgpIFaIn+vnRuxxJgvEhLfO
  ```

- What is signed: one `SHA256SUMS` file listing both tarballs (and `sibilla-upgrade` itself, see below); `SHA256SUMS.sig` is its signature. A release has four or five assets: the two tarballs, `SHA256SUMS`, `SHA256SUMS.sig`, and `sibilla-upgrade` for a server that installed before it existed.
- Bundles are about 190 MB; GitHub's limit per asset is 2 GB.

## Scope

1. `scripts/dist.sh`: the tarball holds one top folder, `sibilla-<version>-<arch>/`. Update every place that unpacks a bundle (`box.sh`, `vm.sh`, `upgrade-test.sh`, `install-test.sh` if it does, `README.md`, `docs/install.md`) to work with the new layout, and `upgrade-test.sh` to keep working with an old bundle without a top folder.
2. `scripts/release.sh` and `make release VERSION=X.Y.Z`: refuses a dirty tree, a `VERSION` that is not `X.Y.Z`, a `HEAD` that is not tagged `VERSION` (it prints the `git tag` command to run, it does not tag by itself), a tag that already has a release, and a missing key. Builds both architectures with `SIBILLA_VERSION=VERSION`, writes `SHA256SUMS`, signs it, verifies its own signature with `deploy/release-signers` (`SIBILLA_RELEASE_SIGNERS` points it at another file, for tests with a throwaway key), then `gh release create VERSION` with the assets and a short generated body (the version, the commit, the verify commands). `RELEASE_DRY_RUN=1` does everything but the `gh` call and leaves the assets in `dist/release-VERSION/`, which is what tests use.
3. `scripts/sibilla-upgrade` (bash, installed by `install.sh` into `/usr/local/bin/sibilla-upgrade`, with `deploy/release-signers` into `/var/lib/sibilla/release-signers`): `sudo sibilla-upgrade [VERSION]`. Without a version it asks GitHub for the latest release (the redirect of `/releases/latest`, no API token). It downloads `SHA256SUMS`, `SHA256SUMS.sig` and the tarball for the server's architecture into `/var/lib/sibilla/releases/VERSION/`, verifies the signature against the installed signers, checks the tarball's sha256, refuses a version equal to or older than the installed one before downloading the tarball (semantic version order, the installed one from `/var/lib/sibilla`'s state; a commit-named install like `cd7fd29` counts as older than any release), unpacks into `/opt/sibilla-VERSION-ARCH/` and runs its `install.sh --upgrade`, passing through any extra arguments. A failed check deletes the download and says which check failed. The base URL is `SIBILLA_RELEASE_URL` (default `https://github.com/marcodellemarche/sibilla/releases`), so tests can serve releases from a local server. Do not let `SIBILLA_RELEASE_URL` change the signers: tests install their own signers file, as a test would on a real server, by writing it to `/var/lib/sibilla/release-signers` in the box.
4. `make upgrade-test` gains a second step after the current upgrade: a dry-run release of this tree under a test version (`0.0.0-test` is not semver-ordered enough; use something like `999.0.0`, built from this tree with `SIBILLA_VERSION`), signed with a throwaway key made by the test, served from the host into the box over HTTP, then `sibilla-upgrade 999.0.0` in the box. Checks: it upgrades and everything still works (reuse the test's existing checks); a tarball changed by one byte is refused on the checksum; a `SHA256SUMS` signed by another key is refused; asking again for the installed version is refused before any tarball is downloaded. Building two more bundles is slow: reuse the bundle the test already built, repacked under the test version, if `install.sh` and the images allow it; say in the report what you did.
5. Docs: `docs/install.md` (install from a release: download, verify by hand with `ssh-keygen -Y verify`, unpack, install; "Upgrading" with `sibilla-upgrade`), `README.md` install steps from a release, `docs/testing.md` for the new upgrade-test step, a decision record `docs/decisions/0025-releases.md` (versions `X.Y.Z` without `v`, OpenSSH signatures, the key outside the repository, what a release holds, why no CI is needed), and `docs/backlog.md` (remove the two release rows: `make release` and the one-command upgrade).

## Out of scope

- Making a real release, tagging, pushing tags, the repository's visibility.
- The console showing the version or a newer release (a backlog row of its own).
- Upgrading k3s, charts or upstream images.
- Rotating or revoking the release key beyond saying in the decision how it would be done.

## Acceptance criteria

- [ ] `make release VERSION=1.2.3` on an untagged `HEAD` refuses and prints the tag command; on a dirty tree refuses.
- [ ] `RELEASE_DRY_RUN=1 make release VERSION=X.Y.Z` on a tagged clean `HEAD` (a throwaway local tag in your worktree, deleted after) writes both tarballs, `SHA256SUMS`, `SHA256SUMS.sig`, `sibilla-upgrade`, and `ssh-keygen -Y verify -f deploy/release-signers -I release@sibilla -n sibilla-release -s SHA256SUMS.sig < SHA256SUMS` passes against the signers file used. Use a throwaway key through `SIBILLA_RELEASE_KEY` and its signers file through `SIBILLA_RELEASE_SIGNERS`, not the real key.
- [ ] `tar -tzf` of a bundle shows everything under `sibilla-X.Y.Z-ARCH/`.
- [ ] `make upgrade-test` passes with the new step and its three refusals.
- [ ] `make check` passes (shellcheck covers the new scripts).

## Verification

From scratch. The box and the local environment are one each on this machine and other agents use them: run every command that starts the box or the local environment inside `flock /home/dev/sibilla/.cache/env.lock <command>`, and never write a wait loop on `pgrep` inside the lock. Watch the disk: each bundle is about 190 MB and the box grows; `make upgrade-test` checks the room it needs.

```sh
make check
RELEASE_DRY_RUN=1 SIBILLA_RELEASE_KEY=<throwaway> make release VERSION=<throwaway tag>
flock /home/dev/sibilla/.cache/env.lock make upgrade-test
```

## Report

What was done; how upgrade-test builds the release bundle and how long the whole test takes; anything the brief got wrong; anything surprising.

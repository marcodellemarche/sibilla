# 0025: Releases

Date: 2026-11-28. Status: accepted by the planner, for Marco to confirm.

## Decision

- **Versions are `X.Y.Z`, without a `v`.** A release is the tag `X.Y.Z` on a commit, and the bundles carry that version (`SIBILLA_VERSION`). The `v*` tags belong to the deploy action (`docs/github-actions.md`) and are never the platform's version: `make dist` describes the tree with `--exclude 'v[0-9]*'`.
- **What a release holds.** `sibilla-X.Y.Z-amd64.tar.gz` and `sibilla-X.Y.Z-arm64.tar.gz`, each unpacking into a folder named after itself; `SHA256SUMS`, listing both and `sibilla-upgrade`; `SHA256SUMS.sig`, its signature; and `sibilla-upgrade`, for a server that was installed before it existed.
- **OpenSSH signatures.** `ssh-keygen -Y sign` with namespace `sibilla-release`, checked with `ssh-keygen -Y verify` against an `allowed_signers` file, principal `release@sibilla`. Every Ubuntu server has `ssh-keygen`, and `-Y` is in OpenSSH since 8.1 (24.04 has 9.6, tried in the box; 20.04 ships 8.2, not tried here), so checking a release needs no new tool and downloads nothing to do it.
- **The key is outside the repository.** An ed25519 key on the machine that makes releases, `~/.local/state/sibilla/release-key` by default (`SIBILLA_RELEASE_KEY`). Its public half is `deploy/release-signers`, which every bundle carries and the install puts in `/var/lib/sibilla/release-signers`. `make release` checks its own signature against that file before publishing, so a wrong key fails there.
- **`make release VERSION=X.Y.Z`** builds both bundles from a clean, tagged `HEAD`, signs, and publishes with `gh release create --verify-tag`. It refuses a dirty tree, an untagged `HEAD` (and prints the tag command), a tag that is not on `origin`, a version already released and a missing key. It never tags by itself.
- **`sudo sibilla-upgrade [X.Y.Z]`** on a server: the latest release without a version (the redirect of `/releases/latest`, no API token), refused before any tarball is downloaded unless it is newer than the installed one, then the signature, then the tarball's checksum, then `/opt/sibilla-X.Y.Z-<arch>/install.sh --upgrade`. An install named after a commit counts as older than any release. `SIBILLA_RELEASE_URL` reads releases from elsewhere, an HTTP server or a `file://` folder with the same layout, with the same checks; it never changes the signers.

## Why

- A release made from a developer's machine is enough: GitHub Actions is not available on the owner's account, and what makes a release trustworthy is the signature, not where it was built. The tag says which commit, and the build is the same `make dist` the tests run.
- OpenSSH signatures are already on every server and on every developer machine, and the key is one line. GPG or minisign would mean a tool to install on the server or a binary to trust first.
- Signing `SHA256SUMS` and not each file keeps one signature per release, and the bundle's own `SHA256SUMS` inside it is checked again by `install.sh`.

## Consequences

- Rotating the key: commit the new public key in `deploy/release-signers` next to the old one, release once signed with the old key so servers get the file with both, then sign with the new one and drop the old line in a later release. A key that leaked is removed the same way, and servers that skipped the release with the new file need the file copied by hand.
- Anyone with the key can publish a release servers accept: it stays on one machine, and a passphrase on it is the owner's choice (`ssh-keygen` asks for it at signing).
- While the repository is private, anonymous downloads answer 404: assets copied by hand go through `file://`.

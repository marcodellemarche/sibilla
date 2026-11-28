#!/usr/bin/env bash
# release.sh <X.Y.Z>: builds, signs and publishes the release of the tagged HEAD
# (decision 0025). RELEASE_DRY_RUN=1 stops before GitHub, in dist/release-X.Y.Z/.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
version=${1:-}
dry_run=${RELEASE_DRY_RUN:-0}
key=${SIBILLA_RELEASE_KEY:-$HOME/.local/state/sibilla/release-key}
repository=marcodellemarche/sibilla
out="$here/dist/release-$version"

die() { printf 'release: %s\n' "$*" >&2; exit 1; }
note() { printf '   > %s\n' "$*"; }

[[ $version =~ ^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]] ||
	die "VERSION=${version:-<empty>} is not a release version: make release VERSION=X.Y.Z, without a v"

cd "$here"
[ -z "$(git status --porcelain)" ] ||
	die "the tree has changes or untracked files: a release is built from a clean checkout of its tag"
commit=$(git rev-parse HEAD)
if [ "$(git rev-parse -q --verify "refs/tags/$version^{commit}" || true)" != "$commit" ]; then
	printf 'release: HEAD (%s) is not tagged %s. Tag it and push the tag, then run this again:\n' "${commit:0:7}" "$version" >&2
	printf '  git tag -a %s -m %s && git push origin %s\n' "$version" "$version" "$version" >&2
	exit 1
fi
[ -f "$key" ] || die "no release key at $key: set SIBILLA_RELEASE_KEY to the private key's path"

if [ "$dry_run" != 1 ]; then
	command -v gh >/dev/null || die "gh is missing: it publishes the release"
	[ "$(git ls-remote origin "refs/tags/$version^{}" | cut -f1)" = "$commit" ] ||
		[ "$(git ls-remote origin "refs/tags/$version" | cut -f1)" = "$commit" ] ||
		die "the tag $version is not on origin at HEAD: git push origin $version"
	if gh release view "$version" --repo "$repository" >/dev/null 2>&1; then
		die "the release $version already exists: a version is released once"
	fi
fi

tarballs=()
for arch in amd64 arm64; do
	ARCH=$arch SIBILLA_VERSION=$version "$here/scripts/dist.sh"
	tarballs+=("$here/dist/sibilla-$version-$arch.tar.gz")
done
SIBILLA_RELEASE_KEY=$key "$here/scripts/release-assets.sh" "$out" "${tarballs[@]}"

cat >"$out/notes.md" <<EOF
Sibilla $version, built from $commit.

Verify the downloads with the release key of \`deploy/release-signers\` at this tag, then the checksum of the bundle:

\`\`\`sh
ssh-keygen -Y verify -f release-signers -I release@sibilla -n sibilla-release -s SHA256SUMS.sig < SHA256SUMS
sha256sum -c --ignore-missing SHA256SUMS
\`\`\`

Install: [docs/install.md](https://github.com/$repository/blob/$version/docs/install.md). Upgrade a server: \`sudo sibilla-upgrade $version\`.
EOF

if [ "$dry_run" = 1 ]; then
	note "RELEASE_DRY_RUN=1: not published, the assets are in $out"
	exit 0
fi
gh release create "$version" --repo "$repository" --verify-tag --title "$version" --notes-file "$out/notes.md" \
	"$out"/sibilla-"$version"-*.tar.gz "$out/SHA256SUMS" "$out/SHA256SUMS.sig" "$out/sibilla-upgrade"
note "published https://github.com/$repository/releases/tag/$version"

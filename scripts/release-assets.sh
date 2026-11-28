#!/usr/bin/env bash
# release-assets.sh <out dir> <tarball...>: the tarballs, sibilla-upgrade and
# their SHA256SUMS signed with SIBILLA_RELEASE_KEY (decision 0025).
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
key=${SIBILLA_RELEASE_KEY:-$HOME/.local/state/sibilla/release-key}
signers=${SIBILLA_RELEASE_SIGNERS:-$here/deploy/release-signers}
principal=release@sibilla
namespace=sibilla-release

die() { printf 'release: %s\n' "$*" >&2; exit 1; }

[ $# -ge 2 ] || die "usage: release-assets.sh <out dir> <tarball...>"
out=$1
shift
[ -f "$key" ] || die "no release key at $key: set SIBILLA_RELEASE_KEY"
[ -f "$signers" ] || die "no signers file at $signers"

rm -rf "$out"
mkdir -p "$out"
for tarball in "$@"; do
	[ -f "$tarball" ] || die "no tarball at $tarball"
	ln -f "$tarball" "$out/" 2>/dev/null || cp "$tarball" "$out/"
done
install -m 0755 "$here/scripts/sibilla-upgrade" "$out/sibilla-upgrade"

(cd "$out" && sha256sum -- *.tar.gz sibilla-upgrade >SHA256SUMS)
ssh-keygen -q -Y sign -f "$key" -n "$namespace" "$out/SHA256SUMS" ||
	die "cannot sign SHA256SUMS with $key"
ssh-keygen -Y verify -f "$signers" -I "$principal" -n "$namespace" \
	-s "$out/SHA256SUMS.sig" <"$out/SHA256SUMS" >/dev/null ||
	die "the signature of SHA256SUMS does not verify against $signers: $key is not the release key"
printf 'release: signed SHA256SUMS in %s\n' "$out"

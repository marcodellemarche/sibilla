#!/usr/bin/env bash
# Builds the sibilla CLI: the host's own into .cache/bin/sibilla, the four
# platforms into a folder with --dir <dir>, or into a bundle's cli/ with
# --bundle <dir>. The version is written at link time and is dev otherwise.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)

note() { printf '   > %s\n' "$*"; }
die() { printf 'cli: %s\n' "$*" >&2; exit 1; }

version=${SIBILLA_VERSION:-$(cd "$here" && git describe --tags --exclude 'v[0-9]*' --always --dirty 2>/dev/null || echo dev)}
[ -n "$version" ] || version=dev

# build <goos> <goarch> <output>
build() {
	note "building $3"
	CGO_ENABLED=0 GOOS="$1" GOARCH="$2" \
		go build -trimpath -ldflags "-s -w -X main.version=$version" \
		-o "$3" ./cmd/sibilla || die "cannot build $3"
}

# four_platforms <dir>: the four binaries into <dir>, then the checksums a
# client checks them with. The first line of SHA256SUMS names the version they
# were built from, so a download says what it is before it runs.
four_platforms() {
	local dir=$1
	mkdir -p "$dir"
	for platform in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do
		goos=${platform%/*}
		goarch=${platform#*/}
		build "$goos" "$goarch" "$dir/sibilla-$goos-$goarch"
	done
	{
		printf '# sibilla %s\n' "$version"
		(cd "$dir" && sha256sum sibilla-*)
	} >"$dir/SHA256SUMS"
}

dir=""
bundle=""
while [ $# -gt 0 ]; do
	case $1 in
	--dir)
		dir=$2
		shift 2
		;;
	--bundle)
		bundle=$2
		shift 2
		;;
	*)
		die "unknown argument $1"
		;;
	esac
done
[ -z "$dir" ] || [ -z "$bundle" ] || die "--dir and --bundle answer the same question"

cd "$here"

if [ -n "$dir" ]; then
	four_platforms "$dir"
	exit 0
fi

if [ -z "$bundle" ]; then
	mkdir -p "$here/.cache/bin"
	build "$(go env GOOS)" "$(go env GOARCH)" "$here/.cache/bin/sibilla"
	exit 0
fi

four_platforms "$bundle/cli"

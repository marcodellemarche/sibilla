#!/usr/bin/env bash
# Builds the sibilla CLI: the host's own into .cache/bin/sibilla, or, with
# --bundle <dir>, the four platforms into <dir>/cli/sibilla-<os>-<arch>. The
# version is written at link time and is dev otherwise.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)

note() { printf '   > %s\n' "$*"; }
die() { printf 'cli: %s\n' "$*" >&2; exit 1; }

version=${SIBILLA_VERSION:-$(cd "$here" && git describe --tags --always --dirty 2>/dev/null || echo dev)}
[ -n "$version" ] || version=dev

# build <goos> <goarch> <output>
build() {
	note "building $3"
	CGO_ENABLED=0 GOOS="$1" GOARCH="$2" \
		go build -trimpath -ldflags "-s -w -X main.version=$version" \
		-o "$3" ./cmd/sibilla || die "cannot build $3"
}

bundle=""
while [ $# -gt 0 ]; do
	case $1 in
	--bundle)
		bundle=$2
		shift 2
		;;
	*)
		die "unknown argument $1"
		;;
	esac
done

cd "$here"

if [ -z "$bundle" ]; then
	mkdir -p "$here/.cache/bin"
	build "$(go env GOOS)" "$(go env GOARCH)" "$here/.cache/bin/sibilla"
	exit 0
fi

mkdir -p "$bundle/cli"
for platform in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do
	goos=${platform%/*}
	goarch=${platform#*/}
	build "$goos" "$goarch" "$bundle/cli/sibilla-$goos-$goarch"
done

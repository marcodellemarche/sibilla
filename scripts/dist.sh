#!/usr/bin/env bash
# Builds dist/sibilla-<git describe>.tar.gz: the install script, the manifests,
# the operator chart, pinned k3s and helm, and our three images as one archive.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
# shellcheck disable=SC1091
# the versions file is part of the repository
source "$here/deploy/versions.env"

cache="$here/.cache/dist"
downloads="$cache/downloads"
mkdir -p "$downloads" "$here/dist"

version=${SIBILLA_VERSION:-$(cd "$here" && git describe --tags --always --dirty)}
[ -n "$version" ] || { echo "cannot describe the tree: set SIBILLA_VERSION" >&2; exit 1; }
name="sibilla-$version"
work="$cache/$name"
rm -rf "$work"

note() { printf '   > %s\n' "$*"; }
die() { printf 'dist: %s\n' "$*" >&2; exit 1; }

# fetch <url> <sha256> <output>: downloads once and checks the checksum every
# time, so a cached copy that changed on disk is caught too.
fetch() {
	local url=$1 want=$2 output=$3 got
	if [ ! -f "$output" ]; then
		note "downloading $(basename "$output")"
		curl -fsSL --retry 3 -o "$output.download" "$url" || die "cannot download $url"
		mv "$output.download" "$output"
	fi
	got=$(sha256sum "$output" | cut -d' ' -f1)
	[ "$got" = "$want" ] || die "$(basename "$output") has sha256 $got, the pin is $want"
}

build_image() { # dockerfile tag
	note "building $2"
	docker build -q -f "$1" \
		--build-arg SIBILLA_API_BUILD_IMAGE="$SIBILLA_API_BUILD_IMAGE" \
		--build-arg SIBILLA_API_RUNTIME_IMAGE="$SIBILLA_API_RUNTIME_IMAGE" \
		-t "$2" "$here" >/dev/null || die "cannot build $2"
}

printf 'building the %s bundle\n' "$version"

api_image="sibilla.local/sibilla-api:$version"
router_image="sibilla.local/sibilla-router:$version"
console_image="sibilla.local/sibilla-console:$version"
build_image "$here/deploy/api/Dockerfile" "$api_image"
build_image "$here/deploy/router/Dockerfile" "$router_image"
build_image "$here/deploy/console/Dockerfile" "$console_image"

note "saving the three images"
docker save -o "$cache/images.tar" "$api_image" "$router_image" "$console_image" ||
	die "cannot save the images"

fetch "https://github.com/k3s-io/k3s/releases/download/$(printf '%s' "$K3S_VERSION" | sed 's/+/%2B/')/k3s" \
	"$K3S_SHA256_AMD64" "$downloads/k3s-$K3S_VERSION"
fetch "https://get.helm.sh/helm-$HELM_VERSION-linux-amd64.tar.gz" \
	"$HELM_TARBALL_SHA256" "$downloads/helm-$HELM_VERSION.tar.gz"
tar -xzf "$downloads/helm-$HELM_VERSION.tar.gz" -C "$cache" linux-amd64/helm
mv -f "$cache/linux-amd64/helm" "$cache/helm-$HELM_VERSION"
# The pin the install checks is the binary's own, not the tarball's.
[ "$(sha256sum "$cache/helm-$HELM_VERSION" | cut -d' ' -f1)" = "$HELM_SHA256_AMD64" ] ||
	die "the helm binary is not the pinned one (sha256 $HELM_SHA256_AMD64)"
rmdir "$cache/linux-amd64" 2>/dev/null || true

note "building the sibilla CLI for the four platforms"
"$here/scripts/cli.sh" --bundle "$work"

mkdir -p "$work/charts" "$work/deploy"
install -m 0755 "$here/scripts/install.sh" "$work/install.sh"
install -m 0644 "$here/scripts/manifests.sh" "$work/manifests.sh"
install -m 0644 "$here/deploy/versions.env" "$work/versions.env"
install -m 0644 "$here/deploy/platform.yaml" "$work/deploy/platform.yaml"
install -m 0644 "$here/deploy/mailpit.yaml" "$work/deploy/mailpit.yaml"
install -m 0644 "$here/deploy/charts/$OPERATOR_CHART.tgz" "$work/charts/$OPERATOR_CHART.tgz"
install -m 0644 "$here/deploy/charts/cert-manager.tgz" "$work/charts/cert-manager.tgz"
for manifest in https.yaml https-certificate.yaml letsencrypt.yaml; do
	install -m 0644 "$here/deploy/$manifest" "$work/deploy/$manifest"
done
install -m 0755 "$downloads/k3s-$K3S_VERSION" "$work/k3s"
install -m 0755 "$cache/helm-$HELM_VERSION" "$work/helm"
mv "$cache/images.tar" "$work/images.tar"

# The install reads the image tags it must find in images.tar from here, so the
# script and the archive can never disagree about the version.
cat >"$work/bundle.env" <<EOF
# Written by make dist: what this bundle holds.
SIBILLA_BUNDLE_VERSION=$version
EOF

# The archive's own checksum, so a copy that went wrong on the way is caught
# before anything runs as root.
(cd "$work" && sha256sum install.sh k3s helm images.tar charts/*.tgz deploy/*.yaml versions.env bundle.env cli/* >SHA256SUMS)

archive="$here/dist/$name.tar.gz"
rm -f "$archive"
tar -C "$work" -czf "$archive" .
printf 'wrote %s (%s)\n' "$archive" "$(du -h "$archive" | cut -f1)"

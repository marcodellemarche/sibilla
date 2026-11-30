#!/usr/bin/env bash
# Builds dist/sibilla-<git describe>-<arch>.tar.gz: the install script, the
# manifests, the operator chart, pinned k3s and helm, and our four images as one
# archive, all under one folder of the archive's own name. The host's architecture by default, ARCH=amd64 or ARCH=arm64 to choose.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
# shellcheck disable=SC1091
# the versions file is part of the repository
source "$here/deploy/versions.env"
# shellcheck disable=SC1091
# image_build_args and content_tag
source "$here/scripts/image-tag.sh"

cache="$here/.cache/dist"
downloads="$cache/downloads"
mkdir -p "$downloads" "$here/dist"

note() { printf '   > %s\n' "$*"; }
die() { printf 'dist: %s\n' "$*" >&2; exit 1; }

# arch is the bundle's architecture in the names the upstream releases use: the
# host's, unless ARCH asks for the other one.
host_machine=$(uname -m)
case "$host_machine" in
x86_64) host_arch=amd64 ;;
aarch64) host_arch=arm64 ;;
*) die "unsupported architecture $host_machine: the bundle is built for amd64 and arm64 only" ;;
esac
arch=${ARCH:-$host_arch}
# The k3s release names its amd64 binary k3s and the arm64 one k3s-arm64.
# shellcheck disable=SC2153 # the four are pins from versions.env, not locals
case "$arch" in
amd64)
	k3s_asset=k3s
	k3s_sha256=$K3S_SHA256_AMD64
	helm_tarball_sha256=$HELM_TARBALL_SHA256_AMD64
	helm_sha256=$HELM_SHA256_AMD64
	;;
arm64)
	k3s_asset=k3s-arm64
	k3s_sha256=$K3S_SHA256_ARM64
	helm_tarball_sha256=$HELM_TARBALL_SHA256_ARM64
	helm_sha256=$HELM_SHA256_ARM64
	;;
*) die "ARCH=$arch: the bundle is built for amd64 and arm64 only" ;;
esac

version=${SIBILLA_VERSION:-$(cd "$here" && git describe --tags --exclude 'v[0-9]*' --always --dirty)}
[ -n "$version" ] || { echo "cannot describe the tree: set SIBILLA_VERSION" >&2; exit 1; }
name="sibilla-$version-$arch"
work="$cache/$name"
rm -rf "$work"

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

# build_image <dockerfile> <tag> [extra build argument...]: the binary is
# cross-compiled by Go for the bundle's architecture on this host, so neither
# needs emulation.
build_image() {
	local dockerfile=$1 tag=$2
	shift 2
	note "building $tag"
	image_build_args "$arch"
	# shellcheck disable=SC2154 # image_build_args sets the array
	docker build -q -f "$dockerfile" "${image_build_args[@]}" \
		"$@" -t "$tag" "$here" >/dev/null || die "cannot build $tag"
}

printf 'building the %s bundle for %s\n' "$version" "$arch"

# The two images a project's pods run are tagged by what they hold, not by the
# version: a new version of the same files leaves every project's pods alone.
note "digesting what the API and the backup images hold"
api_content_tag=$(content_tag "$here" "$here/deploy/api/Dockerfile" "$arch") || die "cannot digest the API image"
backup_tag=$(content_tag "$here" "$here/deploy/backup/Dockerfile" "$arch") || die "cannot digest the backup image"
api_image="sibilla.local/sibilla-api:$version"
functions_sync_image="sibilla.local/sibilla-api:$api_content_tag"
router_image="sibilla.local/sibilla-router:$version"
console_image="sibilla.local/sibilla-console:$version"
backup_image="sibilla.local/sibilla-backup:$backup_tag"
build_image "$here/deploy/api/Dockerfile" "$api_image"
docker tag "$api_image" "$functions_sync_image" || die "cannot tag $functions_sync_image"
build_image "$here/deploy/router/Dockerfile" "$router_image"
# The console serves the CLI binaries on /cli/, so its image carries the version.
build_image "$here/deploy/console/Dockerfile" "$console_image" --build-arg SIBILLA_VERSION="$version"
build_image "$here/deploy/backup/Dockerfile" "$backup_image"

note "saving the four images"
docker save -o "$cache/images-$arch.tar" "$api_image" "$functions_sync_image" "$router_image" "$console_image" "$backup_image" ||
	die "cannot save the images"

fetch "https://github.com/k3s-io/k3s/releases/download/$(printf '%s' "$K3S_VERSION" | sed 's/+/%2B/')/$k3s_asset" \
	"$k3s_sha256" "$downloads/k3s-$K3S_VERSION-$arch"
fetch "https://get.helm.sh/helm-$HELM_VERSION-linux-$arch.tar.gz" \
	"$helm_tarball_sha256" "$downloads/helm-$HELM_VERSION-linux-$arch.tar.gz"
tar -xzf "$downloads/helm-$HELM_VERSION-linux-$arch.tar.gz" -C "$cache" "linux-$arch/helm"
mv -f "$cache/linux-$arch/helm" "$cache/helm-$HELM_VERSION-$arch"
# The pin the install checks is the binary's own, not the tarball's.
[ "$(sha256sum "$cache/helm-$HELM_VERSION-$arch" | cut -d' ' -f1)" = "$helm_sha256" ] ||
	die "the helm binary is not the pinned one (sha256 $helm_sha256)"
rmdir "$cache/linux-$arch" 2>/dev/null || true

note "building the sibilla CLI for the four platforms"
"$here/scripts/cli.sh" --bundle "$work"

mkdir -p "$work/charts" "$work/deploy"
install -m 0755 "$here/scripts/install.sh" "$work/install.sh"
install -m 0755 "$here/scripts/sibilla-upgrade" "$work/sibilla-upgrade"
install -m 0644 "$here/deploy/release-signers" "$work/release-signers"
install -m 0644 "$here/scripts/manifests.sh" "$work/manifests.sh"
install -m 0644 "$here/deploy/versions.env" "$work/versions.env"
install -m 0644 "$here/deploy/platform.yaml" "$work/deploy/platform.yaml"
install -m 0644 "$here/deploy/mailpit.yaml" "$work/deploy/mailpit.yaml"
install -m 0644 "$here/deploy/backup.yaml" "$work/deploy/backup.yaml"
install -m 0644 "$here/deploy/backup-pod.yaml" "$work/deploy/backup-pod.yaml"
install -m 0644 "$here/deploy/platform-restore.yaml" "$work/deploy/platform-restore.yaml"
install -m 0644 "$here/deploy/charts/$OPERATOR_CHART.tgz" "$work/charts/$OPERATOR_CHART.tgz"
install -m 0644 "$here/deploy/charts/cert-manager.tgz" "$work/charts/cert-manager.tgz"
for manifest in https.yaml https-certificate.yaml letsencrypt.yaml; do
	install -m 0644 "$here/deploy/$manifest" "$work/deploy/$manifest"
done
install -m 0755 "$downloads/k3s-$K3S_VERSION-$arch" "$work/k3s"
install -m 0755 "$cache/helm-$HELM_VERSION-$arch" "$work/helm"
mv "$cache/images-$arch.tar" "$work/images.tar"

# The install reads the image tags it must find in images.tar from here, and the
# architecture it has to run on, so it can refuse a bundle of the other one.
cat >"$work/bundle.env" <<EOF
# Written by make dist: what this bundle holds.
SIBILLA_BUNDLE_VERSION=$version
SIBILLA_BUNDLE_ARCH=$arch
# The tags of the two images a project's pods run, which follow their content.
SIBILLA_BUNDLE_API_CONTENT_TAG=$api_content_tag
SIBILLA_BUNDLE_BACKUP_TAG=$backup_tag
# The commit's own date, which an upgrade compares with the install record to
# refuse a bundle older than the one installed. A tree with changes of its own
# has no commit of its own, so it carries the date of the commit it starts from.
SIBILLA_BUNDLE_BUILT=$(cd "$here" && git show -s --format=%cI HEAD)
EOF

# The archive's own checksum, so a copy that went wrong on the way is caught
# before anything runs as root.
(cd "$work" && sha256sum install.sh sibilla-upgrade release-signers k3s helm images.tar charts/*.tgz deploy/*.yaml versions.env bundle.env cli/* >SHA256SUMS)

archive="$here/dist/$name.tar.gz"
rm -f "$archive"
tar -C "$cache" -czf "$archive" "$name"
printf 'wrote %s (%s)\n' "$archive" "$(du -h "$archive" | cut -f1)"

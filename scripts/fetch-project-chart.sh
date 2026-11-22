#!/usr/bin/env bash
# Downloads the pinned charts into deploy/charts/ and checks them against their
# pins. Run it when CHART_VERSION changes: it prints the new checksums, which
# then go into deploy/versions.env.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
# shellcheck disable=SC1091
# the versions file is part of the repository
source "$here/deploy/versions.env"

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# fetch_chart <name> <pinned checksum> [<repo> <version>]: pulls the chart,
# compares it with the pin and leaves it in deploy/charts/<name>.tgz.
fetch_chart() {
	local name=$1 pinned=$2 repo=${3:-$CHART_REPO} version=${4:-$CHART_VERSION} downloaded checksum
	helm pull "$name" --repo "$repo" --version "$version" \
		--destination "$work" >/dev/null ||
		{
			echo "cannot download $name $version from $repo" >&2
			exit 1
		}

	downloaded="$work/$name-$version.tgz"
	[ -f "$downloaded" ] || {
		echo "helm pull wrote no $name-$version.tgz" >&2
		exit 1
	}

	checksum=$(sha256sum "$downloaded" | cut -d' ' -f1)
	if [ "$checksum" != "$pinned" ]; then
		printf 'checksum of %s %s is %s\n' "$name" "$version" "$checksum"
		printf 'deploy/versions.env pins %s. If the bump is intended, set the pin to the new one.\n' "$pinned"
		exit 1
	fi

	mv "$downloaded" "$here/deploy/charts/$name.tgz"
	printf 'wrote deploy/charts/%s.tgz: %s %s, sha256 %s\n' "$name" "$name" "$version" "$checksum"
}

fetch_chart "$PROJECT_CHART" "$PROJECT_CHART_SHA256"
fetch_chart "$OPERATOR_CHART" "$OPERATOR_CHART_SHA256"
fetch_chart cert-manager "$CERT_MANAGER_CHART_SHA256" "$CERT_MANAGER_CHART_REPO" "$CERT_MANAGER_CHART_VERSION"

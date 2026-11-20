#!/usr/bin/env bash
# Downloads the pinned project chart into deploy/charts/ and checks it against
# PROJECT_CHART_SHA256. Run it when CHART_VERSION changes: it prints the new
# checksum, which then goes into deploy/versions.env.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
# shellcheck disable=SC1091
# the versions file is part of the repository
source "$here/deploy/versions.env"

destination="$here/deploy/charts/supabase-project.tgz"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

helm pull "$PROJECT_CHART" --repo "$CHART_REPO" --version "$CHART_VERSION" \
	--destination "$work" >/dev/null ||
	{
		echo "cannot download $PROJECT_CHART $CHART_VERSION from $CHART_REPO" >&2
		exit 1
	}

downloaded="$work/$PROJECT_CHART-$CHART_VERSION.tgz"
[ -f "$downloaded" ] || {
	echo "helm pull wrote no $PROJECT_CHART-$CHART_VERSION.tgz" >&2
	exit 1
}

checksum=$(sha256sum "$downloaded" | cut -d' ' -f1)
if [ "$checksum" != "$PROJECT_CHART_SHA256" ]; then
	printf 'checksum of %s %s is %s\n' "$PROJECT_CHART" "$CHART_VERSION" "$checksum"
	printf 'deploy/versions.env pins %s. If the bump is intended, set PROJECT_CHART_SHA256 to the new one.\n' "$PROJECT_CHART_SHA256"
	exit 1
fi

mv "$downloaded" "$destination"
printf 'wrote %s: %s %s, sha256 %s\n' "$destination" "$PROJECT_CHART" "$CHART_VERSION" "$checksum"

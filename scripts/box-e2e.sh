#!/usr/bin/env bash
# The whole end-to-end suite against a server the bundle installed: the bundle,
# the throwaway box, the install, then the suite with the vm target. The box
# goes away at the end also when the suite fails; BOX_KEEP=1 keeps it.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)

note() { printf '   > %s\n' "$*"; }
die() { printf 'box-e2e: %s\n' "$*" >&2; exit 1; }

cleanup() {
	if [ "${BOX_KEEP:-0}" = 1 ]; then
		note "BOX_KEEP=1: keeping the box, make box-down removes it"
		return 0
	fi
	"$here/scripts/box.sh" down
}
trap cleanup EXIT

# The box and the local environment both answer on host port 5432.
if docker ps --format '{{.Names}}' 2>/dev/null | grep -q '^k3d-sibilla-dev-server'; then
	die "the local environment is up and the box needs its port 5432: make env-down first"
fi

make -C "$here" --no-print-directory dist
make -C "$here" --no-print-directory box-up
make -C "$here" --no-print-directory box-install
make -C "$here" --no-print-directory e2e-deps
"$here/scripts/box.sh" kubeconfig

note "running the suite against the box"
(cd "$here/e2e" && SIBILLA_E2E_TARGET=vm node run.ts)

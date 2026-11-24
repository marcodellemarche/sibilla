#!/usr/bin/env bash
# The whole end-to-end suite against a server the bundle installed: the bundle,
# the throwaway VM, the install, then the suite with the vm target. The VM goes
# away at the end also when the suite fails; VM_KEEP=1 keeps it.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)

note() { printf '   > %s\n' "$*"; }
die() { printf 'vm-e2e: %s\n' "$*" >&2; exit 1; }

cleanup() {
	if [ "${VM_KEEP:-0}" = 1 ]; then
		note "VM_KEEP=1: keeping the VM, make vm-down removes it"
		return 0
	fi
	"$here/scripts/vm.sh" down
}
trap cleanup EXIT

# The VM and the local environment both answer on host port 5432.
if docker ps --format '{{.Names}}' 2>/dev/null | grep -q '^k3d-sibilla-dev-server'; then
	die "the local environment is up and the VM needs its port 5432: make env-down first"
fi

# The VM boots the pinned amd64 image, so it installs the amd64 bundle whatever
# this host is.
make -C "$here" --no-print-directory dist ARCH=amd64
make -C "$here" --no-print-directory vm-up
make -C "$here" --no-print-directory vm-install
make -C "$here" --no-print-directory e2e-deps
"$here/scripts/vm.sh" kubeconfig

note "running the suite against the VM"
(cd "$here/e2e" && SIBILLA_E2E_TARGET=vm node run.ts)

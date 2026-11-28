#!/usr/bin/env bash
# A throwaway Ubuntu VM per experiment, on scripts/vm.sh's pinned image and QEMU,
# with its own host ports so it runs next to Sibilla's VM. Usage: vm.sh <a|c> up|down|ssh|status
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
repo=$(cd "$here/../.." && pwd)
# shellcheck disable=SC1091
source "$repo/deploy/versions.env"

name=${1:-}
action=${2:-}
shift 2 2>/dev/null || true

# host port -> VM port
case "$name" in
a) # Coolify: SSH, its proxy, dashboard, realtime and terminal sockets, Mailpit's UI
	forwards=(2231:22 28080:80 28000:8000 26001:6001 26002:6002 28025:8025)
	memory=6144
	;;
c) # Appwrite: SSH, HTTP, HTTPS, its install wizard, Mailpit's UI
	forwards=(2233:22 38080:80 38443:443 32080:20080 38025:8025)
	memory=8192
	;;
*) echo "usage: vm.sh <a|c> up|down|ssh|status" >&2; exit 2 ;;
esac

vm_dir="$repo/.cache/exp-$name"
# The base image is shared with scripts/vm.sh in the main checkout, so nothing is downloaded twice.
base_image=${BASE_IMAGE:-$HOME/sibilla/.cache/vm-base/ubuntu-base.img}
disk="$vm_dir/disk.qcow2"
seed="$vm_dir/seed.iso"
pidfile="$vm_dir/qemu.pid"
forwards_pidfile="$vm_dir/forwards.pid"
ssh_key="$vm_dir/id_ed25519"
ssh_port=${forwards[0]%%:*}

die() { printf 'vm %s: %s\n' "$name" "$*" >&2; exit 1; }

vm_ssh() {
	ssh -i "$ssh_key" -o UserKnownHostsFile="$vm_dir/known_hosts" -o StrictHostKeyChecking=accept-new \
		-o LogLevel=ERROR -o ConnectTimeout=10 -p "$ssh_port" ubuntu@127.0.0.1 "$@"
}

running() { [ -f "$pidfile" ] && kill -0 "$(cat "$pidfile")" 2>/dev/null; }

qemu_binary() {
	local out
	out=$(nix build --no-link --print-out-paths "$QEMU_NIXPKGS#qemu") || die "cannot build QEMU"
	printf '%s/bin/qemu-system-x86_64' "$out"
}

up() {
	running && { echo "already up"; return 0; }
	mkdir -p "$vm_dir"
	[ -f "$base_image" ] || die "no base image at $base_image: run 'make vm-up' once in the repository, or set BASE_IMAGE"
	[ "$(sha256sum "$base_image" | cut -d' ' -f1)" = "$UBUNTU_IMAGE_SHA256" ] || die "the base image does not match the pin"
	local qemu hostfwd="" pair host
	qemu=$(qemu_binary)
	for pair in "${forwards[@]}"; do
		host=${pair%%:*}
		! ss -Hltn "sport = :$host" | grep -q . || die "host port $host is taken"
		hostfwd+=",hostfwd=tcp:127.0.0.1:$host-:${pair##*:}"
	done
	[ -f "$ssh_key" ] || ssh-keygen -q -t ed25519 -N '' -C "exp-$name" -f "$ssh_key"
	mkdir -p "$vm_dir/seed"
	printf '#cloud-config\nssh_authorized_keys:\n  - %s\n' "$(cat "$ssh_key.pub")" >"$vm_dir/seed/user-data"
	printf 'instance-id: exp-%s\nlocal-hostname: exp-%s\n' "$name" "$name" >"$vm_dir/seed/meta-data"
	xorriso -as mkisofs -quiet -output "$seed" -volid cidata -joliet -rock \
		"$vm_dir/seed/user-data" "$vm_dir/seed/meta-data"
	# A VM lost to a host reboot keeps its disk: boot it again instead of starting over.
	[ -f "$disk" ] || "$(dirname "$qemu")/qemu-img" create -q -f qcow2 -F qcow2 -b "$base_image" "$disk" 60G
	"$qemu" -name "exp-$name" -machine q35,accel=kvm -cpu host -smp 4 -m "$memory" \
		-drive "file=$disk,if=virtio,format=qcow2" \
		-drive "file=$seed,if=virtio,format=raw,readonly=on" \
		-netdev "user,id=net0$hostfwd" -device virtio-net-pci,netdev=net0 \
		-display none -serial "file:$vm_dir/serial.log" -pidfile "$pidfile" -daemonize
	local ports=()
	for pair in "${forwards[@]}"; do ports+=("${pair%%:*}"); done
	node "$repo/scripts/vm-forwards.mjs" "${ports[@]}" >/dev/null 2>&1 &
	echo $! >"$forwards_pidfile"
	local _
	for _ in $(seq 120); do
		vm_ssh true 2>/dev/null && { echo "up: ssh with './vm.sh $name ssh'"; return 0; }
		sleep 3
	done
	die "SSH did not come up, see $vm_dir/serial.log"
}

down() {
	[ -f "$forwards_pidfile" ] && kill "$(cat "$forwards_pidfile")" 2>/dev/null || true
	running && kill "$(cat "$pidfile")"
	rm -rf "$vm_dir"
	echo "down"
}

case "$action" in
up) up ;;
down) down ;;
ssh) vm_ssh "$@" ;;
status) running && echo "up" || echo "down" ;;
*) die "unknown action '$action'" ;;
esac

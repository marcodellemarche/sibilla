#!/usr/bin/env bash
# A throwaway Ubuntu 24.04 server on this machine, for trying the install on
# something that is not a development environment. Everything it makes lives in
# .cache/vm and goes with `down`.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
# shellcheck disable=SC1091
# the versions file is part of the repository
source "$here/deploy/versions.env"

vm_dir="$here/.cache/vm"
# The base image is 600 MB and the same for every VM, so it lives outside
# vm_dir: vm-down removes the VM and must not cost the next run a download.
base_dir="$here/.cache/vm-base"
disk="$vm_dir/disk.qcow2"
base_image="$base_dir/ubuntu-base.img"
seed="$vm_dir/seed.iso"
pidfile="$vm_dir/qemu.pid"
serial_log="$vm_dir/serial.log"
ssh_key="$vm_dir/id_ed25519"
known_hosts="$vm_dir/known_hosts"
qemu_link="$vm_dir/qemu"

ssh_port=2222
http_port=18080
https_port=18443
pg_port=5432
api_port=6443
# The IPv4 forwards QEMU makes; vm-forwards.mjs repeats them on ::1, where a
# name under .localhost resolves first.
forwarded_ports=("$ssh_port" "$http_port" "$https_port" "$pg_port" "$api_port")
forwards_pidfile="$vm_dir/forwards.pid"

# The VM's domain: everything under .localhost resolves to loopback on the host
# with no DNS server at all. Public DNS failed a smoke run once (sslip.io had no
# IPv4 answer for a moment and the CLI took the database host for IPv6 only).
domain=vm.sibilla.localhost
vm_user=ubuntu

note() { printf '   > %s\n' "$*"; }
die() { printf 'vm: %s\n' "$*" >&2; exit 1; }

ssh_opts=(-i "$ssh_key" -o "UserKnownHostsFile=$known_hosts" -o StrictHostKeyChecking=accept-new
	-o LogLevel=ERROR -o ConnectTimeout=10 -o BatchMode=yes -p "$ssh_port")

# The remote command is expanded here on purpose: it is built from our own
# variables, and no argument comes from outside this script.
# shellcheck disable=SC2029
vm_ssh() { ssh "${ssh_opts[@]}" "$vm_user@127.0.0.1" "$@"; }

vm_scp() {
	scp -q -i "$ssh_key" -o "UserKnownHostsFile=$known_hosts" -o StrictHostKeyChecking=accept-new \
		-o LogLevel=ERROR -P "$ssh_port" "$@"
}

qemu_binary() {
	if [ -x "$qemu_link/bin/qemu-system-x86_64" ]; then
		printf '%s/bin/qemu-system-x86_64' "$qemu_link"
		return 0
	fi
	command -v nix >/dev/null || die "nix is not on PATH and QEMU is not cached"
	note "building QEMU $QEMU_VERSION from the pinned nixpkgs" >&2
	local out
	out=$(nix build --no-link --print-out-paths "$QEMU_NIXPKGS#qemu" 2>"$vm_dir/nix.log") ||
		{ cat "$vm_dir/nix.log" >&2; die "cannot build QEMU from $QEMU_NIXPKGS"; }
	ln -sfn "$out" "$qemu_link"
	printf '%s/bin/qemu-system-x86_64' "$qemu_link"
}

check_qemu_version() { # binary
	local got
	got=$("$1" --version | head -1 | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -1)
	[ "$got" = "$QEMU_VERSION" ] || die "QEMU is $got, the pin is $QEMU_VERSION"
	note "QEMU $got"
}

running() {
	[ -f "$pidfile" ] || return 1
	local pid
	pid=$(cat "$pidfile")
	[ -n "$pid" ] && kill -0 "$pid" 2>/dev/null
}

port_free() { # port
	! ss -Hltn "sport = :$1" 2>/dev/null | grep -q .
}

fetch_base_image() {
	if [ -f "$base_image" ] && [ "$(sha256sum "$base_image" | cut -d' ' -f1)" = "$UBUNTU_IMAGE_SHA256" ]; then
		note "Ubuntu image already here"
		return 0
	fi
	note "downloading the pinned Ubuntu 24.04 image"
	mkdir -p "$base_dir"
	# The speed limit turns a stalled connection into a failure instead of a
	# download that sits there for hours.
	curl -fsSL --retry 3 --connect-timeout 30 --speed-limit 10240 --speed-time 60 \
		-o "$base_image.download" "$UBUNTU_IMAGE_URL" ||
		{ rm -f "$base_image.download"; die "cannot download $UBUNTU_IMAGE_URL"; }
	local got
	got=$(sha256sum "$base_image.download" | cut -d' ' -f1)
	[ "$got" = "$UBUNTU_IMAGE_SHA256" ] || {
		rm -f "$base_image.download"
		die "the Ubuntu image has sha256 $got, the pin is $UBUNTU_IMAGE_SHA256"
	}
	mv "$base_image.download" "$base_image"
}

write_seed() {
	[ -f "$ssh_key" ] || ssh-keygen -q -t ed25519 -N '' -C sibilla-vm -f "$ssh_key"
	command -v xorriso >/dev/null || die "xorriso is not on PATH: the cloud-init seed needs it"
	local seed_dir="$vm_dir/seed"
	rm -rf "$seed_dir"
	mkdir -p "$seed_dir"
	cat >"$seed_dir/user-data" <<EOF
#cloud-config
ssh_authorized_keys:
  - $(cat "$ssh_key.pub")
EOF
	cat >"$seed_dir/meta-data" <<EOF
instance-id: sibilla-vm
local-hostname: sibilla-vm
EOF
	xorriso -as mkisofs -quiet -output "$seed" -volid cidata -joliet -rock \
		"$seed_dir/user-data" "$seed_dir/meta-data" || die "cannot write the cloud-init seed"
}

cmd_up() {
	mkdir -p "$vm_dir"
	if running; then
		printf 'already up: %s\n' "$(vm_ip)"
		return 0
	fi
	local qemu
	qemu=$(qemu_binary)
	check_qemu_version "$qemu"
	local port
	for port in "${forwarded_ports[@]}"; do
		port_free "$port" || die "host port $port is taken and the VM needs it: $(ss -Hltnp "sport = :$port" | tail -1)"
	done
	fetch_base_image
	write_seed
	# A new disk has a new host key, so the one a lost VM left behind must go too.
	rm -f "$disk" "$serial_log" "$pidfile" "$known_hosts"
	"$(dirname "$qemu")/qemu-img" create -q -f qcow2 -F qcow2 -b "$base_image" "$disk" 40G ||
		die "cannot create the disk"
	note "starting the VM (HTTPS on 127.0.0.1:$https_port, HTTP on $http_port, 5432 on $pg_port, SSH on $ssh_port)"
	"$qemu" -name sibilla-vm -machine q35,accel=kvm -cpu host -smp 4 -m 8192 \
		-drive "file=$disk,if=virtio,format=qcow2" \
		-drive "file=$seed,if=virtio,format=raw,readonly=on" \
		-netdev "user,id=net0,hostfwd=tcp:127.0.0.1:$ssh_port-:22,hostfwd=tcp:127.0.0.1:$http_port-:80,hostfwd=tcp:127.0.0.1:$https_port-:443,hostfwd=tcp:127.0.0.1:$pg_port-:5432,hostfwd=tcp:127.0.0.1:$api_port-:6443" \
		-device virtio-net-pci,netdev=net0 \
		-display none -serial "file:$serial_log" -pidfile "$pidfile" -daemonize ||
		die "cannot start QEMU"
	start_forwards
	wait_ssh
	printf 'up: %s, domain %s\n' "$(vm_ip)" "$domain"
}

vm_ip() { printf '127.0.0.1:%s' "$ssh_port"; }

# start_forwards repeats QEMU's forwards on ::1, so a client that resolves the
# VM's names to ::1 reaches the VM without falling back to 127.0.0.1.
start_forwards() {
	stop_forwards
	node "$here/scripts/vm-forwards.mjs" "${forwarded_ports[@]}" &
	printf '%s\n' "$!" >"$forwards_pidfile"
	local _
	for _ in $(seq 50); do
		ss -Hltn 'sport = :'"$http_port" | grep -q '\[::1\]' && return 0
		sleep 0.2
	done
	die "the ::1 forwards did not come up"
}

stop_forwards() {
	[ -f "$forwards_pidfile" ] || return 0
	local pid
	pid=$(cat "$forwards_pidfile")
	kill "$pid" 2>/dev/null || true
	rm -f "$forwards_pidfile"
}

wait_ssh() {
	note "waiting for SSH"
	local _
	for _ in $(seq 120); do
		if vm_ssh true 2>/dev/null; then
			note "SSH is up"
			return 0
		fi
		running || die "the VM died: $(tail -20 "$serial_log" 2>/dev/null)"
		sleep 3
	done
	die "SSH did not come up within 6 minutes: $(tail -20 "$serial_log" 2>/dev/null)"
}

bundle_archive() {
	local archive
	# The VM boots the pinned amd64 cloud image, so it installs the amd64 bundle
	# whatever this host is.
	archive=$(find "$here/dist" -maxdepth 1 -name 'sibilla-*-amd64.tar.gz' -printf '%T@ %p\n' 2>/dev/null |
		sort -rn | head -1 | cut -d' ' -f2-)
	[ -n "$archive" ] || die "no amd64 bundle in dist/: the VM runs the amd64 image, so run make dist ARCH=amd64"
	printf '%s' "$archive"
}

# make_certificate plays the operator who brings a certificate: a CA of the
# VM's own, which the suite trusts, signs a wildcard for the names install.sh
# asks for.
make_certificate() {
	[ -s "$vm_dir/tls.crt" ] && return 0
	note "making a CA and a wildcard certificate for $domain"
	(umask 077 &&
		openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes \
			-keyout "$vm_dir/ca.key" -out "$vm_dir/ca.crt" -days 30 -subj "/CN=Sibilla VM CA" \
			-config <(printf '[req]\ndistinguished_name=dn\nx509_extensions=ca\n[dn]\n[ca]\nbasicConstraints=critical,CA:TRUE\nkeyUsage=critical,keyCertSign,cRLSign\n') &&
		openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes \
			-keyout "$vm_dir/tls.key" -out "$vm_dir/tls.csr" -subj "/CN=*.$domain" &&
		openssl x509 -req -in "$vm_dir/tls.csr" -CA "$vm_dir/ca.crt" -CAkey "$vm_dir/ca.key" \
			-CAcreateserial -days 30 -out "$vm_dir/tls.crt" \
			-extfile <(printf 'subjectAltName=DNS:*.%s,DNS:*.studio.%s,DNS:*.site.%s\nextendedKeyUsage=serverAuth\n' "$domain" "$domain" "$domain")) \
		>/dev/null 2>&1 || die "cannot make the VM's certificate"
	rm -f "$vm_dir/tls.csr"
}

cmd_install() {
	running || die "the VM is not up: make vm-up"
	local archive
	archive=$(bundle_archive)
	make_certificate
	note "copying $(basename "$archive") and the certificate to the VM"
	vm_scp "$archive" "$vm_user@127.0.0.1:/tmp/bundle.tar.gz"
	vm_scp "$vm_dir/tls.crt" "$vm_user@127.0.0.1:/tmp/tls.crt"
	vm_scp "$vm_dir/tls.key" "$vm_user@127.0.0.1:/tmp/tls.key"
	note "unpacking and running the install"
	vm_ssh "set -e
		sudo rm -rf /tmp/sibilla && mkdir -p /tmp/sibilla
		sudo tar -xzf /tmp/bundle.tar.gz -C /tmp/sibilla
		sudo /tmp/sibilla/install.sh --domain $domain --admin-email admin@$domain --with-test-mail \
			--tls-cert /tmp/tls.crt --tls-key /tmp/tls.key"
}

# cmd_kubeconfig copies the VM's k3s kubeconfig here with its server pointing at
# the forwarded Kubernetes API port, for the suite and for kubectl by hand.
cmd_kubeconfig() {
	running || die "the VM is not up: make vm-up"
	mkdir -p "$vm_dir"
	vm_ssh 'sudo cat /etc/rancher/k3s/k3s.yaml' >"$vm_dir/kubeconfig.download" ||
		die "cannot read the VM's kubeconfig"
	sed "s#https://127.0.0.1:6443#https://127.0.0.1:$api_port#" "$vm_dir/kubeconfig.download" >"$vm_dir/kubeconfig"
	rm -f "$vm_dir/kubeconfig.download"
	chmod 600 "$vm_dir/kubeconfig"
	printf 'kubeconfig: %s\n' "$vm_dir/kubeconfig"
}

cmd_status() {
	if running; then
		printf 'vm: running, pid %s, SSH %s, HTTPS 127.0.0.1:%s, Postgres 127.0.0.1:%s\n' \
			"$(cat "$pidfile")" "$(vm_ip)" "$https_port" "$pg_port"
		if vm_ssh true 2>/dev/null; then
			vm_ssh 'if sudo test -f /var/lib/sibilla/install.env; then echo "install:"; sudo cat /var/lib/sibilla/install.env; else echo "install: not installed"; fi
				sudo k3s kubectl get nodes 2>/dev/null | tail -n +2 || true'
		fi
		return 0
	fi
	printf 'vm: not running\n'
	[ -d "$vm_dir" ] && printf 'vm: %s holds leftovers, make vm-down removes them\n' "$vm_dir"
	return 1
}

cmd_down() {
	local failed=0
	stop_forwards
	if running; then
		local pid
		pid=$(cat "$pidfile")
		note "stopping the VM (pid $pid)"
		kill "$pid" 2>/dev/null || true
		local _
		for _ in $(seq 30); do
			kill -0 "$pid" 2>/dev/null || break
			sleep 1
		done
		if kill -0 "$pid" 2>/dev/null; then
			kill -9 "$pid" 2>/dev/null || true
			sleep 1
		fi
	fi
	if pgrep -f "qemu-system-x86_64.*$vm_dir" >/dev/null 2>&1; then
		printf 'a QEMU process for %s is still running\n' "$vm_dir" >&2
		failed=1
	fi
	if [ -d "$vm_dir" ]; then
		rm -rf "$vm_dir"
		note "removed $vm_dir"
	fi
	[ "$failed" -eq 0 ] || die "the VM is not fully gone"
	printf 'down: the VM and %s are gone\n' "$vm_dir"
	[ -f "$base_image" ] && printf 'down: the pinned Ubuntu image stays in %s for the next run (rm -rf %s to remove it)\n' "$base_dir" "$base_dir"
}

case "${1:-}" in
up) shift; cmd_up "$@" ;;
install) shift; cmd_install "$@" ;;
kubeconfig) shift; cmd_kubeconfig "$@" ;;
status) shift; cmd_status "$@" ;;
down) shift; cmd_down "$@" ;;
*) printf 'usage: scripts/vm.sh up|install|kubeconfig|status|down\n' >&2; exit 2 ;;
esac

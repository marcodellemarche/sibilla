#!/usr/bin/env bash
# A throwaway Ubuntu 24.04 server in a container, for trying the install. It
# makes sibilla-box, its network and .cache/vm, and `down` removes them.
# shellcheck disable=SC2154 # the domain, the ports and the pins come from the sourced files
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
# shellcheck disable=SC1091
# the versions file is part of the repository
source "$here/deploy/versions.env"
# shellcheck disable=SC1091
# the domain, the ports, the certificate and the bundle, shared with scripts/vm.sh
source "$here/scripts/throwaway.sh"

# The box keeps what the VM keeps: the certificate, the kubeconfig and the
# suite's token. It cannot run next to the VM anyway, since both publish 5432.
box_dir="$here/.cache/vm"
box_name=sibilla-box
box_network=sibilla-box
box_image=sibilla-box:dev
# The box's own disk: an ext4 on a file here, mounted on /var/lib/rancher. The
# kubelet's eviction then watches that filesystem, not the host's, which is
# nearly full. A real server has the same.
box_disk="$box_dir/box-disk.img"
box_disk_size=${BOX_DISK:-40G}
box_disk_path=/box-disk.img
inotify_limit=/proc/sys/fs/inotify/max_user_instances
inotify_record="$box_dir/inotify-original"
box_log="$box_dir/box.log"

# The ports the box publishes, on 127.0.0.1 and on ::1: a name under .localhost
# resolves to ::1 first here, and Docker publishes on both, so the forwarding
# process the VM needs has no job here.
published_ports=("$THROWAWAY_HTTP_PORT:80" "$THROWAWAY_HTTPS_PORT:443" "$THROWAWAY_PG_PORT:5432" "$THROWAWAY_API_PORT:6443")

note() { printf '   > %s\n' "$*"; }
die() { printf 'box: %s\n' "$*" >&2; exit 1; }

host_arch() {
	case "$(uname -m)" in
	x86_64) printf amd64 ;;
	aarch64) printf arm64 ;;
	*) die "unsupported architecture $(uname -m): the bundle is built for amd64 and arm64 only" ;;
	esac
}

container_state() { docker inspect -f '{{.State.Status}}' "$box_name" 2>/dev/null || true; }

running() { [ "$(container_state)" = running ]; }

# in_box runs a command in the box as root, which is what a server is: the
# install runs as root there too, and the box has no sudo. -i so a script on
# this side can reach its stdin.
in_box() { docker exec -i "$box_name" "$@"; }

build_image() {
	note "building the box image"
	docker build -q -t "$box_image" -f "$here/deploy/dev/box/Dockerfile" "$here" >/dev/null ||
		die "cannot build $box_image"
}

ensure_network() {
	docker network inspect "$box_network" >/dev/null 2>&1 ||
		docker network create "$box_network" >/dev/null || die "cannot create the network $box_network"
}

ensure_disk() {
	[ -f "$box_disk" ] && return 0
	note "making the box's disk ($box_disk_size, sparse)"
	mkdir -p "$box_dir"
	truncate -s "$box_disk_size" "$box_disk" || die "cannot make $box_disk"
}

start_container() {
	local args=(--name "$box_name" --hostname sibilla-box --network "$box_network"
		--privileged --cgroupns=private --stop-signal SIGRTMIN+3
		--tmpfs /run --tmpfs /tmp
		-v "$box_disk:$box_disk_path"
		--label sibilla.dev/box=1)
	local port
	for port in "${published_ports[@]}"; do
		args+=(-p "127.0.0.1:$port" -p "[::1]:$port")
	done
	note "starting the box (HTTPS on 127.0.0.1:$THROWAWAY_HTTPS_PORT, HTTP on $THROWAWAY_HTTP_PORT, 5432 on $THROWAWAY_PG_PORT, the API on $THROWAWAY_API_PORT)"
	docker run -d "${args[@]}" "$box_image" /sbin/init >/dev/null || die "cannot start the box"
	wait_systemd
	write_disk_unit
	mount_disk
}

wait_systemd() {
	note "waiting for systemd"
	local state _
	for _ in $(seq 120); do
		state=$(in_box systemctl is-system-running 2>/dev/null || true)
		case "$state" in
		running | degraded) return 0 ;;
		esac
		running || die "the box died: $(docker logs "$box_name" 2>&1 | tail -20)"
		sleep 1
	done
	die "systemd did not finish booting in two minutes: $(docker logs "$box_name" 2>&1 | tail -20)"
}

# write_disk_unit gives the box the unit that mounts its own disk, ordered
# before k3s so a restarted box finds /var/lib/rancher as it left it.
write_disk_unit() {
	in_box bash -s <<EOF || die "cannot write the box's disk unit"
set -e
cat >/usr/local/sbin/sibilla-box-disk <<'SCRIPT'
#!/bin/bash
set -e
mountpoint -q /var/lib/rancher && exit 0
mkdir -p /var/lib/rancher
if ! blkid -o value -s TYPE $box_disk_path >/dev/null 2>&1; then
	mkfs.ext4 -q -F $box_disk_path
fi
mount -o loop,noatime -t ext4 $box_disk_path /var/lib/rancher
SCRIPT
chmod 0755 /usr/local/sbin/sibilla-box-disk
cat >/etc/systemd/system/sibilla-box-disk.service <<'UNIT'
[Unit]
Description=The box's own disk
DefaultDependencies=no
After=systemd-remount-fs.service
Before=local-fs.target k3s.service

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/usr/local/sbin/sibilla-box-disk

[Install]
WantedBy=local-fs.target
UNIT
systemctl daemon-reload
systemctl enable sibilla-box-disk.service >/dev/null
EOF
}

mount_disk() {
	in_box systemctl start sibilla-box-disk.service >/dev/null 2>&1 ||
		die "cannot mount the box's disk: $(in_box systemctl status sibilla-box-disk.service --no-pager 2>&1 | tail -5)"
}

# write_resolv_conf gives the box the host's real nameservers. Docker writes its
# own embedded 127.0.0.11 there, which the install drops (a pod cannot ask it)
# and which no pod could reach: pods get the kubelet's copy of this file.
write_resolv_conf() {
	local servers server file
	servers=""
	for file in /run/systemd/resolve/resolv.conf /etc/resolv.conf; do
		[ -r "$file" ] || continue
		servers=$(awk '$1 == "nameserver" && $2 !~ /^127\./ && $2 != "100.100.100.100" && !seen[$2]++ { print $2 }' "$file" |
			head -3)
		[ -n "$servers" ] && break
	done
	[ -n "$servers" ] || die "no nameserver outside loopback on this host: the box's pods would have no DNS"
	{
		printf '# Written by scripts/box.sh: the host resolvers, which a pod reaches.\n'
		for server in $servers; do printf 'nameserver %s\n' "$server"; done
	} | in_box tee /etc/resolv.conf >/dev/null || die "cannot write the box's resolv.conf"
}

# --- the inotify limit ----------------------------------------------------------

# Per user on the whole host and not namespaced: a privileged container writes
# it. The box raises it before the install, so the install finds it high enough
# and writes nothing.
write_inotify_limit() { # value
	if running; then
		in_box sh -c "echo $1 > $inotify_limit" >/dev/null 2>&1 && return 0
	fi
	docker image inspect "$box_image" >/dev/null 2>&1 || return 1
	docker run --rm --privileged --entrypoint /bin/sh "$box_image" -c "echo $1 > $inotify_limit" >/dev/null 2>&1
}

raise_inotify_limit() {
	local original
	original=$(cat "$inotify_limit")
	[ "$original" -ge "$INOTIFY_WANTED" ] && return 0
	write_inotify_limit "$INOTIFY_WANTED" ||
		die "cannot raise fs.inotify.max_user_instances from $original; Envoy aborts without a free inotify instance"
	mkdir -p "$box_dir"
	[ -f "$inotify_record" ] || printf '%s\n' "$original" >"$inotify_record"
	note "HOST CHANGE: fs.inotify.max_user_instances raised from $original to $(cat "$inotify_limit")"
}

restore_inotify_limit() {
	local original
	[ -f "$inotify_record" ] || return 0
	original=$(cat "$inotify_record")
	if [ -n "$original" ] && [ "$(cat "$inotify_limit")" != "$original" ]; then
		if write_inotify_limit "$original"; then
			note "HOST CHANGE undone: fs.inotify.max_user_instances back to $(cat "$inotify_limit")"
		else
			# The record stays so the value can still be restored by hand.
			printf 'warning: cannot restore fs.inotify.max_user_instances; run: sudo sysctl fs.inotify.max_user_instances=%s\n' "$original" >&2
			return 1
		fi
	fi
	rm -f "$inotify_record"
}

# --- the disk's loop device -----------------------------------------------------

# detach_disk_loop detaches the loop devices attached to our disk image, from
# inside the box when it runs and from a throwaway container of the same image
# otherwise. `losetup -D` would take the host's snap loops with it.
# shellcheck disable=SC2016 # the script runs in the box, so it expands there
detach_disk_loop() {
	local script='
		mountpoint -q /var/lib/rancher && umount /var/lib/rancher
		for file in /sys/block/loop*/loop/backing_file; do
			[ -r "$file" ] || continue
			read -r backing <"$file" || continue
			[ "$backing" = "'"$box_disk_path"'" ] || continue
			losetup -d "/dev/$(basename "$(dirname "$(dirname "$file")")")" || true
		done'
	if running; then
		in_box bash -c "$script" >/dev/null 2>&1 || true
	elif docker image inspect "$box_image" >/dev/null 2>&1 && [ -f "$box_disk" ]; then
		docker run --rm --privileged -v "$box_disk:$box_disk_path" --entrypoint /bin/bash \
			"$box_image" -c "$script" >/dev/null 2>&1 || true
	fi
}

# loops_on_disk prints the host's loop devices attached to the box's disk image.
loops_on_disk() { losetup -j "$box_disk" 2>/dev/null | cut -d: -f1; }

# --- commands -------------------------------------------------------------------

cmd_up() {
	mkdir -p "$box_dir"
	if running; then
		mount_disk
		write_resolv_conf
		printf 'already up: the box is running, HTTPS on 127.0.0.1:%s, the API on %s\n' \
			"$THROWAWAY_HTTPS_PORT" "$THROWAWAY_API_PORT"
		return 0
	fi
	if [ -n "$(container_state)" ]; then
		note "removing the box's leftover container ($(container_state))"
		docker rm -f "$box_name" >/dev/null || die "cannot remove the leftover container $box_name"
	fi
	build_image
	ensure_network
	ensure_disk
	start_container
	write_resolv_conf
	printf 'up: the box is running, domain %s, HTTPS on 127.0.0.1:%s\n' "$THROWAWAY_DOMAIN" "$THROWAWAY_HTTPS_PORT"
}

# cmd_install [bundle] [install.sh option...]: the options go to the install
# after the box's own, the backup ones for instance.
cmd_install() {
	running || die "the box is not up: make box-up"
	local archive=${1:-}
	shift || true
	local extra=""
	[ $# -eq 0 ] || extra=$(printf ' %q' "$@")
	if [ -z "$archive" ]; then
		archive=$(throwaway_bundle "$(host_arch)")
		[ -n "$archive" ] || die "no $(host_arch) bundle in dist/: run make dist"
	fi
	[ -f "$archive" ] || die "no bundle at $archive"
	mount_disk
	throwaway_certificate "$box_dir" || die "cannot make the box's certificate"
	raise_inotify_limit
	local started=$SECONDS
	note "copying $(basename "$archive") and the certificate into the box"
	# Under /root, not /tmp: docker cp cannot write into the tmpfs mounted there.
	in_box rm -rf /root/sibilla /root/bundle.tar.gz /root/tls.crt /root/tls.key
	docker cp "$archive" "$box_name:/root/bundle.tar.gz" >/dev/null || die "cannot copy the bundle into the box"
	docker cp "$box_dir/tls.crt" "$box_name:/root/tls.crt" >/dev/null || die "cannot copy the certificate into the box"
	docker cp "$box_dir/tls.key" "$box_name:/root/tls.key" >/dev/null || die "cannot copy the key into the box"
	note "unpacking and running the install"
	in_box bash -c "set -e
		mkdir -p /root/sibilla
		tar -xzf /root/bundle.tar.gz -C /root/sibilla
		# A bundle unpacks into a folder of its own; one from before that, into
		# the folder it is unpacked in.
		install=\$(find /root/sibilla -maxdepth 2 -name install.sh | head -1)
		\"\$install\" --domain $THROWAWAY_DOMAIN --admin-email admin@$THROWAWAY_DOMAIN --with-test-mail \
			--tls-cert /root/tls.crt --tls-key /root/tls.key$extra"
	printf 'installed in %ss\n' "$((SECONDS - started))"
}

# cmd_kubeconfig copies the box's k3s kubeconfig here with its server pointing at
# the published Kubernetes API port, for the suite and for kubectl by hand.
cmd_kubeconfig() {
	running || die "the box is not up: make box-up"
	mkdir -p "$box_dir"
	in_box cat /etc/rancher/k3s/k3s.yaml >"$box_dir/kubeconfig.download" ||
		die "cannot read the box's kubeconfig"
	throwaway_kubeconfig "$box_dir/kubeconfig.download" "$box_dir/kubeconfig"
	rm -f "$box_dir/kubeconfig.download"
	printf 'kubeconfig: %s\n' "$box_dir/kubeconfig"
}

cmd_status() {
	if running; then
		printf 'box: running, HTTPS 127.0.0.1:%s, Postgres 127.0.0.1:%s, the API 127.0.0.1:%s\n' \
			"$THROWAWAY_HTTPS_PORT" "$THROWAWAY_PG_PORT" "$THROWAWAY_API_PORT"
		printf 'box: disk %s on /var/lib/rancher, %s free\n' \
			"$box_disk_size" "$(in_box df -h --output=avail /var/lib/rancher 2>/dev/null | tail -1 | tr -d ' ')"
		in_box bash -c 'if [ -f /var/lib/sibilla/install.env ]; then echo "install:"; cat /var/lib/sibilla/install.env; else echo "install: not installed"; fi
			k3s kubectl get nodes 2>/dev/null | tail -n +2 || true'
		return 0
	fi
	printf 'box: not running\n'
	[ -d "$box_dir" ] && printf 'box: %s holds leftovers, make box-down removes them\n' "$box_dir"
	return 1
}

cmd_down() {
	local failed=0 loop
	restore_inotify_limit || failed=1
	if [ -n "$(container_state)" ]; then
		note "stopping the box"
		# systemd stops on SIGRTMIN+3, which is what the image's STOPSIGNAL names.
		docker stop -t 60 "$box_name" >/dev/null 2>&1 || true
		docker logs "$box_name" >"$box_log" 2>&1 || true
		docker rm -f "$box_name" >/dev/null || die "cannot remove the container $box_name"
		note "removed the container, its log is in $box_log"
	fi
	detach_disk_loop
	if docker network inspect "$box_network" >/dev/null 2>&1; then
		docker network rm "$box_network" >/dev/null || die "cannot remove the network $box_network"
		note "removed the network $box_network"
	fi
	[ -n "$(container_state)" ] && { printf 'the container %s is still there\n' "$box_name" >&2; failed=1; }
	docker network inspect "$box_network" >/dev/null 2>&1 &&
		{ printf 'the network %s is still there\n' "$box_network" >&2; failed=1; }
	for loop in $(loops_on_disk); do
		printf 'the loop device %s is still attached to %s\n' "$loop" "$box_disk" >&2
		failed=1
	done
	if [ -d "$box_dir" ]; then
		rm -rf "$box_dir"
		note "removed $box_dir"
	fi
	[ "$failed" -eq 0 ] || die "the box is not fully gone"
	printf 'down: the box, its network, its disk and %s are gone\n' "$box_dir"
}

cmd_shell() { running || die "the box is not up: make box-up"; docker exec -it "$box_name" bash -l; }

case "${1:-}" in
up) shift; cmd_up "$@" ;;
install) shift; cmd_install "$@" ;;
kubeconfig) shift; cmd_kubeconfig "$@" ;;
status) shift; cmd_status "$@" ;;
down) shift; cmd_down "$@" ;;
shell) shift; cmd_shell "$@" ;;
*) printf 'usage: scripts/box.sh up|install [bundle [install.sh option...]]|kubeconfig|status|down|shell\n' >&2; exit 2 ;;
esac

#!/usr/bin/env bash
# Proves the install's preflight without root and without a server: the
# architecture refusal, the pins, the cgroup decision and the firewall reading.
# One PASS or FAIL line per case, and a non-zero exit if any case failed.
set -euo pipefail

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

failures=0
report() {
	if [ "$1" = pass ]; then
		printf 'PASS %s\n' "$2"
	else
		printf 'FAIL %s\n' "$2"
		failures=$((failures + 1))
	fi
}

# expect_fails <name> <expected text> <command...>: the command must exit
# non-zero and print the text.
expect_fails() {
	local name=$1 want=$2
	shift 2
	local output rc
	set +e
	output=$("$@" 2>&1)
	rc=$?
	set -e
	if [ "$rc" -eq 0 ]; then
		report fail "$name (exited 0)"
		return
	fi
	if ! printf '%s\n' "$output" | grep -qF -- "$want"; then
		report fail "$name (output does not name '$want')"
		printf '%s\n' "$output"
		return
	fi
	report pass "$name"
}

# expect_passes <name> <command...>: the command must exit 0.
expect_passes() {
	local name=$1
	shift
	local output rc
	set +e
	output=$("$@" 2>&1)
	rc=$?
	set -e
	if [ "$rc" -ne 0 ]; then
		report fail "$name (exited $rc)"
		printf '%s\n' "$output"
		return
	fi
	report pass "$name"
}

# the_install <script> <dir>: the script's functions, without the shell options
# and without the call to main at the end, so a case can run one of them against
# a bundle that is a directory of this test's own.
the_install() {
	local script=$1 dir=$2
	mkdir -p "$dir"
	sed -e '/^set -euo pipefail$/d' -e '/^main "\$@"$/d' "$script" >"$dir/install-functions.sh"
}

# run_install <bundle dir> <shell snippet>: sources the bundle's install
# functions and runs the snippet in a subshell, so a die ends only that. The
# four paths are what the install would write to, here in the test's directory.
run_install() {
	local dir=$1 snippet=$2
	# shellcheck disable=SC2034 # the sourced functions read the four
	(
		cd "$dir"
		# shellcheck disable=SC1091
		. ./install-functions.sh
		state_dir=$dir/state
		config_dir=$dir/config
		systemd_dir=$dir/systemd
		eval "$snippet"
	)
}

# fake_versions <file> <k3s amd64> <k3s arm64> <helm amd64> <helm arm64>: the
# real versions.env with the four binary pins replaced by the checksums of the
# files the test makes, so the pin check can be exercised with no download.
fake_versions() {
	local file=$1
	sed -e "s/^K3S_SHA256_AMD64=.*/K3S_SHA256_AMD64=$2/" \
		-e "s/^K3S_SHA256_ARM64=.*/K3S_SHA256_ARM64=$3/" \
		-e "s/^HELM_SHA256_AMD64=.*/HELM_SHA256_AMD64=$4/" \
		-e "s/^HELM_SHA256_ARM64=.*/HELM_SHA256_ARM64=$5/" \
		"$repo/deploy/versions.env" >"$file"
}

# sha <text>: the SHA-256 of the text, which is what a bundle file holds here.
sha() { printf '%s\n' "$1" | sha256sum | cut -d' ' -f1; }

k3s_amd64_sha=$(sha 'k3s amd64')
k3s_arm64_sha=$(sha 'k3s arm64')
helm_amd64_sha=$(sha 'helm amd64')
helm_arm64_sha=$(sha 'helm arm64')

# bundle <dir> <arch> [version] [built]: a directory shaped like a bundle of that
# architecture. The k3s and the helm are a line of text each, pinned as
# versions.env pins the real ones, so verify_bundle can run with no download.
bundle() {
	local dir=$1 arch=$2 version=${3:-test} built=${4:-}
	mkdir -p "$dir/charts" "$dir/cli"
	printf 'k3s %s\n' "$arch" >"$dir/k3s"
	printf 'helm %s\n' "$arch" >"$dir/helm"
	printf 'images\n' >"$dir/images.tar"
	printf 'operator\n' >"$dir/charts/supabase-operator.tgz"
	printf 'cert-manager\n' >"$dir/charts/cert-manager.tgz"
	install -m 0644 "$repo/scripts/manifests.sh" "$dir/manifests.sh"
	fake_versions "$dir/versions.env" "$k3s_amd64_sha" "$k3s_arm64_sha" "$helm_amd64_sha" "$helm_arm64_sha"
	{
		printf 'SIBILLA_BUNDLE_VERSION=%s\nSIBILLA_BUNDLE_ARCH=%s\n' "$version" "$arch"
		printf 'SIBILLA_BUNDLE_API_CONTENT_TAG=test\nSIBILLA_BUNDLE_BACKUP_TAG=test\n'
		[ -z "$built" ] || printf 'SIBILLA_BUNDLE_BUILT=%s\n' "$built"
	} >"$dir/bundle.env"
	the_install "$repo/scripts/install.sh" "$dir"
	sums "$dir"
}

# sums <dir>: the bundle's own SHA256SUMS, written the way make dist writes it.
sums() {
	(cd "$1" && sha256sum k3s helm images.tar charts/*.tgz >SHA256SUMS)
}

# host_arch is the name the bundle uses for this machine's architecture.
host_arch() {
	case "$(uname -m)" in
	x86_64) printf amd64 ;;
	aarch64) printf arm64 ;;
	*) printf other ;;
	esac
}

other_arch() {
	if [ "$(host_arch)" = amd64 ]; then printf arm64; else printf amd64; fi
}

# --- the architecture -----------------------------------------------------------

bundle "$work/bundle-other" "$(other_arch)"
expect_fails "a bundle of the other architecture is refused, naming both" \
	"this is the $(other_arch) bundle, and this machine is $(uname -m)" \
	run_install "$work/bundle-other" require_arch

bundle "$work/bundle-host" "$(host_arch)"
expect_passes "a bundle of this machine's architecture is accepted" \
	run_install "$work/bundle-host" require_arch

# A bundle built before bundle.env recorded the architecture held amd64 only.
bundle "$work/bundle-nothing" "$(host_arch)"
sed -i '/^SIBILLA_BUNDLE_ARCH=/d' "$work/bundle-nothing/bundle.env"
if [ "$(host_arch)" = amd64 ]; then
	expect_passes "a bundle that records no architecture is taken for amd64" \
		run_install "$work/bundle-nothing" require_arch
else
	expect_fails "a bundle that records no architecture is taken for amd64" \
		"this is the amd64 bundle, and this machine is $(uname -m)" \
		run_install "$work/bundle-nothing" require_arch
fi

bundle "$work/bundle-nonsense" "$(host_arch)"
sed -i 's/^SIBILLA_BUNDLE_ARCH=.*/SIBILLA_BUNDLE_ARCH=riscv64/' "$work/bundle-nonsense/bundle.env"
expect_fails "a bundle that names an architecture we do not build is refused" \
	"which is neither amd64 nor arm64" \
	run_install "$work/bundle-nonsense" require_arch

# --- the pins -------------------------------------------------------------------

for arch in amd64 arm64; do
	bundle "$work/pins-$arch" "$arch"
	expect_passes "the pinned k3s and helm of an $arch bundle are accepted" \
		run_install "$work/pins-$arch" verify_bundle

	# The pin that would ship a k3s the wrong CPU cannot run.
	cp -r "$work/pins-$arch" "$work/pins-$arch-wrong-k3s"
	printf 'a k3s that is not the pinned one\n' >"$work/pins-$arch-wrong-k3s/k3s"
	sums "$work/pins-$arch-wrong-k3s"
	expect_fails "a wrong $arch k3s pin is caught" \
		"is not the pinned k3s" \
		run_install "$work/pins-$arch-wrong-k3s" verify_bundle

	cp -r "$work/pins-$arch" "$work/pins-$arch-wrong-helm"
	printf 'a helm that is not the pinned one\n' >"$work/pins-$arch-wrong-helm/helm"
	sums "$work/pins-$arch-wrong-helm"
	expect_fails "a wrong $arch helm pin is caught" \
		"is not the pinned helm" \
		run_install "$work/pins-$arch-wrong-helm" verify_bundle
done

# The two architectures swapped in bundle.env: the files are the arm64 ones and
# the bundle says amd64, which is the mistake that installs a k3s this machine
# cannot run.
cp -r "$work/pins-arm64" "$work/pins-swapped"
sed -i 's/^SIBILLA_BUNDLE_ARCH=.*/SIBILLA_BUNDLE_ARCH=amd64/' "$work/pins-swapped/bundle.env"
expect_fails "the two architectures swapped in bundle.env are caught" \
	"is not the pinned k3s" \
	run_install "$work/pins-swapped" verify_bundle

# A bundle that does not match its own SHA256SUMS is refused before the pins.
cp -r "$work/pins-amd64" "$work/pins-tampered"
printf 'changed after the sums were written\n' >>"$work/pins-tampered/images.tar"
expect_fails "a bundle that does not match its SHA256SUMS is refused" \
	"does not match its SHA256SUMS" \
	run_install "$work/pins-tampered" verify_bundle

# --- the cgroup decision --------------------------------------------------------

# host_on_cgroup_v1 reads the kernel, so this case says what this host is and
# checks the answer against it.
want_cgroup=$(if [ "$(stat -fc %T /sys/fs/cgroup/)" = cgroup2fs ]; then printf v2; else printf v1; fi)
got_cgroup=$(run_install "$work/bundle-host" 'if host_on_cgroup_v1; then printf v1; else printf v2; fi')
if [ "$got_cgroup" = "$want_cgroup" ]; then
	report pass "the cgroup decision reads the kernel (cgroup $got_cgroup here)"
else
	report fail "the cgroup decision reads the kernel (said $got_cgroup, the host is $want_cgroup)"
fi

# shellcheck disable=SC2016 # the snippet runs inside run_install's subshell
cgroup_config=$(run_install "$work/bundle-host" 'kubelet_cgroup_v1_file=$config_dir/kubelet.yaml && write_kubelet_cgroup_v1_config && cat $kubelet_cgroup_v1_file')
if printf '%s\n' "$cgroup_config" | grep -qx 'failCgroupV1: false'; then
	report pass "the kubelet configuration a cgroup v1 host needs sets failCgroupV1: false"
else
	report fail "the kubelet configuration a cgroup v1 host needs sets failCgroupV1: false"
	printf '%s\n' "$cgroup_config"
fi

# --- the firewall ---------------------------------------------------------------

# The chains as a clean Ubuntu server has them: nothing dropped.
cat >"$work/iptables-clean" <<'EOF'
-P INPUT ACCEPT
-P FORWARD ACCEPT
-P OUTPUT ACCEPT
EOF

# An Oracle Cloud Ampere server with Tailscale and Docker: a REJECT at the end
# of INPUT and of FORWARD.
cat >"$work/iptables-oracle" <<'EOF'
-P INPUT ACCEPT
-P FORWARD DROP
-A INPUT -j ts-input
-A INPUT -p tcp -m tcp --dport 443 -j ACCEPT
-A INPUT -p tcp -m tcp --dport 80 -j ACCEPT
-A INPUT -m state --state RELATED,ESTABLISHED -j ACCEPT
-A INPUT -p icmp -j ACCEPT
-A INPUT -i lo -j ACCEPT
-A INPUT -p tcp -m state --state NEW -m tcp --dport 22 -j ACCEPT
-A INPUT -j REJECT --reject-with icmp-host-prohibited
-A FORWARD -j ts-forward
-A FORWARD -j DOCKER-USER
-A FORWARD -j DOCKER-FORWARD
-A FORWARD -j REJECT --reject-with icmp-host-prohibited
EOF

# ufw on: the policies drop, and so do its own chains.
cat >"$work/iptables-ufw" <<'EOF'
-P INPUT DROP
-P FORWARD DROP
-P OUTPUT ACCEPT
-A INPUT -j ufw-before-logging-input
-A INPUT -j ufw-before-input
-A INPUT -j ufw-reject-input
-A FORWARD -j ufw-before-forward
-A FORWARD -j ufw-reject-forward
-A ufw-before-input -i lo -j ACCEPT
-A ufw-before-input -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT
-A ufw-after-input -p udp -m udp --dport 137 -j ufw-skip-to-policy-input
-A ufw-reject-input -j DROP
EOF

# Docker, with the policies a server running it has: its own chains are its
# business and must not be reported.
cat >"$work/iptables-docker" <<'EOF'
-P INPUT ACCEPT
-P FORWARD DROP
-A INPUT -p tcp -m tcp --dport 22 -j ACCEPT
-A INPUT -j REJECT --reject-with icmp-host-prohibited
-A FORWARD -j DOCKER-USER
-A FORWARD -j DOCKER-FORWARD
-A FORWARD -j REJECT --reject-with icmp-host-prohibited
-A DOCKER-USER -j RETURN
-A DOCKER-FORWARD -j DOCKER-BRIDGE
-A DOCKER-BRIDGE -o docker0 -j DOCKER
-A DOCKER -d 172.17.0.2/32 ! -i docker0 -o docker0 -p tcp -m tcp --dport 80 -j ACCEPT
EOF

# A rule that names the pod or service network drops it wherever it sits.
cat >"$work/iptables-named" <<'EOF'
-P INPUT ACCEPT
-P FORWARD ACCEPT
-A INPUT -s 10.42.0.0/16 -j DROP
-A FORWARD -d 10.43.0.0/16 -j REJECT
-A INPUT -d 10.42.7.9 -j DROP
EOF

# A rule on another network is not ours.
cat >"$work/iptables-other" <<'EOF'
-P INPUT ACCEPT
-P FORWARD ACCEPT
-A INPUT -s 192.168.1.0/24 -j DROP
-A INPUT -d 10.44.0.0/16 -j DROP
-A INPUT -d 172.17.0.0/16 -j REJECT
EOF

# What k3s itself leaves after an install that stopped: kube-proxy rejects a
# service with no endpoints yet.
cat >"$work/iptables-k3s" <<'EOF'
-P INPUT ACCEPT
-P FORWARD ACCEPT
-A INPUT -m comment --comment "kubernetes health check service ports" -j KUBE-NODEPORTS
-A KUBE-SERVICES -d 10.43.169.251/32 -p tcp -m comment --comment "kube-system/traefik:websecure has no endpoints" -m tcp --dport 443 -j REJECT --reject-with icmp-port-unreachable
-A KUBE-SERVICES -d 10.43.169.251/32 -p tcp -m comment --comment "kube-system/traefik:web has no endpoints" -m tcp --dport 80 -j REJECT --reject-with icmp-port-unreachable
EOF

blockers() { run_install "$work/bundle-host" "firewall_blockers <$1"; }

# expect_blockers <name> <file> <expected line>...
expect_blockers() {
	local name=$1 file=$2
	shift 2
	local output line
	output=$(blockers "$file")
	for line in "$@"; do
		if ! printf '%s\n' "$output" | grep -qxF -- "$line"; then
			report fail "$name (no '$line')"
			printf '%s\n' "$output"
			return
		fi
	done
	report pass "$name"
}

expect_no_blockers() {
	local name=$1 file=$2 output
	output=$(blockers "$file")
	if [ -n "$output" ]; then
		report fail "$name (printed '$output')"
		return
	fi
	report pass "$name"
}

expect_no_blockers "a clean Ubuntu server's chains are not a blocker" "$work/iptables-clean"
expect_blockers "an Oracle Cloud server's REJECT in INPUT is a blocker" "$work/iptables-oracle" \
	"-A INPUT -j REJECT --reject-with icmp-host-prohibited"
expect_blockers "an Oracle Cloud server's REJECT in FORWARD is a blocker" "$work/iptables-oracle" \
	"-A FORWARD -j REJECT --reject-with icmp-host-prohibited"
expect_blockers "an Oracle Cloud server's FORWARD policy is a blocker" "$work/iptables-oracle" \
	"-P FORWARD DROP"
if [ "$(blockers "$work/iptables-oracle" | wc -l)" -eq 3 ]; then
	report pass "an Oracle Cloud server has three blockers and no more"
else
	report fail "an Oracle Cloud server has three blockers and no more"
	blockers "$work/iptables-oracle"
fi
expect_blockers "ufw's two DROP policies are blockers" "$work/iptables-ufw" \
	"-P INPUT DROP" "-P FORWARD DROP"
expect_blockers "the jump into ufw's own reject chain is a blocker" "$work/iptables-ufw" \
	"-A INPUT -j ufw-reject-input"
expect_blockers "Docker's FORWARD policy and its REJECT are blockers" "$work/iptables-docker" \
	"-P FORWARD DROP" "-A FORWARD -j REJECT --reject-with icmp-host-prohibited"
if blockers "$work/iptables-docker" | grep -q 'DOCKER'; then
	report fail "Docker's own chains are not reported"
	blockers "$work/iptables-docker"
else
	report pass "Docker's own chains are not reported"
fi
expect_blockers "a DROP on the pod network is a blocker" "$work/iptables-named" \
	"-A INPUT -s 10.42.0.0/16 -j DROP"
expect_blockers "a REJECT for the service network is a blocker" "$work/iptables-named" \
	"-A FORWARD -d 10.43.0.0/16 -j REJECT"
expect_blockers "a DROP on one pod address is a blocker" "$work/iptables-named" \
	"-A INPUT -d 10.42.7.9 -j DROP"
expect_no_blockers "a DROP on another network is not a blocker" "$work/iptables-other"
expect_no_blockers "k3s's own rejects for a service with no endpoints are not a blocker" "$work/iptables-k3s"

# --- the fix --------------------------------------------------------------------

# fake_ports <dir> <listener>: an ss that answers one listener for any port, and
# an ip whose default route is on enp0s6.
fake_ports() {
	mkdir -p "$1"
	printf '#!/bin/sh\n[ -z "%s" ] || echo "LISTEN 0 4096 %s 0.0.0.0:*"\n' "$2" "$2" >"$1/ss"
	printf '#!/bin/sh\necho "default via 10.0.0.1 dev enp0s6 proto dhcp src 10.0.0.202 metric 100"\n' >"$1/ip"
	chmod 0755 "$1/ss" "$1/ip"
}

fake_ports "$work/ports-none" ""

fix=$(run_install "$work/bundle-host" "PATH=$work/ports-none:\$PATH && firewall_fix_commands")
for want in \
	"iptables -I INPUT 1 -s 10.42.0.0/16 -j ACCEPT" \
	"iptables -I FORWARD 1 -s 10.42.0.0/16 -j ACCEPT" \
	"iptables -I FORWARD 1 -d 10.42.0.0/16 -m conntrack --ctstate RELATED,ESTABLISHED,DNAT -j ACCEPT" \
	"iptables -I INPUT 1 -s 10.43.0.0/16 -j ACCEPT" \
	"iptables -I FORWARD 1 -s 10.43.0.0/16 -j ACCEPT"; do
	if printf '%s\n' "$fix" | grep -qF -- "$want"; then
		report pass "the fix adds '$want'"
	else
		report fail "the fix adds '$want'"
		printf '%s\n' "$fix"
	fi
done
if printf '%s\n' "$fix" | grep -qE -- '--dport|-D |-F |-X |-R |-P |iptables -A'; then
	report fail "the fix opens no port and removes no rule"
	printf '%s\n' "$fix"
else
	report pass "the fix opens no port and removes no rule"
fi

if printf '%s\n' "$fix" | grep -qE 'iptables-save|netfilter-persistent'; then
	report fail "the fix saves no rule of somebody else's"
else
	report pass "the fix saves no rule of somebody else's"
fi

# --- the ports ------------------------------------------------------------------


fake_ports "$work/ports-wildcard" "0.0.0.0:443"
fake_ports "$work/ports-main" "10.0.0.202%enp0s6:443"
fake_ports "$work/ports-address" "10.0.0.202:443"
fake_ports "$work/ports-tailscale" "100.64.0.7%tailscale0:443"
fake_ports "$work/ports-tailscale6" "[fd7a:115c:a1e0::ac36:f96e]%tailscale0:443"
for one in none tailscale tailscale6; do
	expect_passes "port 443 is free with this listener: $one" \
		run_install "$work/bundle-host" "PATH=$work/ports-$one:\$PATH && port_free 443"
done
for one in wildcard main address; do
	expect_passes "port 443 is taken with this listener: $one" \
		run_install "$work/bundle-host" "PATH=$work/ports-$one:\$PATH && ! port_free 443"
done
kept=$(run_install "$work/bundle-host" "PATH=$work/ports-tailscale:\$PATH && firewall_fix_commands")
if printf '%s\n' "$kept" | grep -qF 'iptables -t nat -I PREROUTING 1 -i tailscale0 -p tcp --dport 443 -j ACCEPT'; then
	report pass "a port of another interface stays its own"
else
	report fail "a port of another interface stays its own"
	printf '%s\n' "$kept"
fi

# --- check_firewall -------------------------------------------------------------

# fake_tools <dir> <iptables text> <record file>: an iptables that prints the
# chains and records what it is asked to change, and a systemctl that does
# nothing.
fake_tools() {
	local dir=$1 text=$2 record=$3
	mkdir -p "$dir"
	cat >"$dir/iptables" <<EOF
#!/usr/bin/env bash
case "\$1" in
-S) cat "$text" ;;
-C) exit 1 ;;
*) printf '%s\n' "\$*" >>"$record" ;;
esac
EOF
	printf '#!/usr/bin/env bash\nexit 0\n' >"$dir/systemctl"
	chmod 0755 "$dir/iptables" "$dir/systemctl"
	fake_ports "$dir" ""
}

fake_tools "$work/tools-refused" "$work/iptables-oracle" "$work/refused.calls"
expect_fails "the install refuses a firewall closed to the pod networks" \
	"the firewall is closed to the pod and service networks (10.42.0.0/16, 10.43.0.0/16)" \
	run_install "$work/bundle-host" "PATH=$work/tools-refused:\$PATH && check_firewall"
# The refusal prints the commands and changes nothing.
refusal=$(run_install "$work/bundle-host" "PATH=$work/tools-refused:\$PATH && check_firewall" 2>&1 || true)
for want in \
	"iptables -I INPUT 1 -s 10.42.0.0/16 -j ACCEPT" \
	"iptables -I FORWARD 1 -s 10.43.0.0/16 -j ACCEPT"; do
	if printf '%s\n' "$refusal" | grep -qF -- "$want"; then
		report pass "the refusal prints '$want'"
	else
		report fail "the refusal prints '$want'"
		printf '%s\n' "$refusal"
	fi
done
if [ -s "$work/refused.calls" ]; then
	report fail "the refusal changes no rule"
	cat "$work/refused.calls"
else
	report pass "the refusal changes no rule"
fi

# A host where the install's own rules are in place has nothing left to refuse.
cat >"$work/iptables-opened" <<'EOF'
-P INPUT ACCEPT
-P FORWARD DROP
-A INPUT -s 10.42.0.0/16 -j ACCEPT
-A INPUT -s 10.43.0.0/16 -j ACCEPT
-A INPUT -j REJECT --reject-with icmp-host-prohibited
-A FORWARD -s 10.42.0.0/16 -j ACCEPT
-A FORWARD -s 10.43.0.0/16 -j ACCEPT
-A FORWARD -j REJECT --reject-with icmp-host-prohibited
EOF
fake_tools "$work/tools-opened" "$work/iptables-opened" "$work/opened.calls"
expect_passes "a firewall the install already opened is not a blocker" \
	run_install "$work/bundle-host" "PATH=$work/tools-opened:\$PATH && check_firewall"

fake_tools "$work/tools-fixed" "$work/iptables-oracle" "$work/fixed.calls"

expect_passes "--fix-firewall opens the firewall and keeps it across a reboot" \
	run_install "$work/bundle-host" "PATH=$work/tools-fixed:\$PATH && fix_firewall=true && check_firewall"

if [ -x "$work/bundle-host/config/firewall.sh" ] &&
	grep -qF 'iptables -I FORWARD 1 -s 10.43.0.0/16 -j ACCEPT' "$work/bundle-host/config/firewall.sh"; then
	report pass "--fix-firewall writes the rules script"
else
	report fail "--fix-firewall writes the rules script"
	ls -la "$work/bundle-host/config" 2>/dev/null || true
fi

if [ "$(grep -c '^-I ' "$work/fixed.calls" 2>/dev/null || true)" = 5 ] &&
	! grep -qE '^-(D|F|X|R|P) ' "$work/fixed.calls"; then
	report pass "the rules script inserts its five rules and changes nothing else"
else
	report fail "the rules script inserts its five rules and changes nothing else"
	cat "$work/fixed.calls" 2>/dev/null || true
fi

# Running the script twice adds nothing the second time: it asks iptables -C
# first, and this fake answers that the rule is there.
cat >"$work/tools-fixed/iptables" <<EOF
#!/usr/bin/env bash
case "\$1" in
-C) exit 0 ;;
*) printf '%s\n' "\$*" >>"$work/second.calls" ;;
esac
EOF
PATH="$work/tools-fixed:$PATH" bash "$work/bundle-host/config/firewall.sh" >/dev/null 2>&1 || true
if [ -s "$work/second.calls" ]; then
	report fail "a second run of the rules script adds nothing"
	cat "$work/second.calls"
else
	report pass "a second run of the rules script adds nothing"
fi

# --- the resolvers ---------------------------------------------------------------

# A host with systemd-resolved's stub and Tailscale: the resolver of the main
# link is the only one a pod can ask.
fake_ports "$work/tools-dns" ""
cat >"$work/tools-dns/resolvectl" <<'EOF'
#!/bin/sh
case "$2" in
enp0s6) echo "Link 2 (enp0s6): 169.254.169.254" ;;
*) printf 'Link 2 (enp0s6): 169.254.169.254\nLink 3 (tailscale0): 100.100.100.100\n' ;;
esac
EOF
chmod 0755 "$work/tools-dns/resolvectl"
printf 'nameserver 127.0.0.53\n' >"$work/resolv-stub"
printf 'nameserver 100.100.100.100\nnameserver 9.9.9.9\n' >"$work/resolv-tailscale"
for one in "stub 169.254.169.254" "tailscale 9.9.9.9"; do
	: >"$work/resolv-out"
	# A child shell, because errexit is off in a command whose failure is handled.
	PATH="$work/tools-dns:$PATH" bash -c "set -euo pipefail; cd '$work/bundle-host'; . ./install-functions.sh; host_resolv_conf='$work/resolv-${one% *}'; resolv_conf='$work/resolv-out'; config_dir='$work'; write_resolv_conf" >/dev/null 2>&1 || true
	if [ "$(awk '$1 == "nameserver" { print $2 }' "$work/resolv-out")" = "${one#* }" ]; then
		report pass "a pod's resolver is the main link's (${one% *})"
	else
		report fail "a pod's resolver is the main link's (${one% *})"
		cat "$work/resolv-out"
	fi
done

# --- the images -----------------------------------------------------------------

# A k3s whose list of images is longer than a pipe holds, ours first.
mkdir -p "$work/tools-images"
cat >"$work/tools-images/k3s" <<'EOF'
#!/usr/bin/env bash
[ "$3" = import ] && exit 0
for image in api router console backup; do echo "sibilla.local/sibilla-$image:test"; done
for i in $(seq 20000); do echo "docker.io/rancher/another-image:$i" || exit 141; done
EOF
chmod 0755 "$work/tools-images/k3s"
expect_passes "the imported images are found in a long list" \
	run_install "$work/bundle-host" "set -o pipefail; PATH=$work/tools-images:\$PATH && import_images"

# --- the breaks this suite is here to catch -------------------------------------

# A break that makes a case fail has to make it fail here too, or the case
# proves nothing. Each one is applied to a copy of the install, and the case it
# is meant to break is run against that copy.
broken_install() { # <name> <sed expression>
	local dir="$work/broken-$1"
	cp -r "$work/bundle-host" "$dir"
	sed -e '/^set -euo pipefail$/d' -e '/^main "\$@"$/d' -e "$2" "$repo/scripts/install.sh" >"$dir/install-functions.sh"
	printf '%s' "$dir"
}

# A firewall check that always passes: the case for an Oracle Cloud server must then
# find no blocker.
broken=$(broken_install always-passes 's|^firewall_blockers() {$|firewall_blockers() { return 0;|')
# shellcheck disable=SC1091 # the copy of the install is made by this script
broken_blockers=$(cd "$work/bundle-host" && (set +e; . "$broken/install-functions.sh"; firewall_blockers <"$work/iptables-oracle"))
if [ -z "$broken_blockers" ]; then
	report pass "a firewall check that always passes is caught (the Oracle chains look clean to it)"
else
	report fail "a firewall check that always passes is caught"
	printf '%s\n' "$broken_blockers"
fi

# A pin check that reads the amd64 pins for both architectures: a bundle of
# amd64 binaries that says arm64 must then be accepted.
cp -r "$work/pins-amd64" "$work/pins-says-arm64"
sed -i 's/^SIBILLA_BUNDLE_ARCH=.*/SIBILLA_BUNDLE_ARCH=arm64/' "$work/pins-says-arm64/bundle.env"
expect_fails "an amd64 bundle that says arm64 is refused" \
	"is not the pinned k3s" \
	run_install "$work/pins-says-arm64" verify_bundle
cp -r "$work/pins-says-arm64" "$work/pins-says-arm64-broken"
# shellcheck disable=SC2016 # the sed reads the install's own text
sed -e '/^set -euo pipefail$/d' -e '/^main "\$@"$/d' \
	-e 's|want=\$K3S_SHA256_ARM64|want=$K3S_SHA256_AMD64|' \
	-e 's|want=\$HELM_SHA256_ARM64|want=$HELM_SHA256_AMD64|' \
	"$repo/scripts/install.sh" >"$work/pins-says-arm64-broken/install-functions.sh"
broken_rc=0
run_install "$work/pins-says-arm64-broken" verify_bundle >/dev/null 2>&1 || broken_rc=$?
if [ "$broken_rc" -eq 0 ]; then
	report pass "a pin check that reads the amd64 pins for arm64 is caught (the amd64 bundle saying arm64 is accepted)"
else
	report fail "a pin check that reads the amd64 pins for arm64 is caught"
fi

# An architecture check that trusts bundle.env: the other bundle is accepted.
# shellcheck disable=SC2016 # the sed reads the install's own text
broken=$(broken_install no-arch-check 's|^\thost=\$(uname -m)$|\thost=$bundle_arch|; s|amd64) \[ "\$host" = x86_64 \]|amd64) [ "$host" = amd64 ]|; s|arm64) \[ "\$host" = aarch64 \]|arm64) [ "$host" = arm64 ]|')
broken_rc=0
# shellcheck disable=SC1091 # the copy of the install is made by this script
(cd "$work/bundle-other" && . "$broken/install-functions.sh" && require_arch >/dev/null 2>&1) || broken_rc=$?
if [ "$broken_rc" -eq 0 ]; then
	report pass "an architecture check that reads the bundle instead of the machine is caught"
else
	report fail "an architecture check that reads the bundle instead of the machine is caught"
fi

# --- the mail settings ----------------------------------------------------------

# parse_mail <args...>: parse_args with a domain, an admin address and a
# certificate, so only the mail flags are under test. The certificate is never
# checked here: parse_args does not look at it.
parse_mail() {
	run_install "$work/bundle-host" "parse_args --domain example.test --admin-email me@example.test --tls-cert c.pem --tls-key k.pem $*"
}

# expect_mail <name> <want> <args...>: parse_args sets smtp_from, smtp_user and
# smtp_credentials_dir to the values a later step prints.
expect_mail() {
	local name=$1 want=$2
	shift 2
	local got rc
	set +e
	got=$(parse_mail "$@" 2>&1 && run_install "$work/bundle-host" \
		"parse_args --domain example.test --admin-email me@example.test --tls-cert c.pem --tls-key k.pem $* && \
		 printf 'from=%s user=%s dir=%s\\n' \"\$smtp_from\" \"\$smtp_user\" \"\$(smtp_credentials_dir)\"")
	rc=$?
	set -e
	if [ "$rc" -ne 0 ]; then
		report fail "$name (exited $rc)"
		printf '%s\n' "$got"
		return
	fi
	if [ "$got" = "$want" ]; then
		report pass "$name"
	else
		report fail "$name (got '$got', want '$want')"
	fi
}

expect_mail "the sender address is admin@<domain> unless one is chosen" \
	"from=admin@example.test user= dir=" \
	--smtp-host smtp.example.test
expect_mail "the sender address is the one chosen" \
	"from=noreply@example.test user= dir=" \
	--smtp-host smtp.example.test --smtp-from noreply@example.test
expect_mail "credentials are read and the API is pointed at their Secret" \
	"from=admin@example.test user=resend dir=/etc/sibilla-smtp" \
	--smtp-host smtp.example.test --smtp-user resend --smtp-password-file /tmp/p

expect_fails "a user without a password file is refused" \
	"--smtp-user and --smtp-password-file go together" \
	run_install "$work/bundle-host" \
	"parse_args --domain example.test --admin-email me@example.test --tls-cert c.pem --tls-key k.pem --smtp-host smtp.example.test --smtp-user resend"
expect_fails "a password file without a user is refused" \
	"--smtp-user and --smtp-password-file go together" \
	run_install "$work/bundle-host" \
	"parse_args --domain example.test --admin-email me@example.test --tls-cert c.pem --tls-key k.pem --smtp-host smtp.example.test --smtp-password-file /tmp/p"
expect_fails "the test catcher takes no credentials" \
	"--with-test-mail takes no --smtp-user and no --smtp-password-file" \
	run_install "$work/bundle-host" \
	"parse_args --domain example.test --admin-email me@example.test --tls-cert c.pem --tls-key k.pem --with-test-mail --smtp-user resend --smtp-password-file /tmp/p"
expect_fails "a sender address that is not one is refused" \
	"--smtp-from must be an email address" \
	run_install "$work/bundle-host" \
	"parse_args --domain example.test --admin-email me@example.test --tls-cert c.pem --tls-key k.pem --smtp-host smtp.example.test --smtp-from nobody"

# --- the password file ----------------------------------------------------------

# read_password <file>: read_smtp_password against a file, with the password
# printed so the test can say it arrived whole.
read_password() {
	run_install "$work/bundle-host" "smtp_password_file=$1 && read_smtp_password && printf '%s' \"\$smtp_password\""
}

printf 're_a_password\n' >"$work/password-600"
chmod 600 "$work/password-600"
if [ "$(read_password "$work/password-600")" = "re_a_password" ]; then
	report pass "a password file nobody else can read is read, and its trailing newline dropped"
else
	report fail "a password file nobody else can read is read, and its trailing newline dropped"
fi

printf 're_a_password\n' >"$work/password-644"
chmod 644 "$work/password-644"
expect_fails "a password file others can read is refused" \
	"is readable by others (mode 644)" \
	read_password "$work/password-644"

printf 're_a_password\n' >"$work/password-640"
chmod 640 "$work/password-640"
expect_fails "a password file the group can read is refused" \
	"is readable by others (mode 640)" \
	read_password "$work/password-640"

printf '\n' >"$work/password-empty"
chmod 600 "$work/password-empty"
expect_fails "an empty password file is refused" \
	"is empty" \
	read_password "$work/password-empty"

expect_fails "a password file that is not there is refused" \
	"cannot read --smtp-password-file" \
	read_password "$work/absent"

# --- the install record ---------------------------------------------------------

# A record is what a second run compares against. It carries the user and the
# address, never the password and never a hash of it.
record=$(run_install "$work/bundle-host" \
	"domain=example.test admin_email=me@example.test smtp_host=smtp.example.test smtp_port=587 \
	 smtp_sender=Sibilla smtp_from=noreply@example.test smtp_user=resend smtp_password=re_a_password \
	 with_test_mail=false acme_email= && state_file=\$state_dir/install.env && record_install && cat \$state_file")
if printf '%s\n' "$record" | grep -qx 'SMTP_USER=resend' &&
	printf '%s\n' "$record" | grep -qx 'SMTP_FROM=noreply@example.test' &&
	printf '%s\n' "$record" | grep -qx 'SMTP_HOST=smtp.example.test'; then
	report pass "the install record keeps the host, the port, the user and the address"
else
	report fail "the install record keeps the host, the port, the user and the address"
	printf '%s\n' "$record"
fi
if printf '%s\n' "$record" | grep -qi 're_a_password'; then
	report fail "the install record carries no password"
	printf '%s\n' "$record"
else
	report pass "the install record carries no password"
fi

# A second run with the same arguments changes nothing: every value the record
# keeps matches, and the password is not one of them.
same_run=$(run_install "$work/bundle-host" \
	"domain=example.test admin_email=me@example.test smtp_host=smtp.example.test smtp_port=587 \
	 smtp_sender=Sibilla smtp_from=noreply@example.test smtp_user=resend with_test_mail=false acme_email= \
	 state_file=\$state_dir/install.env && record_install && domain=example.test admin_email=me@example.test smtp_host=smtp.example.test \
	 smtp_port=587 smtp_sender=Sibilla smtp_from=noreply@example.test smtp_user=resend \
	 with_test_mail=false acme_email= && already_installed && printf same")
if [ "$same_run" = same ]; then
	report pass "a second run with the same arguments changes nothing"
else
	report fail "a second run with the same arguments changes nothing (got '$same_run')"
fi

# The same run with another user is a different install.
other_user=$(run_install "$work/bundle-host" \
	"domain=example.test admin_email=me@example.test smtp_host=smtp.example.test smtp_port=587 \
	 smtp_sender=Sibilla smtp_from=noreply@example.test smtp_user=resend with_test_mail=false acme_email= \
	 state_file=\$state_dir/install.env && record_install && domain=example.test admin_email=me@example.test smtp_host=smtp.example.test \
	 smtp_port=587 smtp_sender=Sibilla smtp_from=noreply@example.test smtp_user=other \
	 with_test_mail=false acme_email= && (already_installed || printf changed)")
if [ "$other_user" = changed ]; then
	report pass "a second run with another user is a change"
else
	report fail "a second run with another user is a change (got '$other_user')"
fi

# --- a break that always finds the Secret matching ------------------------------

# A smtp_secret_matches that always says yes: a rotated password would never
# reach the cluster.
broken=$(broken_install always-matches 's|^smtp_secret_matches() {$|smtp_secret_matches() { return 0;|')
# The sourced function reads smtp_user and smtp_password; shellcheck cannot see
# a variable it does not read itself.
broken_rc=0
# shellcheck disable=SC1091,SC2034
(cd "$work/bundle-host" && (set +e; . "$broken/install-functions.sh"; smtp_user=resend; smtp_password=new; smtp_secret_matches) >/dev/null 2>&1) || broken_rc=$?
if [ "$broken_rc" -eq 0 ]; then
	report pass "a Secret check that always matches is caught (a rotated password would never be written)"
else
	report fail "a Secret check that always matches is caught"
fi

# --- the upgrade ----------------------------------------------------------------

# An install record as the first real install wrote one: the arguments, and
# neither a version nor a date.
write_record() { # <dir> <version> <built>
	local dir=$1 version=$2 built=$3
	mkdir -p "$dir/state"
	{
		printf 'DOMAIN=example.test\n'
		printf 'ADMIN_EMAIL=me@example.test\n'
		printf 'SMTP_HOST=smtp.example.test\n'
		printf 'SMTP_PORT=587\n'
		printf 'SMTP_SENDER=Sibilla\n'
		printf 'SMTP_FROM=noreply@example.test\n'
		printf 'SMTP_USER=resend\n'
		printf 'TEST_MAIL=false\n'
		printf 'TLS=acme:me@example.test\n'
		[ -z "$version" ] || printf 'VERSION=%s\n' "$version"
		[ -z "$built" ] || printf 'BUILT=%s\n' "$built"
	} >"$dir/state/install.env"
	chmod 600 "$dir/state/install.env"
	: >"$dir/state/owned-by-sibilla-install"
}

# upgrade_bundle <dir> <version> <built>: a bundle with a copy of the install
# whose paths and commands are the test's own.
upgrade_bundle() {
	bundle "$1" "$(host_arch)" "$2" "$3"
}

# refuse_other <bundle dir> <installed version> <installed built>: the record of
# an install at those values, and refuse_other_bundle against the bundle.
run_bundle_check() { # <dir> <snippet>
	local dir=$1 snippet=$2
	# shellcheck disable=SC2034 # the sourced functions read the four
	(
		cd "$dir"
		# shellcheck disable=SC1091
		. ./install-functions.sh
		state_dir=$dir/state
		state_file=$state_dir/install.env
		config_dir=$dir/config
		systemd_dir=$dir/systemd
		eval "$snippet"
	)
}

upgrade_bundle "$work/up-newer" "newer" "2026-11-26T10:00:00+01:00"
upgrade_bundle "$work/up-older" "older" "2026-11-24T21:45:56+01:00"

write_record "$work/up-newer" "6b87484" "2026-11-24T21:45:56+01:00"
expect_passes "a newer bundle is taken by an install that is older" \
	run_bundle_check "$work/up-newer" refuse_other_bundle
write_record "$work/up-older" "bea6a65" "2026-11-26T10:00:00+01:00"
expect_fails "an older bundle is refused, naming both" \
	"older than the bea6a65 this server runs" \
	run_bundle_check "$work/up-older" refuse_other_bundle

# The same bundle again is the same version, which run_upgrade says is nothing
# to do: bundle_is_installed is what it asks.
write_record "$work/up-newer" "newer" "2026-11-26T10:00:00+01:00"
same=$(run_bundle_check "$work/up-newer" 'bundle_is_installed && printf same')
if [ "$same" = same ]; then
	report pass "the same bundle again is the same version"
else
	report fail "the same bundle again is the same version (got '$same')"
fi

# An install from before the version was kept takes any bundle, an older one
# included: there is nothing to compare with.
write_record "$work/up-older" "" ""
expect_passes "an install record with no version takes any bundle" \
	run_bundle_check "$work/up-older" refuse_other_bundle

# A record with a version but no date is the same: an older bundle is taken.
write_record "$work/up-older" "6b87484" ""
expect_passes "an install record with a version and no date takes any bundle" \
	run_bundle_check "$work/up-older" refuse_other_bundle

# --- the record before and after ------------------------------------------------

record_before=$(run_bundle_check "$work/up-newer" \
	"domain=example.test admin_email=me@example.test smtp_host=smtp.example.test smtp_port=587 \
	 smtp_sender=Sibilla smtp_from=noreply@example.test smtp_user=resend with_test_mail=false \
	 acme_email=me@example.test && record_install && cat \$state_dir/install.env")
if printf '%s\n' "$record_before" | grep -qx 'VERSION=newer' &&
	printf '%s\n' "$record_before" | grep -qx 'BUILT=2026-11-26T10:00:00+01:00'; then
	report pass "a fresh install writes its version and its date"
else
	report fail "a fresh install writes its version and its date"
	printf '%s\n' "$record_before"
fi

# An upgrade rewrites the two lines and leaves every other one as it was.
write_record "$work/up-newer" "6b87484" "2026-11-24T21:45:56+01:00"
# shellcheck disable=SC2016 # the snippet runs inside run_bundle_check's subshell
record_after=$(run_bundle_check "$work/up-newer" 'record_upgraded && cat $state_dir/install.env')
if printf '%s\n' "$record_after" | grep -qx 'VERSION=newer' &&
	printf '%s\n' "$record_after" | grep -qx 'BUILT=2026-11-26T10:00:00+01:00' &&
	printf '%s\n' "$record_after" | grep -qx 'DOMAIN=example.test' &&
	printf '%s\n' "$record_after" | grep -qx 'SMTP_USER=resend' &&
	[ "$(printf '%s\n' "$record_after" | grep -cE '^(VERSION|BUILT)=')" -eq 2 ]; then
	report pass "an upgrade rewrites the version and the date and nothing else"
else
	report fail "an upgrade rewrites the version and the date and nothing else"
	printf '%s\n' "$record_after"
fi

# The upgrade renders the platform from the record: an install whose
# certificates come from Let's Encrypt keeps asking for them, for the platform
# and for every project's Ingress.
write_record "$work/up-newer" "6b87484" "2026-11-24T21:45:56+01:00"
# shellcheck disable=SC2016 # the snippet runs inside run_bundle_check's subshell
from_record=$(run_bundle_check "$work/up-newer" 'read_install_record && printf "%s %s" "$domain" "$acme_email"')
if [ "$from_record" = "example.test me@example.test" ]; then
	report pass "an upgrade reads the domain and the Let's Encrypt address from the record"
else
	report fail "an upgrade reads the domain and the Let's Encrypt address from the record (got '$from_record')"
fi

# --- the half-way rerun ---------------------------------------------------------

# An upgrade marks its start and its end. A run cut half way leaves the mark, so
# the same bundle is not taken for "already at this version" and is finished.
write_record "$work/up-newer" "newer" "2026-11-26T10:00:00+01:00"
half=$(run_bundle_check "$work/up-newer" \
	'mark_upgrade_started && bundle_is_installed && upgrade_unfinished && printf unfinished')
if [ "$half" = unfinished ]; then
	report pass "a bundle already installed is still finished when the last upgrade did not end"
else
	report fail "a bundle already installed is still finished when the last upgrade did not end (got '$half')"
fi
done_run=$(run_bundle_check "$work/up-newer" \
	'mark_upgrade_started && mark_upgrade_finished && { upgrade_unfinished && printf unfinished || printf finished; }')
if [ "$done_run" = finished ]; then
	report pass "an upgrade that ended leaves no mark"
else
	report fail "an upgrade that ended leaves no mark (got '$done_run')"
fi

# --- the dump -------------------------------------------------------------------

# check_dump reads the whole gzipped file and its last line: a dump that stopped
# half way, and one whose last line is missing, are both refused.
mkdir -p "$work/dumps"
{
	printf -- '--\n-- PostgreSQL database dump\n--\n'
	printf 'select 1;\n'
	printf -- '--\n-- PostgreSQL database dump complete\n--\n'
} | gzip -6 >"$work/dumps/whole.sql.gz"
expect_passes "a whole dump is taken for whole" \
	run_bundle_check "$work/up-newer" "check_dump $work/dumps/whole.sql.gz"

{
	printf -- '--\n-- PostgreSQL database dump\n--\n'
	printf 'select 1;\n'
} | gzip -6 >"$work/dumps/no-end.sql.gz"
expect_fails "a dump with no end line is refused" \
	"" \
	run_bundle_check "$work/up-newer" "check_dump $work/dumps/no-end.sql.gz"

# A dump cut in the middle of the gzip stream: the archive's own checksum is
# what catches it.
head -c 40 "$work/dumps/whole.sql.gz" >"$work/dumps/truncated.sql.gz"
expect_fails "a truncated dump is refused" \
	"" \
	run_bundle_check "$work/up-newer" "check_dump $work/dumps/truncated.sql.gz"

# --- the kept manifests ---------------------------------------------------------

# A run that finishes a cut upgrade finds the dump the first run took in the
# mark, and so does not keep the manifests again: by then they are those of a
# platform the server may never have run.
rm -f "$work/up-newer/state/upgrade-in-progress"
mkdir -p "$work/up-newer/state/backups/upgrade-first"
cp "$work/dumps/whole.sql.gz" "$work/up-newer/state/backups/upgrade-first/platform.sql.gz"
# shellcheck disable=SC2016 # the snippet runs inside run_bundle_check's subshell
resumed=$(run_bundle_check "$work/up-newer" \
	'mark_upgrade_started && dump_file=$state_dir/backups/upgrade-first/platform.sql.gz && mark_upgrade_dumped && unfinished_dump')
if [ "$resumed" = "$work/up-newer/state/backups/upgrade-first/platform.sql.gz" ]; then
	report pass "a rerun of a cut upgrade finds the first dump, and keeps no manifests again"
else
	report fail "a rerun of a cut upgrade finds the first dump, and keeps no manifests again (got '$resumed')"
fi
# shellcheck disable=SC2016 # the snippet runs inside run_bundle_check's subshell
cut_early=$(run_bundle_check "$work/up-newer" 'mark_upgrade_started && { unfinished_dump || printf none; }')
if [ "$cut_early" = none ]; then
	report pass "a run cut before its dump was whole starts the upgrade over"
else
	report fail "a run cut before its dump was whole starts the upgrade over (got '$cut_early')"
fi
run_bundle_check "$work/up-newer" mark_upgrade_finished

# A new upgrade keeps the manifests the server runs now, not the ones an earlier
# upgrade kept: going back is to the platform the server runs now.
mkdir -p "$work/up-newer/state/manifests" "$work/up-newer/state/manifests.previous"
printf 'the manifests of two upgrades ago\n' >"$work/up-newer/state/manifests.previous/platform.yaml"
printf 'the manifests the server runs\n' >"$work/up-newer/state/manifests/platform.yaml"
run_bundle_check "$work/up-newer" 'keep_manifests' >/dev/null
if grep -qF 'the server runs' "$work/up-newer/state/manifests.previous/platform.yaml"; then
	report pass "a new upgrade keeps the manifests the server runs"
else
	report fail "a new upgrade keeps the manifests the server runs"
	cat "$work/up-newer/state/manifests.previous/platform.yaml" 2>/dev/null || true
fi

# --- the pins an upgrade refuses to move ----------------------------------------

# fake_k3s <dir> <version> <operator image> <cert-manager image>: a k3s whose
# version is one line and whose kubectl answers the three reads the pin check
# makes, so the check runs with no cluster.
fake_k3s() {
	local dir=$1 version=$2 operator=$3 certmanager=$4
	mkdir -p "$dir"
	cat >"$dir/k3s" <<EOF
#!/usr/bin/env bash
case "\$*" in
"--version") printf 'k3s version %s (test), go1.24\n' "$version" ;;
"kubectl get "*)
	case "\$*" in
	*"control-plane=controller-manager"*) [ -z "$operator" ] || printf '%s' "$operator" ;;
	*"cert-manager"*) [ -z "$certmanager" ] || printf '%s' "$certmanager" ;;
	esac
	;;
esac
EOF
	chmod 0755 "$dir/k3s"
}

operator_image="ghcr.io/supabase-community/supabase-operator:v0.8.4"
fake_k3s "$work/k3s-good" "$(sed -n 's/^K3S_VERSION=//p' "$repo/deploy/versions.env")" "$operator_image" ""
expect_passes "the pins of a server running this bundle's k3s and operator are taken" \
	run_bundle_check "$work/up-newer" "PATH=$work/k3s-good:\$PATH && check_upgrade_pins"

fake_k3s "$work/k3s-other-k3s" "v1.30.1+k3s1" "$operator_image" ""
expect_fails "an upgrade refuses to move k3s" \
	"Upgrading k3s is not part of this" \
	run_bundle_check "$work/up-newer" "PATH=$work/k3s-other-k3s:\$PATH && check_upgrade_pins"

fake_k3s "$work/k3s-other-operator" "$(sed -n 's/^K3S_VERSION=//p' "$repo/deploy/versions.env")" \
	"ghcr.io/supabase-community/supabase-operator:v0.9.9" ""
expect_fails "an upgrade refuses to move the operator" \
	"Upgrading the operator is not part of this" \
	run_bundle_check "$work/up-newer" "PATH=$work/k3s-other-operator:\$PATH && check_upgrade_pins"

fake_k3s "$work/k3s-no-operator" "$(sed -n 's/^K3S_VERSION=//p' "$repo/deploy/versions.env")" "" ""
expect_fails "an upgrade refuses a server with no operator" \
	"there is no operator Deployment" \
	run_bundle_check "$work/up-newer" "PATH=$work/k3s-no-operator:\$PATH && check_upgrade_pins"

fake_k3s "$work/k3s-other-cm" "$(sed -n 's/^K3S_VERSION=//p' "$repo/deploy/versions.env")" "$operator_image" \
	"quay.io/jetstack/cert-manager-controller:v1.10.0"
expect_fails "an upgrade refuses to move cert-manager" \
	"Upgrading cert-manager is not part of this" \
	run_bundle_check "$work/up-newer" "PATH=$work/k3s-other-cm:\$PATH && check_upgrade_pins"

# --- which projects a Helm run is on --------------------------------------------

# fake_db <dir> <has platform generation> <refs>: a k3s whose psql answers the
# schema question and then the list, so moving_query runs with no cluster.
fake_db() {
	local dir=$1 has_platform=$2 refs=$3
	mkdir -p "$dir"
	cat >"$dir/k3s" <<EOF
#!/usr/bin/env bash
case "\$*" in
*"app=sibilla-db"*) printf '%s' "sibilla-db-0" ;;
*"information_schema.columns"*) printf '%s\n' "$has_platform" ;;
*"select ref from projects"*) printf '%s\n' "$refs" ;;
esac
EOF
	chmod 0755 "$dir/k3s"
}

fake_db "$work/db-new" 1 "aabbbccddeeffgghhiij"
new_query=$(run_bundle_check "$work/up-newer" "PATH=$work/db-new:\$PATH && moving_query")
if printf '%s' "$new_query" | grep -q 'platform_applied_revision < (select revision from platform_revision)'; then
	report pass "a database with the platform's generation is asked about it too"
else
	report fail "a database with the platform's generation is asked about it too"
	printf '%s\n' "$new_query"
fi

# A backend being removed runs Helm too (decision 0026).
if printf '%s' "$new_query" | grep -q "'removing_backend'"; then
	report pass "an upgrade waits for a backend being removed"
else
	report fail "an upgrade waits for a backend being removed"
	printf '%s\n' "$new_query"
fi

# A database without that column takes the statement as a syntax error, so it is
# asked the older question instead.
fake_db "$work/db-old" 0 "aabbbccddeeffgghhiij"
old_query=$(run_bundle_check "$work/up-newer" "PATH=$work/db-old:\$PATH && moving_query")
if printf '%s' "$old_query" | grep -q 'platform_applied_revision' ||
	! printf '%s' "$old_query" | grep -q 'smtp_applied_revision < smtp_revision'; then
	report fail "a database from before the platform's generation is asked the older question"
	printf '%s\n' "$old_query"
else
	report pass "a database from before the platform's generation is asked the older question"
fi

moved=$(run_bundle_check "$work/up-newer" "PATH=$work/db-new:\$PATH && moving_projects")
if [ "$moved" = "aabbbccddeeffgghhiij" ]; then
	report pass "the projects a Helm run is on are read from the database"
else
	report fail "the projects a Helm run is on are read from the database (got '$moved')"
fi

# A project whose Postgres is not ready is named after the moves, and one whose
# workloads are all ready is not.
mkdir -p "$work/db-serving"
cat >"$work/db-serving/k3s" <<'EOF'
#!/usr/bin/env bash
case "$*" in
*"app=sibilla-db"*) printf 'sibilla-db-0' ;;
*"select ref from projects"*) printf 'aaaaaaaaaaaaaaaaaaaa\nbbbbbbbbbbbbbbbbbbbb\n' ;;
*"-n aaaaaaaaaaaaaaaaaaaa"*) printf '1 1\n1 1\n' ;;
*"-n bbbbbbbbbbbbbbbbbbbb"*) printf '1 1\n1 \n' ;;
esac
EOF
chmod 0755 "$work/db-serving/k3s"
not_serving=$(run_bundle_check "$work/up-newer" "PATH=$work/db-serving:\$PATH && not_serving_projects")
if [ "$not_serving" = "bbbbbbbbbbbbbbbbbbbb " ]; then
	report pass "a project whose Postgres is not ready is named after the moves"
else
	report fail "a project whose Postgres is not ready is named after the moves (got '$not_serving')"
fi

# --- the room the images need ---------------------------------------------------

# check_upgrade_space asks for three times images.tar. The df here says 1 MiB is
# free whatever the host has.
one_mib_free='df() { printf "Avail\n1048576\n"; }'
printf 'images\n' >"$work/up-newer/images.tar"
expect_passes "a server with room for the images is taken" \
	run_bundle_check "$work/up-newer" "$one_mib_free; check_upgrade_space"
mkdir -p "$work/up-big"
cp -r "$work/up-newer/." "$work/up-big/"
truncate -s 1M "$work/up-big/images.tar"
expect_fails "a server without room for the images is refused" \
	"free for the images" \
	run_bundle_check "$work/up-big" "$one_mib_free; check_upgrade_space"

# --- what --upgrade takes -------------------------------------------------------

expect_fails "--upgrade refuses another option" \
	"--upgrade takes no other option" \
	run_bundle_check "$work/up-newer" "parse_args --upgrade --domain example.test"
expect_fails "--upgrade refuses a certificate to apply" \
	"--upgrade takes no other option" \
	run_bundle_check "$work/up-newer" "parse_args --upgrade --tls-cert c.pem --tls-key k.pem"
expect_passes "--upgrade alone is taken" \
	run_bundle_check "$work/up-newer" "parse_args --upgrade"

# --- the backup options ---------------------------------------------------------

mkdir -p "$work/backup"
printf 'GKtest\nsecret\n' >"$work/backup/credentials"
chmod 600 "$work/backup/credentials"
printf -- '-----BEGIN PGP PUBLIC KEY BLOCK-----\nAAAA\n-----END PGP PUBLIC KEY BLOCK-----\n' >"$work/backup/public.asc"
printf -- '-----BEGIN PGP PRIVATE KEY BLOCK-----\nAAAA\n-----END PGP PRIVATE KEY BLOCK-----\n' >"$work/backup/private.asc"
backup_args="--backup-s3-endpoint https://s3.example.test --backup-s3-bucket sibilla-test --backup-s3-credentials-file $work/backup/credentials"
expect_passes "--upgrade takes the backup options" \
	run_bundle_check "$work/up-newer" "parse_args --upgrade $backup_args --backup-public-key $work/backup/public.asc && read_backup_files"
expect_fails "the backup options go four together" \
	"backups need all four" \
	run_bundle_check "$work/up-newer" "parse_args --upgrade $backup_args"
expect_fails "a private key given as the public one is refused" \
	"is a private key" \
	run_bundle_check "$work/up-newer" "parse_args --upgrade $backup_args --backup-public-key $work/backup/private.asc && read_backup_files"
cp "$work/backup/credentials" "$work/backup/open-credentials"
chmod 644 "$work/backup/open-credentials"
expect_fails "credentials others can read are refused" \
	"readable by others" \
	run_bundle_check "$work/up-newer" "parse_args --upgrade --backup-s3-endpoint https://s3.example.test --backup-s3-bucket sibilla-test --backup-s3-credentials-file $work/backup/open-credentials --backup-public-key $work/backup/public.asc && read_backup_files"
expect_fails "an endpoint that is not a URL is refused" \
	"must be a URL" \
	run_bundle_check "$work/up-newer" "parse_args --upgrade --backup-s3-endpoint s3.example.test --backup-s3-bucket sibilla-test --backup-s3-credentials-file $work/backup/credentials --backup-public-key $work/backup/public.asc"

expect_passes "--backup-take-over goes with the backup options" \
	run_bundle_check "$work/up-newer" "parse_args --domain example.test --admin-email a@example.test --with-test-mail --acme-email a@example.test $backup_args --backup-public-key $work/backup/public.asc --backup-take-over"
expect_passes "--upgrade takes --backup-take-over alone, for the prefix it has" \
	run_bundle_check "$work/up-newer" "parse_args --upgrade --backup-take-over"
expect_fails "--backup-take-over without backups is refused" \
	"--backup-take-over goes with the backup options" \
	run_bundle_check "$work/up-newer" "parse_args --domain example.test --admin-email a@example.test --with-test-mail --acme-email a@example.test --backup-take-over"

# --- restoring the platform database ----------------------------------------------

expect_passes "--restore-platform takes latest" \
	run_bundle_check "$work/up-newer" "parse_args --restore-platform latest"
expect_passes "--restore-platform takes a time and an archive" \
	run_bundle_check "$work/up-newer" "parse_args --restore-platform 2026-11-27T10:00:05.25+01:00 --restore-from 7713986244622254123"
expect_fails "--restore-platform refuses a time it cannot read" \
	"latest or an RFC 3339 time" \
	run_bundle_check "$work/up-newer" "parse_args --restore-platform yesterday"
expect_fails "--restore-platform takes no other option" \
	"takes no other option but --restore-from" \
	run_bundle_check "$work/up-newer" "parse_args --restore-platform latest --domain example.test"
expect_fails "--restore-from without --restore-platform is refused" \
	"--restore-from goes with --restore-platform" \
	run_bundle_check "$work/up-newer" "parse_args --upgrade --restore-from 1"
expect_fails "--restore-from takes a system identifier" \
	"a number" \
	run_bundle_check "$work/up-newer" "parse_args --restore-platform latest --restore-from ../x"

# --- the proxies in front ----------------------------------------------------------

fresh_args="--domain example.test --admin-email a@example.test --with-test-mail --acme-email a@example.test"
# shellcheck disable=SC2016 # the snippets run inside run_bundle_check's subshell
taken=$(run_bundle_check "$work/up-newer" "parse_args $fresh_args --trusted-proxies 'cloudflare, 203.0.113.0/24,2001:db8::/32' && printf %s \"\$trusted_proxies\"")
if [ "$taken" = "cloudflare,203.0.113.0/24,2001:db8::/32" ]; then
	report pass "--trusted-proxies takes cloudflare and IPv4 and IPv6 ranges"
else
	report fail "--trusted-proxies takes cloudflare and IPv4 and IPv6 ranges (got '$taken')"
fi
expect_passes "--upgrade takes --trusted-proxies" \
	run_bundle_check "$work/up-newer" "parse_args --upgrade --trusted-proxies cloudflare"
none=$(run_bundle_check "$work/up-newer" "parse_args --upgrade --trusted-proxies none && printf '[%s]' \"\$trusted_proxies\"")
if [ "$none" = "[]" ]; then
	report pass "--trusted-proxies none is no proxy"
else
	report fail "--trusted-proxies none is no proxy (got '$none')"
fi
for bad in 203.0.113.7 203.0.113.0/33 256.0.0.0/8 010.0.0.0/8 2001:db8:::/32 2001:db8::1::/64 1:2:3:4:5:6:7:8:9/64 \
	fe80::1%eth0/64 cloudfare none,cloudflare 203.0.113.0/24,,cloudflare ''; do
	expect_fails "--trusted-proxies refuses '$bad'" \
		"--trusted-proxies takes cloudflare" \
		run_bundle_check "$work/up-newer" "parse_args --upgrade --trusted-proxies '$bad'"
done
expect_fails "--restore-platform takes no --trusted-proxies" \
	"takes no other option but --restore-from" \
	run_bundle_check "$work/up-newer" "parse_args --restore-platform latest --trusted-proxies cloudflare"

# cloudflare is spelled out as the pinned ranges, the others are kept as given.
# shellcheck disable=SC2016 # the snippets run inside run_bundle_check's subshell
ranges=$(run_bundle_check "$work/up-newer" 'trusted_proxies=cloudflare,203.0.113.0/24 && trusted_ranges')
if [[ "$ranges" == 173.245.48.0/20,*,2c0f:f248::/32,203.0.113.0/24 ]]; then
	report pass "cloudflare is the pinned ranges"
else
	report fail "cloudflare is the pinned ranges (got '$ranges')"
fi

# Traefik keeps X-Forwarded-For from those ranges on both entrypoints, and from
# nobody without them.
# shellcheck disable=SC2016 # the snippets run inside run_bundle_check's subshell
run_bundle_check "$work/up-newer" \
	"trusted_proxies=cloudflare,203.0.113.0/24 && render_https '$repo' '$work/https-proxies' example.test '' '' \"\$(trusted_ranges)\""
render_https_direct=$(run_bundle_check "$work/up-newer" "render_https '$repo' '$work/https-direct' example.test '' '' && printf rendered")
trusted_line='          trustedIPs: ["173.245.48.0/20", "103.21.244.0/22", '
if [ "$(grep -cF -- "$trusted_line" "$work/https-proxies/https.yaml")" = 2 ] &&
	grep -qF '"2c0f:f248::/32", "203.0.113.0/24"]' "$work/https-proxies/https.yaml" &&
	[ "$(grep -A3 -E '^      (web|websecure):$' "$work/https-proxies/https.yaml" | grep -c 'trustedIPs: \[')" = 2 ]; then
	report pass "Traefik trusts the ranges on both entrypoints"
else
	report fail "Traefik trusts the ranges on both entrypoints"
	cat "$work/https-proxies/https.yaml"
fi
if [ "$render_https_direct" = rendered ] &&
	[ "$(grep -cxF '          trustedIPs: []' "$work/https-direct/https.yaml")" = 2 ]; then
	report pass "Traefik trusts no proxy without --trusted-proxies"
else
	report fail "Traefik trusts no proxy without --trusted-proxies"
	cat "$work/https-direct/https.yaml"
fi

# The record keeps the option as given, an upgrade keeps the record's, and an
# upgrade given the option replaces it.
# shellcheck disable=SC2016 # the snippets run inside run_bundle_check's subshell
kept=$(run_bundle_check "$work/up-newer" \
	"domain=example.test admin_email=me@example.test smtp_host=smtp.example.test with_test_mail=false \
	 acme_email=me@example.test trusted_proxies=cloudflare && record_install && grep '^TRUSTED_PROXIES=' \$state_file")
if [ "$kept" = TRUSTED_PROXIES=cloudflare ]; then
	report pass "a fresh install records its trusted proxies"
else
	report fail "a fresh install records its trusted proxies (got '$kept')"
fi
write_record "$work/up-newer" "6b87484" "2026-11-24T21:45:56+01:00"
printf 'TRUSTED_PROXIES=cloudflare\n' >>"$work/up-newer/state/install.env"
# shellcheck disable=SC2016 # the snippets run inside run_bundle_check's subshell
reapplied=$(run_bundle_check "$work/up-newer" \
	'parse_args --upgrade && read_install_record && record_upgraded && { trusted_proxies_change && printf change || printf same; } &&
	 printf " %s " "$trusted_proxies" && grep -c "^TRUSTED_PROXIES=cloudflare$" $state_file')
if [ "$reapplied" = "same cloudflare 1" ]; then
	report pass "an upgrade keeps the recorded trusted proxies"
else
	report fail "an upgrade keeps the recorded trusted proxies (got '$reapplied')"
fi
# shellcheck disable=SC2016 # the snippets run inside run_bundle_check's subshell
removed=$(run_bundle_check "$work/up-newer" \
	'parse_args --upgrade --trusted-proxies none && read_install_record && { trusted_proxies_change && printf change || printf same; } &&
	 record_upgraded && printf " [%s] " "$(trusted_ranges)" && grep -c "^TRUSTED_PROXIES" $state_file')
if [ "$removed" = "change [] 1" ] && grep -qx 'TRUSTED_PROXIES=' "$work/up-newer/state/install.env"; then
	report pass "an upgrade with --trusted-proxies none removes them"
else
	report fail "an upgrade with --trusted-proxies none removes them (got '$removed')"
	cat "$work/up-newer/state/install.env"
fi
# shellcheck disable=SC2016 # the snippets run inside run_bundle_check's subshell
changed=$(run_bundle_check "$work/up-newer" \
	'parse_args --upgrade --trusted-proxies 198.51.100.0/24 && read_install_record && record_upgraded &&
	 grep "^TRUSTED_PROXIES=" $state_file')
if [ "$changed" = "TRUSTED_PROXIES=198.51.100.0/24" ]; then
	report pass "an upgrade with --trusted-proxies replaces them"
else
	report fail "an upgrade with --trusted-proxies replaces them (got '$changed')"
fi

# --- backups off ------------------------------------------------------------------

# shellcheck disable=SC2016 # the snippets run inside run_bundle_check's subshell
off=$(run_bundle_check "$work/up-newer" 'k3s() { return 1; }; warn_if_backups_off' 2>&1)
if [ "$(printf '%s\n' "$off" | grep -c 'warning: backups are off')" = 1 ]; then
	report pass "an install without backups ends with one warning line"
else
	report fail "an install without backups ends with one warning line"
	printf '%s\n' "$off"
fi
# shellcheck disable=SC2016 # the snippets run inside run_bundle_check's subshell
on=$(run_bundle_check "$work/up-newer" 'k3s() { :; }; warn_if_backups_off' 2>&1)
if [ -z "$on" ]; then
	report pass "an install with backups has no warning"
else
	report fail "an install with backups has no warning"
	printf '%s\n' "$on"
fi
expect_fails "the platform is not rendered without saying whether backups are on" \
	"needs BACKUPS=on or BACKUPS=off" \
	run_bundle_check "$work/up-newer" "render_platform . '$work/no-backups' DOMAIN=example.test"

# An install id is made once, and kept.
# shellcheck disable=SC2016 # the snippets run inside run_bundle_check's subshell
first_id=$(run_bundle_check "$work/up-newer" 'rm -f "$(install_id_file)"; install_id')
# shellcheck disable=SC2016 # the snippets run inside run_bundle_check's subshell
second_id=$(run_bundle_check "$work/up-newer" 'install_id')
if [[ "$first_id" =~ ^[0-9a-f]{32}$ ]] && [ "$first_id" = "$second_id" ]; then
	report pass "an install id is made once and kept"
else
	report fail "an install id is made once and kept ('$first_id', then '$second_id')"
fi

# These cases are about what comes after the root check, so they start with a
# require_root that passes.
# shellcheck disable=SC2016 # the snippets run inside run_bundle_check's subshell
expect_fails "--upgrade with no install is refused" \
	"there is no Sibilla install on this machine" \
	run_bundle_check "$work/up-newer" 'require_root() { :; }; rm -f $state_file; run_upgrade'
# An install record whose k3s is not ours: the marker is what says it is.
# shellcheck disable=SC2016 # the snippet runs inside run_bundle_check's subshell
expect_fails "--upgrade refuses a k3s this install did not make" \
	"was not made by this install" \
	run_bundle_check "$work/up-newer" \
	'require_root() { :; }; write_record "'"$work/up-newer"'" 6b87484 2026-11-24T21:45:56+01:00; rm -f $state_dir/owned-by-sibilla-install; run_upgrade'

# A plain run from another bundle says the command to upgrade instead of
# "nothing else to do".
write_record "$work/up-newer" "6b87484" "2026-11-24T21:45:56+01:00"
plain=$(run_bundle_check "$work/up-newer" 'domain=example.test; say_upgrade')
if printf '%s\n' "$plain" | grep -qF 'sudo ./install.sh --upgrade'; then
	report pass "a plain run from another bundle says the command to upgrade"
else
	report fail "a plain run from another bundle says the command to upgrade"
	printf '%s\n' "$plain"
fi
# The same bundle is "nothing else to do", not the upgrade hint.
write_record "$work/up-newer" "newer" "2026-11-26T10:00:00+01:00"
other=$(run_bundle_check "$work/up-newer" 'bundle_is_another_version && printf another || printf same')
if [ "$other" = same ]; then
	report pass "a plain run from the same bundle is not the upgrade hint"
else
	report fail "a plain run from the same bundle is not the upgrade hint (got '$other')"
fi

# --- the breaks this suite is here to catch -------------------------------------

# A dump check that takes any file for whole: the truncated one passes.
broken=$(broken_install dump-always-whole 's|^check_dump() {$|check_dump() { return 0;|')
broken_rc=0
# shellcheck disable=SC1091 # the copy of the install is made by this script
(cd "$work/up-newer" && (set +e; . "$broken/install-functions.sh"; check_dump "$work/dumps/truncated.sql.gz") >/dev/null 2>&1) || broken_rc=$?
if [ "$broken_rc" -eq 0 ]; then
	report pass "a dump check that takes any file for whole is caught (a truncated dump passes it)"
else
	report fail "a dump check that takes any file for whole is caught"
fi

# A version check that refuses nothing: an older bundle is accepted.
broken=$(broken_install no-version-check 's|^refuse_other_bundle() {$|refuse_other_bundle() { return 0;|')
write_record "$work/up-older" "6b87484" "2026-11-24T21:45:56+01:00"
broken_rc=0
# shellcheck disable=SC1091 # the copy of the install is made by this script
(cd "$work/up-older" && (set +e; . "$broken/install-functions.sh"; refuse_other_bundle) >/dev/null 2>&1) || broken_rc=$?
if [ "$broken_rc" -eq 0 ]; then
	report pass "a version check that refuses nothing is caught (an older bundle is accepted)"
else
	report fail "a version check that refuses nothing is caught"
fi

# A rerun that does not find the first dump: it dumps and keeps the manifests
# again, over the ones the first run kept.
broken=$(broken_install forgets-the-dump 's|^unfinished_dump() {$|unfinished_dump() { return 1;|')
broken_rc=0
# shellcheck disable=SC1091,SC2034 # the copy of the install is made by this script
(cd "$work/up-newer" && . "$broken/install-functions.sh" && state_dir="$work/up-newer/state" &&
	mark_upgrade_started && dump_file=$state_dir/backups/upgrade-first/platform.sql.gz && mark_upgrade_dumped &&
	unfinished_dump >/dev/null) || broken_rc=$?
rm -f "$work/up-newer/state/upgrade-in-progress"
if [ "$broken_rc" -ne 0 ]; then
	report pass "a rerun that forgets the first dump is caught (it would keep the manifests again)"
else
	report fail "a rerun that forgets the first dump is caught"
fi

if [ "$failures" -ne 0 ]; then
	printf '\n%d install preflight case(s) failed\n' "$failures"
	exit 1
fi

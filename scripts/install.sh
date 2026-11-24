#!/usr/bin/env bash
# Installs the whole platform on a fresh Ubuntu server from the bundle this
# script sits in. Running it twice with the same arguments changes nothing.
set -euo pipefail

bundle=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
# the versions file ships in the bundle
source "$bundle/versions.env"
# shellcheck disable=SC1091
# the manifest renderer, shared with the local environment
source "$bundle/manifests.sh"
# shellcheck disable=SC1091
# what the bundle was built from, so the image tags are the ones it carries
source "$bundle/bundle.env"

state_dir=/var/lib/sibilla
config_dir=/etc/sibilla
state_file="$state_dir/install.env"
# owned_marker is written before k3s is installed, so a failed install can be
# retried and a k3s this install did not make is still refused.
owned_marker="$state_dir/owned-by-sibilla-install"
password_file="$state_dir/admin-password"
kubeconfig=/etc/rancher/k3s/k3s.yaml
resolv_conf="$config_dir/resolv.conf"
namespace=sibilla-system
operator_namespace=supabase-operator

domain=""
admin_email=""
smtp_host=""
smtp_port="25"
smtp_sender="Sibilla"
with_test_mail=false
acme_email=""
tls_cert=""
tls_key=""

# The image tags the bundle carries, from bundle.env, and the URLs the summary
# prints; main sets them.
# shellcheck disable=SC2154 # SIBILLA_BUNDLE_VERSION comes from bundle.env
api_image="sibilla.local/sibilla-api:$SIBILLA_BUNDLE_VERSION"
router_image="sibilla.local/sibilla-router:$SIBILLA_BUNDLE_VERSION"
console_image="sibilla.local/sibilla-console:$SIBILLA_BUNDLE_VERSION"
mailpit_image=""
api_url=""
console_url=""

note() { printf '   > %s\n' "$*"; }
die() { printf 'install: %s\n' "$*" >&2; exit 1; }
step() { printf '\n==> %s\n' "$*"; }

usage() {
	cat <<'EOF'
usage: sudo ./install.sh --domain <domain> --admin-email <email> [options]

  --domain <d>          the domain projects live under: a project is
                        <ref>.<d>, the API api.<d>, the console console.<d>
  --admin-email <e>     the first user, and the address the admin password
                        belongs to
  --with-test-mail      install Mailpit at mail.<domain> and send every
                        project's mail there (test installs only)
  --smtp-host <h>       the SMTP server a project's auth sends mail through
  --smtp-port <p>       its port, 25 by default
  --smtp-sender <name>  the sender name that mail carries
  --acme-email <e>      get every certificate from Let's Encrypt, which
                        writes to this address about the account
  --tls-cert <file>     a certificate (PEM, with its chain) for *.<d>,
  --tls-key <file>      *.studio.<d> and *.site.<d>, and its key, instead of
                        Let's Encrypt
  -h, --help            this text

Every host answers on HTTPS (443); port 80 only redirects. Pass --acme-email,
or --tls-cert and --tls-key. To renew a certificate you brought, run the
install again with the new files. The admin password is written to
/var/lib/sibilla/admin-password (mode 600) and printed once.
EOF
}

parse_args() {
	while [ $# -gt 0 ]; do
		case "$1" in
		--domain) domain=${2:-}; shift 2 || die "--domain needs a value" ;;
		--admin-email) admin_email=${2:-}; shift 2 || die "--admin-email needs a value" ;;
		--with-test-mail) with_test_mail=true; shift ;;
		--smtp-host) smtp_host=${2:-}; shift 2 || die "--smtp-host needs a value" ;;
		--smtp-port) smtp_port=${2:-}; shift 2 || die "--smtp-port needs a value" ;;
		--smtp-sender) smtp_sender=${2:-}; shift 2 || die "--smtp-sender needs a value" ;;
		--acme-email) acme_email=${2:-}; shift 2 || die "--acme-email needs a value" ;;
		--tls-cert) tls_cert=${2:-}; shift 2 || die "--tls-cert needs a value" ;;
		--tls-key) tls_key=${2:-}; shift 2 || die "--tls-key needs a value" ;;
		-h | --help) usage; exit 0 ;;
		*) usage >&2; die "unknown argument: $1" ;;
		esac
	done
	[ -n "$domain" ] || { usage >&2; die "--domain is required"; }
	[ -n "$admin_email" ] || { usage >&2; die "--admin-email is required"; }
	[[ "$domain" =~ ^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$ ]] ||
		die "--domain must be a DNS name, not '$domain'"
	[[ "$admin_email" == *@*.* ]] || die "--admin-email must be an email address, not '$admin_email'"
	if [ "$with_test_mail" = true ] && [ -n "$smtp_host" ]; then
		die "--with-test-mail and --smtp-host are two ways to choose mail: pick one"
	fi
	[ "$with_test_mail" = true ] || [ -n "$smtp_host" ] ||
		die "a project's auth sends mail: pass --smtp-host, or --with-test-mail for a test install"
	if [ "$with_test_mail" = true ]; then
		smtp_host="mailpit.$namespace.svc"
		smtp_port=25
		smtp_sender="Sibilla test mail"
	fi
	[[ "$smtp_port" =~ ^[0-9]+$ ]] || die "--smtp-port must be a port number, not '$smtp_port'"
	if [ -n "$acme_email" ] && { [ -n "$tls_cert" ] || [ -n "$tls_key" ]; }; then
		die "--acme-email and --tls-cert are two ways to get certificates: pick one"
	fi
	if [ -n "$acme_email" ]; then
		[[ "$acme_email" == *@*.* ]] || die "--acme-email must be an email address, not '$acme_email'"
	else
		[ -n "$tls_cert" ] && [ -n "$tls_key" ] ||
			die "every host is served on HTTPS: pass --acme-email for Let's Encrypt, or --tls-cert and --tls-key"
	fi
}

# check_certificate refuses a certificate that would leave a host unverifiable:
# it must cover the platform hosts and any project and Studio host, and the key
# must be its own.
check_certificate() {
	local host
	command -v openssl >/dev/null || die "checking --tls-cert needs openssl (apt-get install openssl)"
	[ -r "$tls_cert" ] || die "cannot read --tls-cert $tls_cert"
	[ -r "$tls_key" ] || die "cannot read --tls-key $tls_key"
	openssl x509 -in "$tls_cert" -noout -checkend 86400 >/dev/null ||
		die "$tls_cert is not a certificate, or it expires within a day"
	for host in "console.$domain" "api.$domain" "any-project.$domain" "any-project.studio.$domain" "any-project.site.$domain"; do
		openssl x509 -in "$tls_cert" -noout -checkhost "$host" | grep -q ' does match ' ||
			die "$tls_cert does not cover $host: it needs *.$domain, *.studio.$domain and *.site.$domain"
	done
	[ "$(openssl x509 -in "$tls_cert" -noout -pubkey)" = "$(openssl pkey -in "$tls_key" -pubout 2>/dev/null)" ] ||
		die "$tls_key is not the key of $tls_cert"
}

# --- preflight ------------------------------------------------------------------

require_root() {
	[ "$(id -u)" -eq 0 ] || die "run this as root: sudo ./install.sh ..."
}

require_arch() {
	[ "$(uname -m)" = x86_64 ] || die "the bundle holds amd64 binaries; this machine is $(uname -m)"
	command -v systemctl >/dev/null || die "this install needs systemd"
	command -v curl >/dev/null || die "this install needs curl (apt-get install curl)"
}

# verify_bundle refuses a bundle whose files are not the pinned ones, so a
# truncated copy or a swapped binary is caught before anything runs as root.
verify_bundle() {
	local file want
	step "checking the bundle"
	for file in k3s helm images.tar "charts/$OPERATOR_CHART.tgz" charts/cert-manager.tgz; do
		[ -f "$bundle/$file" ] || die "the bundle has no $file"
	done
	[ -f "$bundle/SHA256SUMS" ] || die "the bundle has no SHA256SUMS"
	(cd "$bundle" && sha256sum -c --quiet SHA256SUMS) ||
		die "the bundle does not match its SHA256SUMS: copy it again"
	want=$K3S_SHA256_AMD64
	[ "$(sha256sum "$bundle/k3s" | cut -d' ' -f1)" = "$want" ] ||
		die "$bundle/k3s is not the pinned k3s $K3S_VERSION (sha256 $want)"
	want=$HELM_SHA256_AMD64
	[ "$(sha256sum "$bundle/helm" | cut -d' ' -f1)" = "$want" ] ||
		die "$bundle/helm is not the pinned helm $HELM_VERSION (sha256 $want)"
	note "k3s $K3S_VERSION, helm $HELM_VERSION and the chart are the pinned ones"
}

# state_value <key>: one value out of the install record, empty when there is none.
state_value() {
	[ -f "$state_file" ] || return 0
	sed -n "s/^$1=//p" "$state_file" | tail -1
}

# already_installed says whether this exact install has been done: the record
# exists and every argument matches it.
already_installed() {
	[ -f "$state_file" ] || return 1
	[ "$(state_value DOMAIN)" = "$domain" ] &&
		[ "$(state_value ADMIN_EMAIL)" = "$admin_email" ] &&
		[ "$(state_value SMTP_HOST)" = "$smtp_host" ] &&
		[ "$(state_value SMTP_PORT)" = "$smtp_port" ] &&
		[ "$(state_value SMTP_SENDER)" = "$smtp_sender" ] &&
		[ "$(state_value TEST_MAIL)" = "$with_test_mail" ] &&
		[ "$(state_value TLS)" = "$(tls_source)" ]
}

# tls_source is what the install record keeps of the certificate choice: the
# ACME address, or "own" for a certificate the operator brings, whose files may
# change on every run.
tls_source() {
	if [ -n "$acme_email" ]; then printf 'acme:%s' "$acme_email"; else printf own; fi
}

# refuse_foreign_k3s refuses a machine whose k3s this install did not make.
# Anything else may own port 80, 5432 or the kubeconfig, and rewriting it would
# take somebody else's cluster away.
refuse_foreign_k3s() {
	if [ ! -f "$owned_marker" ] &&
		{ [ -e /etc/systemd/system/k3s.service ] || [ -d /var/lib/rancher/k3s ]; }; then
		die "this machine already runs k3s that this install did not make. Remove it first, or install on a fresh server."
	fi
}

port_free() { # port
	! ss -Hltn "sport = :$1" 2>/dev/null | grep -q .
}

port_listener() { # port
	ss -Hltnp "sport = :$1" 2>/dev/null | tail -1
}

# our_k3s_running says whether the k3s holding the ports is the one this
# install made: a retry after a failed install finds its own k3s on 80.
our_k3s_running() {
	[ -f "$owned_marker" ] && systemctl is-active --quiet k3s.service
}

# refuse_taken_ports refuses before k3s starts, because the ingress binds 80
# and the 5432 router is a LoadBalancer the node answers on directly.
refuse_taken_ports() {
	if our_k3s_running; then
		return 0
	fi
	local port
	for port in 80 443 5432; do
		port_free "$port" ||
			die "port $port is taken, and the platform needs it. What listens: $(port_listener "$port")"
	done
}

# --- the kubelet's resolv.conf --------------------------------------------------

# write_resolv_conf gives the kubelet a resolv.conf without the host's search
# domains. With them, and ndots:5, every in-cluster lookup from Go also waits on
# the host's resolvers, seconds per query.
write_resolv_conf() {
	local servers server
	servers=$(awk '$1 == "nameserver" && $2 !~ /^127\./ { print $2 }' /etc/resolv.conf | sort -u | head -3)
	if [ -z "$servers" ] && command -v resolvectl >/dev/null; then
		# systemd-resolved keeps the real resolvers per link; the stub
		# resolv.conf only ever names 127.0.0.53.
		servers=$(resolvectl dns 2>/dev/null |
			grep -oE '([0-9]{1,3}\.){3}[0-9]{1,3}' |
			grep -v '^127\.' | sort -u | head -3)
	fi
	[ -n "$servers" ] ||
		die "no nameserver to give the kubelet: /etc/resolv.conf has only loopback resolvers and resolvectl named none"
	mkdir -p "$config_dir"
	{
		echo "# Written by the Sibilla install. The kubelet hands this to every pod."
		echo "# The host's search domains are left out on purpose: with them every"
		echo "# in-cluster lookup from Go also waits on the host's resolvers."
		for server in $servers; do echo "nameserver $server"; done
	} >"$resolv_conf"
	note "kubelet resolv.conf: $(awk '$1 == "nameserver" { printf "%s ", $2 }' "$resolv_conf")"
}

# --- the host -------------------------------------------------------------------

# raise_inotify_limit lifts fs.inotify.max_user_instances, because Envoy aborts
# at the kernel default of 128. It is per user on the whole host, not namespaced.
raise_inotify_limit() {
	local current
	current=$(cat /proc/sys/fs/inotify/max_user_instances)
	if [ "$current" -ge "$INOTIFY_WANTED" ]; then
		return 0
	fi
	printf 'fs.inotify.max_user_instances = %s\n' "$INOTIFY_WANTED" >/etc/sysctl.d/90-sibilla.conf
	sysctl -q -p /etc/sysctl.d/90-sibilla.conf >/dev/null
	note "fs.inotify.max_user_instances raised from $current to $INOTIFY_WANTED (persisted in /etc/sysctl.d/90-sibilla.conf)"
}

# --- k3s ------------------------------------------------------------------------

install_k3s() {
	step "installing k3s $K3S_VERSION"
	install -m 0755 "$bundle/k3s" /usr/local/bin/k3s
	mkdir -p /etc/rancher/k3s
	cat >/etc/rancher/k3s/config.yaml <<EOF
# Written by the Sibilla install.
resolv-conf: $resolv_conf
EOF
	cat >/etc/systemd/system/k3s.service <<'EOF'
[Unit]
Description=Lightweight Kubernetes
Documentation=https://k3s.io
Wants=network-online.target
After=network-online.target

[Install]
WantedBy=multi-user.target

[Service]
Type=notify
EnvironmentFile=-/etc/default/%N
EnvironmentFile=-/etc/sysconfig/%N
KillMode=process
Delegate=yes
User=root
LimitNOFILE=1048576
LimitNPROC=infinity
LimitCORE=infinity
TasksMax=infinity
TimeoutStartSec=0
Restart=always
RestartSec=5s
ExecStartPre=-/sbin/modprobe br_netfilter
ExecStartPre=-/sbin/modprobe overlay
ExecStart=/usr/local/bin/k3s server
EOF
	systemctl daemon-reload
	systemctl enable k3s.service >/dev/null 2>&1
	systemctl restart k3s.service
	note "waiting for the node"
	local _
	for _ in $(seq 90); do
		[ -f "$kubeconfig" ] && k3s kubectl get nodes 2>/dev/null | grep -q ' Ready ' && break
		sleep 2
	done
	k3s kubectl wait --for=condition=Ready node --all --timeout=300s >/dev/null ||
		die "the node did not become ready: journalctl -u k3s"
	# The Helm CLI and everything after it talk to the same cluster as k3s
	# kubectl does; without this helm looks for a kubeconfig on localhost:8080.
	export KUBECONFIG="$kubeconfig"
	note "node ready"
}

# --- images ---------------------------------------------------------------------

import_images() {
	step "importing the platform images"
	k3s ctr images import "$bundle/images.tar" >/dev/null || die "cannot import $bundle/images.tar"
	local image
	for image in "$api_image" "$router_image" "$console_image"; do
		k3s ctr images ls -q | grep -qx "$image" || die "$image is not in the cluster after the import"
	done
	note "api, console and router imported"
}

# --- the operator and the platform ----------------------------------------------

install_operator() {
	step "installing the $OPERATOR_CHART chart $CHART_VERSION"
	install -m 0755 "$bundle/helm" /usr/local/bin/helm
	timeout 600 helm upgrade --install "$OPERATOR_CHART" \
		"$bundle/charts/$OPERATOR_CHART.tgz" \
		--namespace "$operator_namespace" --create-namespace \
		--wait --timeout 10m >/dev/null ||
		die "the operator chart did not install and become ready"
	note "operator ready"
}

# --- HTTPS -----------------------------------------------------------------------

# install_https makes Traefik serve every host on 443 and redirect 80 (decision
# 0018): with the operator's certificate as the default one, or with cert-manager
# and Let's Encrypt.
install_https() {
	step "setting up HTTPS"
	mkdir -p "$state_dir/manifests"
	k3s kubectl create namespace "$namespace" >/dev/null 2>&1 || true
	# k3s installs Traefik's CRDs a little after the node is ready. kubectl wait
	# fails at once on a CRD with no status yet, so poll the condition instead.
	local _ established=""
	for _ in $(seq 120); do
		established=$(k3s kubectl get crd tlsstores.traefik.io \
			-o jsonpath='{.status.conditions[?(@.type=="Established")].status}' 2>/dev/null || true)
		[ "$established" = True ] && break
		sleep 5
	done
	[ "$established" = True ] || die "Traefik's TLSStore CRD did not appear"
	if [ -n "$acme_email" ]; then
		install_cert_manager
		render_manifest "$bundle/deploy/letsencrypt.yaml" "$state_dir/manifests/letsencrypt.yaml" \
			"ACME_EMAIL=$acme_email" || die "cannot render the Let's Encrypt issuer"
		k3s kubectl apply -f "$state_dir/manifests/letsencrypt.yaml" >/dev/null ||
			die "cannot apply the Let's Encrypt issuer"
		local hosts="api.$domain, console.$domain"
		[ "$with_test_mail" = true ] && hosts="$hosts, mail.$domain"
		render_https "$bundle" "$state_dir/manifests" "$domain" letsencrypt "$hosts" ||
			die "cannot render the HTTPS manifests"
		k3s kubectl apply -f "$state_dir/manifests/https.yaml" -f "$state_dir/manifests/https-certificate.yaml" >/dev/null ||
			die "cannot apply the HTTPS manifests"
		note "Let's Encrypt issues the platform certificate once api.$domain and console.$domain reach this server on port 80"
	else
		apply_own_certificate
		render_https "$bundle" "$state_dir/manifests" "$domain" "" "" ||
			die "cannot render the HTTPS manifests"
		k3s kubectl apply -f "$state_dir/manifests/https.yaml" >/dev/null ||
			die "cannot apply the HTTPS manifests"
		note "every host is served with $tls_cert"
	fi
}

install_cert_manager() {
	note "installing cert-manager $CERT_MANAGER_CHART_VERSION"
	timeout 600 helm upgrade --install cert-manager "$bundle/charts/cert-manager.tgz" \
		--namespace cert-manager --create-namespace --set crds.enabled=true \
		--wait --timeout 10m >/dev/null ||
		die "cert-manager did not install and become ready"
}

# apply_own_certificate writes the operator's certificate into the Secret the
# default TLSStore names; Traefik picks a changed Secret up on its own.
apply_own_certificate() {
	k3s kubectl create secret tls sibilla-tls -n "$namespace" --cert "$tls_cert" --key "$tls_key" \
		--dry-run=client -o yaml | k3s kubectl apply -f - >/dev/null ||
		die "cannot write the certificate into the cluster"
}

# wait_platform_certificate waits for Let's Encrypt, but a certificate that is
# not there yet is no reason to fail the install: DNS may still be on its way.
wait_platform_certificate() {
	[ -n "$acme_email" ] || return 0
	k3s kubectl wait -n "$namespace" --for=condition=Ready certificate/sibilla-platform --timeout=300s >/dev/null 2>&1 && return 0
	printf 'install: warning: Let'"'"'s Encrypt has not issued the platform certificate yet. Check that api.%s and console.%s resolve to this server and that port 80 is open, then: k3s kubectl describe certificate -n %s sibilla-platform\n' \
		"$domain" "$domain" "$namespace" >&2
}

# ensure_database_password generates the platform database's password once and
# keeps it in a Secret: it is in no manifest, so applying one cannot reset it.
ensure_database_password() {
	if k3s kubectl get secret -n "$namespace" sibilla-db >/dev/null 2>&1; then
		return 0
	fi
	local password
	password=$(head -c 32 /dev/urandom | base64 | tr -d '=+/' | head -c 40)
	# On stdin, not the command line: a command line is visible in ps.
	printf '%s' "$password" | k3s kubectl create secret generic -n "$namespace" sibilla-db --from-file=password=/dev/stdin >/dev/null ||
		die "cannot create the platform database password"
	unset password
}

install_platform() {
	step "installing the platform for $domain"
	k3s kubectl create namespace "$namespace" >/dev/null 2>&1 || true
	ensure_database_password
	render_platform "$bundle" "$state_dir/manifests" \
		"DOMAIN=$domain" \
		"PUBLIC_URL_PORT=" \
		"TLS_ISSUER=$([ -n "$acme_email" ] && printf letsencrypt)" \
		"CONSOLE_URL=https://console.$domain" \
		"API_URL=http://sibilla-api.$namespace.svc" \
		"SMTP_HOST=$smtp_host" \
		"SMTP_PORT=$smtp_port" \
		"SMTP_SENDER=$smtp_sender" \
		"IMAGE_PULL_POLICY=IfNotPresent" \
		"PLATFORM_POSTGRES_IMAGE=$PLATFORM_POSTGRES_IMAGE" \
		"API_IMAGE=$api_image" \
		"ROUTER_IMAGE=$router_image" \
		"CONSOLE_IMAGE=$console_image" \
		"MAILPIT_IMAGE=$mailpit_image" ||
		die "cannot render the platform manifests"
	k3s kubectl apply -f "$state_dir/manifests/platform.yaml" >/dev/null ||
		die "cannot apply the platform manifest"
	if [ "$with_test_mail" = true ]; then
		k3s kubectl apply -f "$state_dir/manifests/mailpit.yaml" >/dev/null ||
			die "cannot apply the Mailpit manifest"
	fi
	note "waiting for the database, the API, the console, the sites server and the router"
	k3s kubectl wait -n "$namespace" --for=condition=Ready pod -l app=sibilla-db --timeout=600s >/dev/null ||
		die "the platform database did not become ready"
	k3s kubectl wait -n "$namespace" --for=condition=Available deployment/sibilla-api --timeout=600s >/dev/null ||
		die "the API did not become available"
	k3s kubectl wait -n "$namespace" --for=condition=Available deployment/sibilla-console --timeout=600s >/dev/null ||
		die "the console did not become available"
	k3s kubectl wait -n "$namespace" --for=condition=Available deployment/sibilla-router --timeout=600s >/dev/null ||
		die "the router did not become available"
	k3s kubectl wait -n "$namespace" --for=condition=Available deployment/sibilla-sites --timeout=600s >/dev/null ||
		die "the sites server did not become available"
	if [ "$with_test_mail" = true ]; then
		k3s kubectl wait -n "$namespace" --for=condition=Available deployment/mailpit --timeout=300s >/dev/null ||
			die "Mailpit did not become ready"
	fi
}

wait_api_ready() {
	local _ code
	for _ in $(seq 60); do
		# -k: this waits for the API, and Let's Encrypt may not have issued yet.
		code=$(curl -k -s -o /dev/null -m 5 -w '%{http_code}' "$api_url/healthz" 2>/dev/null || true)
		[ "$code" = 200 ] && return 0
		sleep 5
	done
	die "the API did not answer $api_url/healthz within 5 minutes"
}

# --- the first user -------------------------------------------------------------

# bootstrap_admin creates the first user and organization and issues its token.
# The password is generated once, kept root-only and printed once.
bootstrap_admin() {
	step "creating the first user $admin_email"
	local pod token password created=false
	if [ ! -s "$password_file" ]; then
		(umask 077 && head -c 24 /dev/urandom | base64 | tr -d '=+/' | head -c 24 >"$password_file")
		created=true
	fi
	password=$(cat "$password_file")
	pod=$(k3s kubectl get pod -n "$namespace" -l app=sibilla-api -o jsonpath='{.items[0].metadata.name}')
	[ -n "$pod" ] || die "no API pod to run the bootstrap in"
	# The password goes in on stdin: a command line is visible in ps.
	token=$(printf '%s\n' "$password" | k3s kubectl exec -i -n "$namespace" "$pod" -- \
		/sibilla-api admin bootstrap --email "$admin_email" --org-slug personal \
		--org-name Personal --max-projects 10 --token-name "install-$(date +%Y%m%d%H%M%S)" \
		--password-stdin) || die "the admin bootstrap failed in the API pod"
	[ -n "$token" ] || die "the admin bootstrap printed no token"
	(umask 077 && printf '%s\n' "$token" >"$state_dir/admin-token")
	if [ "$created" = true ]; then
		note "password written to $password_file (mode 600)"
	else
		note "the existing password in $password_file was set again"
	fi
}

# --- the install ----------------------------------------------------------------

record_install() {
	mkdir -p "$state_dir"
	{
		printf 'DOMAIN=%s\n' "$domain"
		printf 'ADMIN_EMAIL=%s\n' "$admin_email"
		printf 'SMTP_HOST=%s\n' "$smtp_host"
		printf 'SMTP_PORT=%s\n' "$smtp_port"
		printf 'SMTP_SENDER=%s\n' "$smtp_sender"
		printf 'TEST_MAIL=%s\n' "$with_test_mail"
		printf 'TLS=%s\n' "$(tls_source)"
	} >"$state_file"
	chmod 600 "$state_file"
}

print_summary() {
	printf '\nSibilla is installed.\n'
	printf '  console: %s\n' "$console_url"
	printf '  API:     %s\n' "$api_url"
	printf '  projects: https://<ref>.%s\n' "$domain"
	printf '  database: db.<ref>.%s:5432 (TLS, the server name picks the project)\n' "$domain"
	if [ "$with_test_mail" = true ]; then
		printf '  mail:    https://mail.%s\n' "$domain"
	fi
	printf '  first user: %s\n' "$admin_email"
	printf '  its password: %s (root only)\n' "$password_file"
}

main() {
	parse_args "$@"
	require_root
	require_arch
	verify_bundle
	refuse_foreign_k3s
	if [ -z "$acme_email" ]; then
		check_certificate
	fi

	api_url="https://api.$domain"
	console_url="https://console.$domain"
	# shellcheck disable=SC2153 # MAILPIT_IMAGE is the pin, mailpit_image the value
	if [ "$with_test_mail" = true ]; then
		mailpit_image=$MAILPIT_IMAGE
	fi

	if already_installed; then
		if [ -z "$acme_email" ]; then
			apply_own_certificate
			note "certificate $tls_cert applied"
		fi
		# The manifests are applied again, so an install of an earlier version
		# picks up what this one added: the sites server, its Ingress and the
		# read timeout an upload needs. Nothing is recreated, and the database
		# password stays in its Secret.
		install_https
		install_platform
		wait_api_ready
		wait_platform_certificate
		printf 'Sibilla is already installed for %s with these arguments: the platform manifests are applied again.\n' "$domain"
		print_summary
		return 0
	fi

	if [ -f "$state_file" ]; then
		die "this machine already has Sibilla installed for $(state_value DOMAIN); uninstall it first, or run with the arguments it was installed with"
	fi
	refuse_taken_ports
	mkdir -p "$state_dir"
	: >"$owned_marker"
	chmod 600 "$owned_marker"
	raise_inotify_limit
	write_resolv_conf
	install_k3s
	import_images
	install_operator
	install_https
	install_platform
	wait_api_ready
	wait_platform_certificate
	bootstrap_admin
	record_install
	print_summary
}

main "$@"

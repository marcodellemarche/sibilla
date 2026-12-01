#!/usr/bin/env bash
# The local Sibilla environment: one k3d cluster, the pinned community
# operator, the mail catcher and projects, driven through Make targets.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cache="$here/.cache/local-env"
mkdir -p "$cache"

cluster="sibilla-dev"
operator_ns="supabase-operator"
system_ns="sibilla-system"
host_http_port=18000
host_https_port=18443
host_pg_port=5432
domain="sibilla.localhost"
registry_name="sibilla-dev-registry"
registry_port=12345
host_api_port=16443
# Every port is bound to loopback: Docker publishes past the host firewall, and
# the registry takes pushes without a password.
host_ip=127.0.0.1
api_image="localhost:$registry_port/sibilla-api:dev"
router_image="localhost:$registry_port/sibilla-router:dev"
console_image="localhost:$registry_port/sibilla-console:dev"
backup_image="localhost:$registry_port/sibilla-backup:dev"
inotify_limit=/proc/sys/fs/inotify/max_user_instances
# SIBILLA_E2E_SMTP_AUTH=1 makes Mailpit require STARTTLS and a password, so the
# suite runs a magic link through credentials. The default is the open catcher.
smtp_auth=${SIBILLA_E2E_SMTP_AUTH:-0}
smtp_credentials_dir=""
mailpit_tls_secret=mailpit-tls
# mailpit_ca is the authority the catcher's certificate is signed with, which
# the platform hands every project. write_mailpit_tls sets it.
mailpit_ca=""

# shellcheck disable=SC1091
# the versions file is part of the repository
source "$here/deploy/versions.env"
# shellcheck disable=SC1091
# the manifest renderer, shared with the server install
source "$here/scripts/manifests.sh"
# shellcheck disable=SC1091
# the local S3 server and the backup keys, shared with the upgrade test
source "$here/scripts/dev-s3.sh"
# The key pair and the S3 key of the environment's backups: the private key is
# what a restore test hands the platform.
backup_dir="$cache/backup"
# shellcheck disable=SC2153
read -ra preload_images -d "" <<<"$PRELOAD_IMAGES" || true
preload_images+=("$MAILPIT_IMAGE" "$PLATFORM_POSTGRES_IMAGE" "$DEV_S3_IMAGE")

# One architecture for everything this script downloads, decided once. The
# cache path carries it so a binary of the other architecture is never reused.
case "$(uname -m)" in
x86_64) host_arch=amd64 ;;
aarch64) host_arch=arm64 ;;
*)
	printf 'FAIL: unsupported architecture %s: k3d is downloaded for amd64 and arm64 only\n' "$(uname -m)" >&2
	exit 1
	;;
esac
k3d_sha256_var="K3D_SHA256_${host_arch^^}"

k3d="$cache/bin/k3d-$K3D_VERSION-$host_arch"
export KUBECONFIG="$cache/kubeconfig"
# The local CA every HTTPS host is signed with (decision 0018). It outlives the
# cluster, so a client that trusts it once keeps trusting it.
ca_cert="$cache/ca.crt"
ca_key="$cache/ca.key"
node_name="k3d-$cluster-server-0"

note() { printf '   > %s\n' "$*"; }
die() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }

# sibilla_version is what the console's CLI binaries say they are, the tree's own
# description, which is what scripts/cli.sh writes at link time.
sibilla_version() { git -C "$here" describe --tags --always --dirty 2>/dev/null || echo dev; }

require_tools() {
	for tool in docker kubectl helm curl awk openssl; do
		command -v "$tool" >/dev/null || die "missing tool: $tool"
	done
}

# --- k3d ------------------------------------------------------------------------

download_k3d() {
	local want="${!k3d_sha256_var:-}"
	[ -n "$want" ] || die "$k3d_sha256_var is not set in deploy/versions.env"
	mkdir -p "$(dirname "$k3d")"
	[ -x "$k3d" ] && return 0
	local url="https://github.com/k3d-io/k3d/releases/download/$K3D_VERSION/k3d-linux-$host_arch"
	curl -fsSL "$url" -o "$k3d.download" || die "cannot download $url"
	local got
	got=$(sha256sum "$k3d.download" | awk '{print $1}')
	if [ "$got" != "$want" ]; then
		rm -f "$k3d.download"
		die "k3d checksum mismatch for $url (got $got, want $want)"
	fi
	chmod +x "$k3d.download"
	mv "$k3d.download" "$k3d"
}

pull_image() {
	docker image inspect "$1" >/dev/null 2>&1 && return 0
	local attempt
	for attempt in 1 2 3; do
		timeout 1800 docker pull -q "$1" >/dev/null && return 0
		sleep $((attempt * 10))
	done
	return 1
}

# Pulling into the host's Docker once and importing into the node keeps
# readiness about the operator, not about download speed.

# The CLI's db pull runs its shadow Postgres on the host's Docker, not in the
# cluster. This cache file moves it between CI runs: scripts/env.sh saves it
# after downloading and loads it before the suite runs.
shadow_cache="$cache/shadow-postgres.tar"

# functions deploy in its default mode bundles with an image the pinned CLI pulls
# on the host's Docker, so it is preloaded the same way.
bundler_cache="$cache/cli-bundler.tar"

# pull_image_uncached pulls an image even when a copy is already local, so a
# digest that moved on the registry replaces what we had. The shadow Postgres
# is pinned by digest, so this is the CLI's own guarantee passed through.
pull_image_uncached() {
	local attempt
	for attempt in 1 2 3; do
		timeout 1800 docker pull -q "$1" >/dev/null && return 0
		sleep $((attempt * 10))
	done
	return 1
}

# ensure_host_image puts an image on the host's Docker, from the tar cache when
# there is one and from the registry otherwise, and fills the cache.
# Arguments: pin, the reference a client asks for, cache file, what to call it.
ensure_host_image() {
	local pin=$1 reference=$2 file=$3 what=$4
	if docker image inspect "$reference" >/dev/null 2>&1; then
		return 0
	fi
	if [ -f "$file" ]; then
		note "loading $what from $file"
		if docker load -i "$file" >/dev/null 2>&1 && docker image inspect "$reference" >/dev/null 2>&1; then
			return 0
		fi
		note "the cached $what is unusable, pulling it again"
	fi
	pull_image_uncached "$pin" || die "cannot pull $pin"
	# Docker refuses a tag that holds a digest, and a pin asked for as it is needs none.
	if [ "$reference" != "$pin" ]; then
		docker tag "$pin" "$reference" || die "cannot tag $pin as $reference"
	fi
	if docker save -o "$file.download" "$reference" 2>/dev/null; then
		mv "$file.download" "$file"
	else
		rm -f "$file.download"
		note "cannot cache $what; the next run pulls it"
	fi
}

ensure_shadow_postgres() {
	ensure_host_image "$CLI_SHADOW_POSTGRES_IMAGE" "$CLI_SHADOW_POSTGRES_IMAGE" "$shadow_cache" "the CLI shadow Postgres"
}

ensure_bundler_image() {
	# The CLI's bundler asks Docker for the tag, without the digest.
	ensure_host_image "$CLI_BUNDLER_IMAGE" "${CLI_BUNDLER_IMAGE%%@*}" "$bundler_cache" "the CLI bundler image"
}

pull_images() {
	local started=$SECONDS image
	for image in "${preload_images[@]}"; do
		note "pulling $image"
		pull_image "$image" || die "cannot pull $image"
	done
	note "pulling $CLI_SHADOW_POSTGRES_IMAGE"
	ensure_shadow_postgres || die "cannot have $CLI_SHADOW_POSTGRES_IMAGE on the host"
	note "pulling $CLI_BUNDLER_IMAGE"
	ensure_bundler_image || die "cannot have $CLI_BUNDLER_IMAGE on the host"
	note "images on the host after $((SECONDS - started))s"
}

import_images() {
	note "importing the images into the node"
	local started=$SECONDS out rc
	if out=$(timeout 1800 "$k3d" image import -c "$cluster" "${preload_images[@]}" 2>&1); then
		note "images imported in $((SECONDS - started))s"
	else
		rc=$?
		printf '%s\n' "$out" >&2
		die "cannot import the images into the cluster (k3d exited $rc)"
	fi
}

# --- the inotify limit ----------------------------------------------------------

# Per-user, host-wide and not namespaced: a privileged container can write
# it. It is raised before the cluster exists, because k3s itself needs a free
# instance to start. The original is saved only when first raised (a reboot
# resets the host but must not overwrite the record).
write_inotify_limit() { # value
	docker run --rm --privileged --entrypoint /bin/sh "$K3S_IMAGE" -c "echo $1 > $inotify_limit" >/dev/null 2>&1
}

raise_inotify_limit() {
	local original
	original=$(cat "$inotify_limit")
	[ "$original" -ge "$INOTIFY_WANTED" ] && return 0
	write_inotify_limit "$INOTIFY_WANTED" ||
		die "cannot raise fs.inotify.max_user_instances from $original; Envoy aborts without a free inotify instance"
	[ -f "$cache/inotify-original" ] || printf '%s\n' "$original" >"$cache/inotify-original"
	note "HOST CHANGE: fs.inotify.max_user_instances raised from $original to $(cat "$inotify_limit")"
}

restore_inotify_limit() {
	local original
	[ -f "$cache/inotify-original" ] || return 0
	original=$(cat "$cache/inotify-original")
	if [ -n "$original" ] && [ "$(cat "$inotify_limit")" != "$original" ]; then
		if write_inotify_limit "$original"; then
			note "HOST CHANGE undone: fs.inotify.max_user_instances back to $(cat "$inotify_limit")"
		else
			# The record stays so the value can still be restored by hand.
			printf 'warning: cannot restore fs.inotify.max_user_instances; run: sudo sysctl fs.inotify.max_user_instances=%s\n' "$original" >&2
			return 1
		fi
	fi
	rm -f "$cache/inotify-original"
}

# --- cluster --------------------------------------------------------------------

cluster_exists() { "$k3d" cluster get "$cluster" >/dev/null 2>&1; }

host_on_cgroup_v1() { [ "$(stat -fc %T /sys/fs/cgroup/)" != cgroup2fs ]; }

# k3s 1.37's kubelet refuses a cgroup v1 host unless its config file sets
# failCgroupV1: false; there is no flag for it.
kubelet_cgroup_v1_config="$cache/kubelet-cgroup-v1.yaml"
kubelet_cgroup_v1_node_path=/etc/rancher/k3s/kubelet-cgroup-v1.yaml

write_kubelet_cgroup_v1_config() {
	cat >"$kubelet_cgroup_v1_config" <<-'EOF'
		apiVersion: kubelet.config.k8s.io/v1beta1
		kind: KubeletConfiguration
		failCgroupV1: false
	EOF
}

registry_healthy() { docker inspect -f '{{.State.Running}}' "k3d-$registry_name" 2>/dev/null | grep -q true; }

port_free() { # port
	command -v ss >/dev/null || return 0
	! ss -ltn "sport = :$1" 2>/dev/null | grep -q LISTEN
}

port_listener() { # port
	ss -ltnp "sport = :$1" 2>/dev/null | tail -1
}

create_registry() {
	if command -v ss >/dev/null; then
		ss -ltn "sport = :$registry_port" 2>/dev/null | grep -q LISTEN &&
			die "port $registry_port is taken; the API image registry needs it. What listens: $(ss -ltnp "sport = :$registry_port" 2>/dev/null | tail -1)"
	fi
	note "creating registry $registry_name on port $registry_port"
	"$k3d" registry create "$registry_name" -p "$host_ip:$registry_port" >/dev/null || die "cannot create the registry"
}

# A kubeconfig path that does not exist yet makes kubectl slow: write it
# once so only the first command after cluster creation pays that wait.
write_kubeconfig() { "$k3d" kubeconfig get "$cluster" >"$cache/kubeconfig.$$" && mv "$cache/kubeconfig.$$" "$KUBECONFIG"; chmod 600 "$KUBECONFIG"; }

create_cluster() {
	# The router answers on the host's 5432, so nothing else may hold it. On the
	# GitHub runner a system Postgres does, and it would silently take the
	# traffic instead of the cluster.
	port_free "$host_pg_port" ||
		die "host port $host_pg_port is taken and the 5432 router needs it. What listens: $(port_listener "$host_pg_port")"
	note "creating cluster $cluster ($K3S_IMAGE)"
	# The registry is created first so the cluster can pull the API image
	# from it; its host port is fixed, so both addresses are stable.
	registry_healthy || create_registry
	local args=(--image "$K3S_IMAGE"
		-p "$host_ip:$host_http_port:80@loadbalancer"
		-p "$host_ip:$host_https_port:443@loadbalancer"
		-p "$host_ip:$host_pg_port:5432@loadbalancer"
		--api-port "$host_ip:$host_api_port"
		--registry-use "k3d-$registry_name:$registry_port"
		--kubeconfig-update-default=false --kubeconfig-switch-context=false)
	if host_on_cgroup_v1; then
		note "the host is cgroup v1: telling the kubelet to start anyway"
		write_kubelet_cgroup_v1_config
		args+=(-v "$kubelet_cgroup_v1_config:$kubelet_cgroup_v1_node_path@server:0"
			--k3s-arg "--kubelet-arg=config=$kubelet_cgroup_v1_node_path@server:0")
	fi
	timeout 600 "$k3d" cluster create "$cluster" "${args[@]}" >/dev/null ||
		die "cannot create the cluster"
	write_kubeconfig
	# The node object appears a few seconds after k3d returns and kubectl
	# wait fails on no match, so poll until it exists.
	local _
	for _ in $(seq 60); do
		[ -n "$(kubectl get nodes -o name 2>/dev/null)" ] && break
		sleep 2
	done
	kubectl wait --for=condition=Ready node --all --timeout=300s >/dev/null || die "node not ready"
	drop_host_search_domains
	note "node $node_name ready"
}

# Pods inherit the host's search domains, so with ndots:5 every in-cluster lookup
# also waits on the host's resolvers for <name>.<host domain>, seconds per query.
drop_host_search_domains() {
	# A bind mount: rewrite it in place, sed -i cannot replace it.
	docker exec "$node_name" sh -c 'kept=$(grep -v "^search " /etc/resolv.conf) && printf "%s\n" "$kept" >/etc/resolv.conf' ||
		die "cannot drop the host's search domains in the node"
	kubectl -n kube-system rollout restart deployment/coredns >/dev/null ||
		die "cannot restart CoreDNS"
	kubectl -n kube-system rollout status deployment/coredns --timeout=120s >/dev/null ||
		die "CoreDNS did not come back"
}

build_image() { # dockerfile tag name [extra build argument...]
	local started=$SECONDS dockerfile=$1 tag=$2 name=$3
	shift 3
	docker build -q -f "$dockerfile" \
		--build-arg SIBILLA_API_BUILD_IMAGE="$SIBILLA_API_BUILD_IMAGE" \
		--build-arg SIBILLA_API_RUNTIME_IMAGE="$SIBILLA_API_RUNTIME_IMAGE" \
		--build-arg SIBILLA_CONSOLE_NODE_IMAGE="$SIBILLA_CONSOLE_NODE_IMAGE" \
		--build-arg SIBILLA_BACKUP_RUNTIME_IMAGE="$SIBILLA_BACKUP_RUNTIME_IMAGE" \
		--build-arg WALG_VERSION="$WALG_VERSION" \
		--build-arg WALG_SHA256_AMD64="$WALG_SHA256_AMD64" \
		--build-arg WALG_SHA256_ARM64="$WALG_SHA256_ARM64" \
		--build-arg TARGETARCH="$host_arch" \
		"$@" -t "$tag" . >/dev/null ||
		die "cannot build the $name image"
	docker push -q "$tag" >/dev/null || die "cannot push $tag"
	note "$name image built and pushed in $((SECONDS - started))s"
}

build_api_image() {
	note "building the sibilla-api image"
	build_image deploy/api/Dockerfile "$api_image" sibilla-api
}

build_router_image() {
	note "building the sibilla-router image"
	build_image deploy/router/Dockerfile "$router_image" sibilla-router
}

build_backup_image() {
	note "building the sibilla-backup image"
	build_image deploy/backup/Dockerfile "$backup_image" sibilla-backup
}

# install_dev_backups gives the environment what an install with backups has: an
# S3 server (Garage, in the cluster), a key pair and the platform's Secret.
install_dev_backups() {
	note "starting the local S3 server and writing the backup settings"
	dev_backup_keys "$backup_dir" || die "cannot make the backup key pair (gpg)"
	dev_s3_up "$here" "$backup_dir" kubectl || die "the local S3 server did not come up"
	kubectl create namespace "$system_ns" >/dev/null 2>&1 || true
	dev_backup_secret "$backup_dir" "$domain" kubectl || die "cannot write the backup settings"
}

dev_s3_healthy() {
	[ "$(kubectl get deployment -n sibilla-dev-s3 garage -o jsonpath='{.status.conditions[?(@.type=="Available")].status}' 2>/dev/null)" = True ]
}

build_console_image() {
	note "building the sibilla-console image"
	# The version its CLI binaries carry: the console serves them on /cli/.
	build_image deploy/console/Dockerfile "$console_image" sibilla-console \
		--build-arg SIBILLA_VERSION="$(sibilla_version)"
}

install_operator() {
	note "installing $OPERATOR_CHART $CHART_VERSION"
	timeout 600 helm install "$OPERATOR_CHART" "$here/deploy/charts/$OPERATOR_CHART.tgz" \
		--namespace "$operator_ns" --create-namespace \
		--wait --timeout 10m >/dev/null ||
		die "operator chart did not install and become ready in 10 minutes"
	kubectl wait -n "$operator_ns" --for=condition=Available deployment --all --timeout=300s >/dev/null ||
		die "operator deployment not available"
}

# ensure_local_ca writes the CA once and keeps it across env-down.
ensure_local_ca() {
	[ -s "$ca_cert" ] && [ -s "$ca_key" ] && return 0
	note "creating the local CA $ca_cert"
	# A config of its own: OpenSSL 1.1's default one already adds
	# basicConstraints, and -addext would add it a second time.
	(umask 077 && openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes \
		-keyout "$ca_key" -out "$ca_cert" -days 3650 -subj "/CN=Sibilla local CA" \
		-config <(printf '[req]\ndistinguished_name=dn\nx509_extensions=ca\n[dn]\n[ca]\nbasicConstraints=critical,CA:TRUE\nkeyUsage=critical,keyCertSign,cRLSign\n') \
		>/dev/null 2>&1) || die "cannot create the local CA"
}

# install_https gives every host a certificate from cert-manager signed by the
# local CA: the Let's Encrypt path of decision 0018 with another issuer.
install_https() {
	ensure_local_ca
	note "installing cert-manager $CERT_MANAGER_CHART_VERSION"
	timeout 600 helm upgrade --install cert-manager "$here/deploy/charts/cert-manager.tgz" \
		--namespace cert-manager --create-namespace --set crds.enabled=true \
		--wait --timeout 10m >/dev/null ||
		die "cert-manager did not install and become ready in 10 minutes"
	kubectl create secret tls sibilla-local-ca -n cert-manager --cert "$ca_cert" --key "$ca_key" \
		--dry-run=client -o yaml | kubectl apply -f - >/dev/null || die "cannot write the local CA secret"
	kubectl apply -f "$here/deploy/dev/local-ca-issuer.yaml" >/dev/null || die "cannot apply the local CA issuer"
	# k3s installs Traefik's CRDs a little after the node is ready. The platform
	# uses two of them: the TLSStore holding the default certificate and the
	# compress middleware of every project's site.
	kubectl wait --for=condition=Established crd/tlsstores.traefik.io crd/middlewares.traefik.io --timeout=300s >/dev/null ||
		die "Traefik's TLSStore and Middleware CRDs did not appear"
	kubectl create namespace "$system_ns" >/dev/null 2>&1 || true
	render_https "$here" "$cache" "$domain" sibilla-local-ca "api.$domain, console.$domain, mail.$domain" ||
		die "cannot render the HTTPS manifests"
	kubectl apply -f "$cache/https.yaml" -f "$cache/https-certificate.yaml" >/dev/null ||
		die "cannot apply the HTTPS manifests"
	kubectl wait -n "$system_ns" --for=condition=Ready certificate/sibilla-platform --timeout=300s >/dev/null ||
		die "the platform certificate was not issued"
	note "HTTPS on port $host_https_port, signed by $ca_cert"
}

https_healthy() {
	[ "$(kubectl get certificate -n "$system_ns" sibilla-platform -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null)" = True ]
}

install_mailpit() {
	note "installing Mailpit"
	local manifest="$cache/mailpit.yaml"
	kubectl create namespace "$system_ns" >/dev/null 2>&1 || true
	if [ "$smtp_auth" = 1 ]; then
		write_mailpit_tls
		fill_auth_blocks "$here/deploy/mailpit.yaml" "$cache/mailpit-with-auth.yaml" ||
			die "cannot render the Mailpit manifest"
		render_manifest "$cache/mailpit-with-auth.yaml" "$manifest" \
			"DOMAIN=$domain" "MAILPIT_IMAGE=$MAILPIT_IMAGE" ||
			die "cannot render the Mailpit manifest"
	else
		render_manifest "$here/deploy/mailpit.yaml" "$manifest" \
			"DOMAIN=$domain" "MAILPIT_IMAGE=$MAILPIT_IMAGE" \
			"MAILPIT_AUTH_ARGS=" "MAILPIT_AUTH_VOLUMES=" ||
			die "cannot render the Mailpit manifest"
	fi
	kubectl apply -f "$manifest" >/dev/null || die "cannot apply the Mailpit manifest"
	kubectl wait -n "$system_ns" --for=condition=Available deployment/mailpit --timeout=300s >/dev/null ||
		die "Mailpit did not become ready"
}

# write_mailpit_tls makes the certificate Mailpit serves and the Secret it comes
# from. Its authority is what the platform hands every project, so a project's
# auth verifies the catcher the way it verifies a real provider.
write_mailpit_tls() {
	note "giving Mailpit a certificate and a password"
	local authority="$cache/mailpit-ca.crt" authority_key="$cache/mailpit-ca.key"
	local cert="$cache/mailpit-tls.crt" key="$cache/mailpit-tls.key"
	local config
	config=$(mktemp)
	cat >"$config" <<-'EOF'
		[req]
		distinguished_name=dn
		x509_extensions=ca
		[dn]
		[ca]
		basicConstraints=critical,CA:TRUE
		keyUsage=critical,keyCertSign,cRLSign
	EOF
	(umask 077 &&
		openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes \
			-keyout "$authority_key" -out "$authority" -days 365 -subj "/CN=Sibilla Mailpit CA" \
			-config "$config" >/dev/null 2>&1 &&
		openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes \
			-keyout "$key" -out "$cache/mailpit.csr" -subj "/CN=$(smtp_host)" >/dev/null 2>&1 &&
		openssl x509 -req -in "$cache/mailpit.csr" -CA "$authority" -CAkey "$authority_key" -CAcreateserial \
			-out "$cert" -days 365 \
			-extfile <(printf 'subjectAltName=DNS:%s\nextendedKeyUsage=serverAuth\n' "$(smtp_host)") \
			>/dev/null 2>&1) || {
		rm -f "$config"
		die "cannot make the Mailpit certificate"
	}
	rm -f "$config" "$cache/mailpit.csr" "$cache/mailpit-ca.srl"
	# The password is in the Secret alone: Mailpit reads it as a file, so no
	# pod spec and no argument carries it.
	local auth="$cache/mailpit-auth"
	(umask 077 && printf '%s:%s\n' "$MAILPIT_SMTP_USER" "$MAILPIT_SMTP_PASSWORD" >"$auth")
	kubectl create secret generic -n "$system_ns" "$mailpit_tls_secret" \
		--from-file=tls.crt="$cert" --from-file=tls.key="$key" --from-file=auth="$auth" \
		--dry-run=client -o yaml | kubectl apply -f - >/dev/null ||
		die "cannot write the Mailpit certificate and password"
	mailpit_ca="$authority"
}

# write_platform_smtp_credentials writes the Secret the API reads its mail
# settings from: the catcher's user and password, a generation, and the
# authority its certificate is signed with.
write_platform_smtp_credentials() {
	[ "$smtp_auth" = 1 ] || return 0
	local generation
	generation=$(head -c 16 /dev/urandom | od -An -tx1 | tr -d ' \n')
	kubectl create secret generic -n "$system_ns" sibilla-smtp \
		--from-literal=user="$MAILPIT_SMTP_USER" \
		--from-literal=generation="$generation" \
		--from-literal=password="$MAILPIT_SMTP_PASSWORD" \
		--from-file=ca.crt="$mailpit_ca" \
		--dry-run=client -o yaml | kubectl apply -f - >/dev/null ||
		die "cannot write the platform's mail credentials"
}

# smtp_host is where a project's auth sends mail.
smtp_host() { printf 'mailpit.%s.svc' "$system_ns"; }

# --- env-up ---------------------------------------------------------------------

operator_healthy() {
	kubectl get deployment -n "$operator_ns" -o name 2>/dev/null | grep -q . &&
		[ "$(kubectl get deployment -n "$operator_ns" -o jsonpath='{.items[*].status.conditions[?(@.type=="Available")].status}' 2>/dev/null)" = True ]
}

mailpit_healthy() {
	[ "$(kubectl get deployment -n "$system_ns" mailpit -o jsonpath='{.status.conditions[?(@.type=="Available")].status}' 2>/dev/null)" = True ]
}

cluster_healthy() {
	cluster_exists && [ "$(kubectl get nodes -o jsonpath='{.items[*].status.conditions[?(@.type=="Ready")].status}')" = True ]
}

cmd_up() {
	require_tools
	download_k3d
	if cluster_exists; then
		write_kubeconfig
		if cluster_healthy && operator_healthy && https_healthy && mailpit_healthy && dev_s3_healthy && api_healthy && db_healthy && router_healthy && console_healthy && sites_healthy; then
			raise_inotify_limit
			# The registry can be missing while everything else is up: a deleted
			# registry would only surface at the next env-api push.
			registry_healthy || create_registry
			printf 'already up: cluster %s healthy, operator, Mailpit and the platform ready\n' "$cluster"
			return 0
		fi
		die "cluster $cluster exists but is not healthy; run: make env-down"
	fi
	raise_inotify_limit
	create_cluster
	pull_images
	# What runs alongside the import uses no preloaded image: the host's Docker,
	# our own images and cert-manager, which the node pulls itself.
	import_images >"$cache/import.log" 2>&1 &
	local import_pid=$!
	ensure_shadow_postgres
	ensure_bundler_image
	registry_healthy || create_registry
	build_api_image
	build_backup_image
	build_router_image
	build_console_image
	install_https
	note "waiting for the image import"
	if ! wait "$import_pid"; then
		cat "$cache/import.log" >&2
		die "the image import failed"
	fi
	cat "$cache/import.log"
	install_operator
	install_mailpit
	install_dev_backups
	install_platform
	printf 'up: cluster %s, operator %s, Mailpit (%s), the platform (%s), HTTPS on port %s (redirect on %s), Postgres router on port %s\n' \
		"$cluster" "$CHART_VERSION" "$MAILPIT_IMAGE" "$(api_url)" "$host_https_port" "$host_http_port" "$host_pg_port"
}

# --- project state ---------------------------------------------------------------

fullname() { printf '%s-supabase-project' "$1"; }

# The name a caller may give a project: a DNS label we will look up and report.
# The platform accepts any non-empty name, so this is about our own commands.
valid_project_name() {
	[[ "$1" =~ ^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$ ]]
}

secret_value() { # namespace secret key
	kubectl get secret -n "$1" "$2" -o go-template="{{index .data \"$3\" | base64decode}}" 2>/dev/null
}

project_url() { printf 'https://%s.%s:%s' "$1" "$domain" "$host_https_port"; }

project_keys_file() { printf '%s/project-%s.env' "$cache" "$1"; }

# write_project_keys <ref> <publishable> <secret>
write_project_keys() {
	local file
	file=$(project_keys_file "$1")
	{
		printf 'PROJECT_REF=%s\n' "$1"
		printf 'PROJECT_URL=%s\n' "$(project_url "$1")"
		printf 'PUBLISHABLE_KEY=%s\n' "$2"
		printf 'SECRET_KEY=%s\n' "$3"
	} >"$file"
	chmod 600 "$file"
	printf '%s' "$file"
}

# --- the platform ---------------------------------------------------------------

# The image reference the cluster sees: the registry's name from inside the
# cluster network, with the same repository path the push used.
cluster_api_image() { printf 'k3d-%s:%s/sibilla-api:dev' "$registry_name" "$registry_port"; }
cluster_router_image() { printf 'k3d-%s:%s/sibilla-router:dev' "$registry_name" "$registry_port"; }
cluster_console_image() { printf 'k3d-%s:%s/sibilla-console:dev' "$registry_name" "$registry_port"; }
cluster_backup_image() { printf 'k3d-%s:%s/sibilla-backup:dev' "$registry_name" "$registry_port"; }

api_healthy() {
	[ "$(kubectl get deployment -n "$system_ns" sibilla-api -o jsonpath='{.status.conditions[?(@.type=="Available")].status}' 2>/dev/null)" = True ]
}

sites_healthy() {
	[ "$(kubectl get deployment -n "$system_ns" sibilla-sites -o jsonpath='{.status.conditions[?(@.type=="Available")].status}' 2>/dev/null)" = True ]
}

router_healthy() {
	[ "$(kubectl get deployment -n "$system_ns" sibilla-router -o jsonpath='{.status.conditions[?(@.type=="Available")].status}' 2>/dev/null)" = True ]
}

console_healthy() {
	[ "$(kubectl get deployment -n "$system_ns" sibilla-console -o jsonpath='{.status.conditions[?(@.type=="Available")].status}' 2>/dev/null)" = True ]
}

db_healthy() {
	[ "$(kubectl get pod -n "$system_ns" -l app=sibilla-db -o jsonpath='{.items[0].status.conditions[?(@.type=="Ready")].status}' 2>/dev/null)" = True ]
}

api_url() { printf 'https://api.%s:%s' "$domain" "$host_https_port"; }
console_url() { printf 'https://console.%s:%s' "$domain" "$host_https_port"; }

# platform_curl is curl for the platform's own hosts, which the local CA signs.
platform_curl() { curl --cacert "$ca_cert" "$@"; }

wait_api_ready() {
	local _ code
	for _ in $(seq 60); do
		code=$(platform_curl -s -o /dev/null -m 5 -w '%{http_code}' "$(api_url)/healthz" 2>/dev/null)
		[ "$code" = 200 ] && return 0
		sleep 5
	done
	return 1
}

install_platform() {
	# The database password is generated once, only ever lives in the cluster's
	# sibilla-db Secret, and is never in the manifest: applying the manifest
	# again cannot reset it.
	local password manifest
	if kubectl get secret -n "$system_ns" sibilla-db >/dev/null 2>&1; then
		password=$(secret_value "$system_ns" sibilla-db password)
		[ -n "$password" ] || die "the sibilla-db secret exists but has no password"
	else
		password=$(head -c 32 /dev/urandom | base64 | tr -d '=+/' | head -c 40)
		kubectl create secret generic -n "$system_ns" sibilla-db --from-literal=password="$password" >/dev/null ||
			die "cannot create the database password secret"
	fi
	# With the catcher requiring a password, the platform's own Secret is what a
	# project's auth reads: written here, before the API starts.
	if [ "$smtp_auth" = 1 ]; then
		smtp_credentials_dir=/etc/sibilla-smtp
		write_platform_smtp_credentials
	fi
	manifest="$cache/platform.yaml"
	render_platform "$here" "$cache" \
		"DOMAIN=$domain" \
		"PUBLIC_URL_PORT=$host_https_port" \
		"TLS_ISSUER=sibilla-local-ca" \
		"CONSOLE_URL=$(console_url)" \
		"API_URL=http://sibilla-api.$system_ns.svc" \
		"SMTP_HOST=$(smtp_host)" \
		"SMTP_PORT=25" \
		"SMTP_SENDER=Sibilla dev" \
		"SMTP_FROM=" \
		"SMTP_CREDENTIALS_DIR=$smtp_credentials_dir" \
		"IMAGE_PULL_POLICY=Always" \
		"PLATFORM_POSTGRES_IMAGE=$PLATFORM_POSTGRES_IMAGE" \
		"API_IMAGE=$(cluster_api_image)" \
		"FUNCTIONS_SYNC_IMAGE=$(cluster_api_image)" \
		"ROUTER_IMAGE=$(cluster_router_image)" \
		"CONSOLE_IMAGE=$(cluster_console_image)" \
		"BACKUP_IMAGE=$(cluster_backup_image)" \
		"PROJECT_POSTGRES_IMAGE=supabase/postgres:$PROJECT_POSTGRES_VERSION" \
		"MAX_APP_MEMORY=2048" \
		"TRUSTED_PROXIES=" \
		"BACKUPS=on" ||
		die "cannot render the platform manifest"
	# The suite signs in from one address many times a minute; a server keeps
	# the API's default of 20.
	sed -i 's|^  SIBILLA_INGRESS_CLASS: traefik$|&\n  SIBILLA_SIGN_IN_ATTEMPTS_PER_MINUTE: "1000"|' "$manifest"
	grep -q '^  SIBILLA_SIGN_IN_ATTEMPTS_PER_MINUTE: "1000"$' "$manifest" ||
		die "cannot loosen the sign-in limit in the platform manifest"
	render_manifest "$here/deploy/backup.yaml" "$cache/backup.yaml" \
		"PLATFORM_POSTGRES_IMAGE=$PLATFORM_POSTGRES_IMAGE" "BACKUP_IMAGE=$(cluster_backup_image)" "IMAGE_PULL_POLICY=Always" ||
		die "cannot render the backup manifest"
	kubectl apply -f "$manifest" -f "$cache/backup.yaml" >/dev/null || die "cannot apply the platform manifest"
	note "waiting for the platform database and the API"
	kubectl wait -n "$system_ns" --for=condition=Ready pod -l app=sibilla-db --timeout=300s >/dev/null ||
		die "the platform database did not become ready"
	kubectl wait -n "$system_ns" --for=condition=Available deployment/sibilla-api --timeout=300s >/dev/null ||
		die "the API deployment did not become available"
	kubectl wait -n "$system_ns" --for=condition=Available deployment/sibilla-router --timeout=300s >/dev/null ||
		die "the router deployment did not become available"
	kubectl wait -n "$system_ns" --for=condition=Available deployment/sibilla-console --timeout=300s >/dev/null ||
		die "the console deployment did not become available"
	kubectl wait -n "$system_ns" --for=condition=Available deployment/sibilla-sites --timeout=300s >/dev/null ||
		die "the sites deployment did not become available"
	wait_api_ready || die "the API did not answer /healthz within 5 minutes"
	note "platform ready: $(api_url)"
}

# --- project create and delete, through the API -----------------------------------

token_file="$cache/platform-token"
token=""

# project_token leaves a working token in $token, bootstrapping one with a
# fixed development address when the cache has none.
project_token() {
	if [ -n "$token" ]; then
		return 0
	fi
	if [ -s "$token_file" ]; then
		token=$(tr -d '\n' <"$token_file")
		platform_curl -fsS -m 10 -H "Authorization: Bearer $token" "$(api_url)/v1/projects" -o /dev/null 2>/dev/null && return 0
		token=""
	fi
	note "no usable token in $token_file, bootstrapping sibilla-env@sibilla.localhost"
	if ! cmd_bootstrap EMAIL=sibilla-env@sibilla.localhost >/dev/null; then
		printf 'the bootstrap failed; is the environment up?\n' >&2
		return 1
	fi
	token=$(tr -d '\n' <"$token_file")
}

# project_org prints the slug of the token's first organization: the default
# one every token of this environment has, since POST /v1/projects needs it.
project_org() {
	api_request 200 "$(api_url)/v1/organizations" |
		python3 -c 'import json, sys; print(json.load(sys.stdin)[0]["id"])'
}

# api_request <want-status> <curl args...>: the body on stdout, one line per failure
api_request() {
	local wanted=$1 status
	shift
	local response
	response=$(platform_curl -sS -m 30 -w '\n%{http_code}' "$@" -H "Authorization: Bearer $token" 2>/dev/null)
	status=$(tail -n1 <<<"$response")
	sed '$d' <<<"$response"
	if [ "$status" != "$wanted" ]; then
		printf 'answered %s, want %s\n' "$status" "$wanted" >&2
		return 1
	fi
}

# json_value <key>: reads one field out of the JSON on stdin
json_value() {
	python3 -c 'import json, sys; print(json.load(sys.stdin)[sys.argv[1]])' "$1"
}

cmd_project_create() {
	local name="${NAME:-}"
	valid_project_name "$name" || die "NAME must be set to a lowercase DNS name: make env-project-create NAME=<name>"
	require_tools
	download_k3d
	cluster_exists || die "no cluster $cluster; run: make env-up"
	write_kubeconfig
	project_token || die "no platform token; run: make env-up"
	local ref status tmp
	tmp=$(mktemp) || die "cannot create a temporary file"
	local org
	org=$(project_org) || die "cannot read the organization of the token"
	note "creating project $name through the platform API"
	api_request 201 -X POST -H 'Content-Type: application/json' \
		-d "{\"name\":\"$name\",\"organization_slug\":\"$org\"}" "$(api_url)/v1/projects" >"$tmp" ||
		{ cat "$tmp" >&2; die "cannot create project $name"; }

	ref=$(json_value ref <"$tmp") || die "the create answer of $name has no ref: $(cat "$tmp")"
	[ "${#ref}" = 20 ] || die "the ref $ref is not 20 letters"
	note "waiting for project $name ($ref) to become ACTIVE_HEALTHY"
	local deadline=$((SECONDS + 900))
	while :; do
		status=$(api_request 200 "$(api_url)/v1/projects/$ref" | json_value status) || die "cannot read the status of $ref"
		case "$status" in
		ACTIVE_HEALTHY) break ;;
		INIT_FAILED) die "project $name ($ref) failed to install" ;;
		esac
		[ "$SECONDS" -lt "$deadline" ] || die "project $name ($ref) was $status after 15 minutes"
		sleep 5
	done
	api_request 200 "$(api_url)/v1/projects/$ref/api-keys?reveal=true" >"${tmp}" || die "cannot read the keys of $ref"
	local publishable secret
	publishable=$(python3 -c 'import json,sys; print(next(k["api_key"] for k in json.loads(sys.stdin.read()) if k["type"]=="publishable"))' <"$tmp") || die "no publishable key for $ref"
	secret=$(python3 -c 'import json,sys; print(next(k["api_key"] for k in json.loads(sys.stdin.read()) if k["type"]=="secret"))' <"$tmp") || die "no secret key for $ref"
	rm -f "$tmp"
	local file
	file=$(write_project_keys "$ref" "$publishable" "$secret")
	printf 'project %s ready\n' "$name"
	printf '  ref: %s\n' "$ref"
	printf '  url: %s\n' "$(project_url "$ref")"
	printf '  publishable key: %s\n' "$publishable"
	printf '  keys file: %s\n' "$file"
}

cmd_project_delete() {
	local name="${NAME:-}"
	valid_project_name "$name" || die "NAME must be set to a lowercase DNS name: make env-project-delete NAME=<ref>"
	require_tools
	download_k3d
	cluster_exists || die "no cluster $cluster; run: make env-up"
	write_kubeconfig
	local ref tmp
	tmp=$(mktemp) || die "cannot create a temporary file"
	project_token || die "no platform token; run: make env-up"
	# NAME is the ref here: only a 404 means the project is gone, any other
	# answer (the API down, a bad token) is a failure.
	if api_request 404 "$(api_url)/v1/projects/$name" >/dev/null 2>&1; then
		printf 'project %s gone\n' "$name"
		rm -f "$tmp" "$(project_keys_file "$name")"
		return 0
	fi
	api_request 200 "$(api_url)/v1/projects/$name" >"$tmp" || die "cannot read project $name"
	ref=$(json_value ref <"$tmp") || die "$name exists but its answer has no ref"
	note "deleting project $name ($ref) through the platform API"
	api_request 200 -X DELETE "$(api_url)/v1/projects/$ref" >/dev/null || die "cannot delete project $ref"
	rm -f "$tmp"
	local deadline=$((SECONDS + 600))
	while ! api_request 404 "$(api_url)/v1/projects/$ref" >/dev/null 2>&1; do
		[ "$SECONDS" -lt "$deadline" ] || die "project $ref still answers after 10 minutes"
		sleep 5
	done
	rm -f "$(project_keys_file "$ref")" "$(project_keys_file "$name")"
	printf 'project %s gone\n' "$name"
}

# --- env-status ------------------------------------------------------------------

cmd_status() {
	require_tools
	download_k3d
	local failed=0 line_value cluster_state
	if cluster_exists; then
		write_kubeconfig
		if cluster_healthy; then cluster_state=ready; else cluster_state=unhealthy; failed=1; fi
	else
		cluster_state=missing
		failed=1
	fi
	printf 'cluster %s: %s\n' "$cluster" "$cluster_state"

	local inotify_state
	if cluster_exists && [ "$(cat "$inotify_limit")" -lt "$INOTIFY_WANTED" ]; then
		inotify_state="too low ($(cat "$inotify_limit"), need $INOTIFY_WANTED)"
		failed=1
	elif [ -f "$cache/inotify-original" ]; then
		inotify_state="raised to $(cat "$inotify_limit") (saved original: $(cat "$cache/inotify-original"))"
	else
		inotify_state="ok ($(cat "$inotify_limit"))"
	fi
	printf 'inotify max_user_instances: %s\n' "$inotify_state"

	if [ "$cluster_state" = ready ]; then
		if operator_healthy; then line_value=ready; else line_value="not ready"; failed=1; fi
		printf 'operator (%s %s): %s\n' "$OPERATOR_CHART" "$CHART_VERSION" "$line_value"

		if mailpit_healthy; then line_value=ready; else line_value="not ready"; failed=1; fi
		printf 'Mailpit (%s): %s, https://mail.%s:%s\n' "$MAILPIT_IMAGE" "$line_value" "$domain" "$host_https_port"

		if https_healthy; then line_value=ready; else line_value="not ready"; failed=1; fi
		printf 'HTTPS (cert-manager %s, local CA %s): %s\n' "$CERT_MANAGER_CHART_VERSION" "$ca_cert" "$line_value"

		if db_healthy; then line_value=ready; else line_value="not ready"; failed=1; fi
		printf 'platform database (%s): %s\n' "$PLATFORM_POSTGRES_IMAGE" "$line_value"

		if api_healthy; then line_value=ready; else line_value="not ready"; failed=1; fi
		printf 'platform API: %s, %s\n' "$line_value" "$(api_url)"

		if router_healthy; then line_value=ready; else line_value="not ready"; failed=1; fi
		printf 'Postgres router: %s, db.<ref>.%s:%s\n' "$line_value" "$domain" "$host_pg_port"

		if console_healthy; then line_value=ready; else line_value="not ready"; failed=1; fi
		printf 'console: %s, %s\n' "$line_value" "$(console_url)"

		if sites_healthy; then line_value=ready; else line_value="not ready"; failed=1; fi
		printf 'sites: %s, <ref>.site.%s:%s\n' "$line_value" "$domain" "$host_https_port"

		local tmp
		tmp=$(mktemp)
		if project_token && api_request 200 "$(api_url)/v1/projects" >"$tmp"; then
			local name ref state
			while IFS=' ' read -r ref state name; do
				[ "$state" = ACTIVE_HEALTHY ] || failed=1
				printf 'project %s (%s): %s, %s\n' "$name" "$ref" "$state" "$(project_url "$ref")"
			done < <(python3 -c 'import json, sys
for p in json.load(open(sys.argv[1])): print(p["ref"], p["status"], p["name"])' "$tmp")
		else
			printf 'projects: cannot list them\n'
			failed=1
		fi
		rm -f "$tmp"
	else
		printf 'operator: unknown\n'
		printf 'Mailpit: unknown\n'
		printf 'platform database: unknown\n'
		printf 'platform API: unknown\n'
		printf 'Postgres router: unknown\n'
		printf 'console: unknown\n'
		printf 'sites: unknown\n'
		failed=1
	fi
	[ "$failed" -eq 0 ]
}

# --- the API only -----------------------------------------------------------------

# Rebuild the API image and roll the Deployment, for development on a running
# environment; nothing else is touched.
cmd_api() {
	require_tools
	download_k3d
	cluster_exists || die "no cluster $cluster; run: make env-up"
	write_kubeconfig
	build_api_image
	# The sites server runs the API's own image, so it is rolled with it.
	kubectl rollout restart deployment/sibilla-api deployment/sibilla-sites -n "$system_ns" >/dev/null || die "cannot restart the API"
	kubectl rollout status deployment/sibilla-api -n "$system_ns" --timeout=300s >/dev/null || die "the API did not come back"
	kubectl rollout status deployment/sibilla-sites -n "$system_ns" --timeout=300s >/dev/null || die "the sites server did not come back"
	wait_api_ready || die "the API did not answer /healthz within 5 minutes"
	printf 'api redeployed: %s\n' "$(api_url)"
}

# A password the bootstrap sets for the console. PASSWORD overrides it, so a
# person can pick one; otherwise it is generated once and kept in the cache, so
# running the bootstrap again does not change it under a signed-in browser.
platform_password_file="$cache/platform-password"
platform_email_file="$cache/platform-email"

platform_password() {
	if [ -n "${PASSWORD:-}" ]; then
		printf '%s' "$PASSWORD"
		return 0
	fi
	if [ -s "$platform_password_file" ]; then
		tr -d '\n' <"$platform_password_file"
		return 0
	fi
	local generated
	generated=$(head -c 24 /dev/urandom | base64 | tr -d '=+/' | head -c 24)
	printf '%s\n' "$generated" >"$platform_password_file"
	chmod 600 "$platform_password_file"
	printf '%s' "$generated"
}

# Rebuild the console image and roll the Deployment, for development on a
# running environment; nothing else is touched.
cmd_console() {
	require_tools
	download_k3d
	cluster_exists || die "no cluster $cluster; run: make env-up"
	write_kubeconfig
	build_console_image
	kubectl rollout restart deployment/sibilla-console -n "$system_ns" >/dev/null || die "cannot restart the console"
	kubectl rollout status deployment/sibilla-console -n "$system_ns" --timeout=300s >/dev/null || die "the console did not come back"
	printf 'console redeployed: %s\n' "$(console_url)"
}

# Run the bootstrap in the API pod, set the console password and write the
# token and the password to the cache, for the tests and for trying the API by
# hand.
cmd_bootstrap() {
	require_tools
	download_k3d
	cluster_exists || die "no cluster $cluster; run: make env-up"
	write_kubeconfig
	api_healthy || die "the API is not up; run: make env-up"
	local email="${EMAIL:-admin@sibilla.localhost}"
	local org_slug="${ORG_SLUG:-personal}"
	local org_name="${ORG_NAME:-Personal}"
	local token password pod
	password=$(platform_password)
	[ -n "$password" ] || die "cannot generate a password"
	pod=$(kubectl get pod -n "$system_ns" -l app=sibilla-api -o jsonpath='{.items[0].metadata.name}')
	[ -n "$pod" ] || die "no API pod found"
	note "running admin bootstrap as $email in org $org_slug"
	# The password goes in on stdin: a command line is visible in ps and in the
	# pod's own process list.
	if ! token=$(printf '%s\n' "$password" | kubectl exec -i -n "$system_ns" "$pod" -- \
		/sibilla-api admin bootstrap --email "$email" --org-slug "$org_slug" \
		--org-name "$org_name" --max-projects 10 --token-name "env-$(date +%Y%m%d%H%M%S)" \
		--password-stdin 2>/dev/null); then
		die "the bootstrap command failed in the pod"
	fi
	[ -n "$token" ] || die "the bootstrap printed no token"
	local file="$cache/platform-token"
	printf '%s\n' "$token" >"$file"
	chmod 600 "$file"
	# The password belongs to this address; the console tests read both.
	printf '%s\n' "$email" >"$platform_email_file"
	chmod 600 "$platform_email_file"
	printf 'bootstrap ok, token in %s, password in %s\n' "$file" "$platform_password_file"
}

# --- env-down --------------------------------------------------------------------

cmd_down() {
	require_tools
	download_k3d
	if cluster_exists; then
		note "deleting cluster $cluster"
		restore_inotify_limit
		timeout 300 "$k3d" cluster delete "$cluster" >/dev/null 2>&1 || die "cannot delete the cluster"
	else
		note "cluster $cluster already gone"
		restore_inotify_limit
	fi
	if docker inspect "k3d-$registry_name" >/dev/null 2>&1; then
		note "deleting registry $registry_name"
		docker rm -f "k3d-$registry_name" >/dev/null || die "cannot delete the registry"
	fi
	remove_cli_leftovers
	# k3d 5.9.0 leaves the cluster's own bridge network behind when it deletes
	# the cluster; it is empty at this point.
	if docker network inspect "k3d-$cluster" >/dev/null 2>&1; then
		note "deleting the leftover network k3d-$cluster"
		docker network rm "k3d-$cluster" >/dev/null || die "cannot delete the leftover network k3d-$cluster"
	fi
	rm -f "$KUBECONFIG" "$cache"/project-*.env "$cache"/values-*.yaml "$cache/platform.yaml" \
		"$cache/platform-token" "$cache/platform-password" "$cache/platform-email" "$shadow_cache" "$bundler_cache"
	printf 'down: cluster %s removed, cache entries of the environment removed\n' "$cluster"
}

# remove_cli_leftovers removes the Docker volume and network the CLI creates for
# the suite's project when it bundles functions. The CLI labels them with the
# config's project_id and never removes them.
remove_cli_leftovers() {
	local project_id name
	project_id=$(sed -n 's/^project_id *= *"\(.*\)"$/\1/p' "$here/e2e/supabase/config.toml" | head -1)
	[ -n "$project_id" ] || return 0
	for name in $(docker volume ls --filter "label=com.supabase.cli.project=$project_id" --format '{{.Name}}'); do
		note "deleting the CLI's volume $name"
		docker volume rm -f "$name" >/dev/null || die "cannot delete the CLI's volume $name"
	done
	for name in $(docker network ls --filter "label=com.supabase.cli.project=$project_id" --format '{{.Name}}'); do
		note "deleting the CLI's network $name"
		docker network rm "$name" >/dev/null || die "cannot delete the CLI's network $name"
	done
}

# --- usage -----------------------------------------------------------------------

# cmd_mcp starts the pinned MCP server against the local environment, for a
# person to try with an MCP client of their own.
cmd_mcp() {
	require_tools
	download_k3d
	cluster_exists || die "no cluster $cluster; run: make env-up"
	write_kubeconfig
	project_token || die "no platform token; run: make env-up"
	local ref="${NAME:-}"
	if [ -z "$ref" ]; then
		# The first healthy project of the token, so a person does not have to
		# look the ref up first. NAME=<ref> names one explicitly.
		ref=$(api_request 200 "$(api_url)/v1/projects" |
			python3 -c 'import json, sys; print(next((p["ref"] for p in json.load(sys.stdin) if p["status"] == "ACTIVE_HEALTHY"), ""))') || die "cannot read the projects"
		[ -n "$ref" ] || die "the token has no healthy project; create one with make env-project-create"
	fi
	note "starting mcp-server-supabase $MCP_SERVER_VERSION against $(api_url), scoped to project $ref"
	printf 'point an MCP client at stdio, or press Ctrl-C to stop\n' >&2
	NODE_EXTRA_CA_CERTS=$ca_cert exec node "$here/e2e/node_modules/@supabase/mcp-server-supabase/dist/cli.js" \
		--api-url "$(api_url)" --access-token "$token" --project-ref "$ref" \
		--features "${FEATURES:-account,database,development,functions}"
}

usage() {
	cat <<'EOF'
usage: scripts/env.sh <command>

commands:
  up                      create the cluster, operator, Mailpit and the platform; idempotent
  status                  one line per component, non-zero when unhealthy
  project-create NAME=n   create a project through the platform API, wait until
                          healthy, print URL, key and the keys file
  project-delete NAME=ref delete the project through the API and wait for 404
  api                     rebuild and redeploy only the API image
  console                 rebuild and redeploy only the console image
  bootstrap EMAIL=e       create the first user and org, set the console password
                          (PASSWORD=, generated and kept otherwise), write the
                          token and the password to the cache
  mcp [NAME=<ref>] [FEATURES=<groups>]
                          start the pinned MCP server on stdio against the
                          local environment, scoped to a project
  down                    delete everything and restore the host
EOF
}

case "${1:-}" in
up) shift; cmd_up "$@" ;;
status) shift; cmd_status "$@" ;;
project-create) shift; cmd_project_create "$@" ;;
project-delete) shift; cmd_project_delete "$@" ;;
api) shift; cmd_api "$@" ;;
console) shift; cmd_console "$@" ;;
bootstrap) shift; cmd_bootstrap "$@" ;;
mcp) shift; cmd_mcp "$@" ;;
down) shift; cmd_down "$@" ;;
*) usage >&2; exit 2 ;;
esac

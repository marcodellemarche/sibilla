# Shared steps for the engine spikes: k3d, the cluster, the host inotify limit and cleanup.
# Sourced by verify.sh and verify-clients.sh, not run on its own.

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
bin="$here/.bin"
cluster="sibilla-spike-engine"
k3d_version="v5.9.0"
k3s_image="rancher/k3s:v1.37.2-k3s1"
chart_repo="https://supabase-community.github.io/supabase-kubernetes"
operator_ns="supabase-operator"
probe_image="docker.io/library/busybox:1.37.0"

k3d="$bin/k3d"
export KUBECONFIG="$bin/kubeconfig-$cluster.yaml"
node_name="k3d-$cluster-server-0"
failures=0
forward_pids=()

pass() { printf 'PASS %s: %s\n' "$1" "$2"; }
fail() { printf 'FAIL %s: %s\n' "$1" "$2"; failures=$((failures + 1)); }
skip() { printf 'SKIP %s: %s\n' "$1" "$2"; }
note() { printf '   > %s\n' "$*"; }
die() { printf 'FAIL setup: %s\n' "$*"; exit 1; }

fullname() { printf '%s-supabase-project' "$1"; }

stop_forwards() {
	local pid
	for pid in "${forward_pids[@]}"; do kill "$pid" 2>/dev/null; done
	forward_pids=()
}

inotify_limit=/proc/sys/fs/inotify/max_user_instances
inotify_wanted=512
inotify_original=

# The limit is per user on the whole host and not namespaced, so the privileged
# node container can write it; we give the original value back before deleting it.
raise_inotify_limit() {
	inotify_original=$(cat "$inotify_limit")
	[ "$inotify_original" -ge $inotify_wanted ] && return 0
	docker exec "$node_name" sh -c "echo $inotify_wanted > $inotify_limit" &&
		[ "$(cat "$inotify_limit")" = $inotify_wanted ] || return 1
	note "HOST CHANGE: fs.inotify.max_user_instances raised from $inotify_original to $inotify_wanted for this run"
}

restore_inotify_limit() {
	[ -n "$inotify_original" ] && [ "$inotify_original" -lt $inotify_wanted ] || return 0
	docker exec "$node_name" sh -c "echo $inotify_original > $inotify_limit" 2>/dev/null &&
		note "HOST CHANGE undone: fs.inotify.max_user_instances back to $(cat "$inotify_limit")"
	inotify_original=
}

delete_cluster() {
	restore_inotify_limit
	if [ -x "$k3d" ]; then
		timeout 300 "$k3d" cluster delete "$cluster" >/dev/null 2>&1
	fi
	rm -f "$KUBECONFIG"
}

leftovers() {
	docker ps -a --format '{{.Names}}' | grep "$cluster"
	docker volume ls --format '{{.Name}}' | grep "$cluster"
	docker network ls --format '{{.Name}}' | grep "$cluster"
}

cleanup_done=0
on_exit() {
	[ -n "${extra_cleanup:-}" ] && "$extra_cleanup"
	stop_forwards
	if [ "${SIBILLA_SPIKE_KEEP:-0}" = 1 ]; then
		[ -n "$inotify_original" ] && [ "$inotify_original" -lt $inotify_wanted ] &&
			note "fs.inotify.max_user_instances left at $inotify_wanted (was $inotify_original) for the kept cluster"
	elif [ $cleanup_done = 0 ]; then
		delete_cluster
	fi
}
trap on_exit EXIT
trap 'exit 130' INT TERM

# --- k3d ------------------------------------------------------------------------

download_k3d() {
	mkdir -p "$bin"
	local url="https://github.com/k3d-io/k3d/releases/download/$k3d_version"
	if [ ! -f "$k3d" ]; then
		curl -fsSL "$url/k3d-linux-amd64" -o "$k3d.download" || die "cannot download k3d"
		mv "$k3d.download" "$k3d"
	fi
	local want got
	want=$(curl -fsSL "$url/checksums.txt" | awk '$2 ~ /(^|\/)k3d-linux-amd64$/ {print $1}')
	got=$(sha256sum "$k3d" | awk '{print $1}')
	if [ -z "$want" ] || [ "$got" != "$want" ]; then
		rm -f "$k3d"
		die "k3d checksum mismatch (got $got, want $want)"
	fi
	chmod +x "$k3d"
	note "k3d $k3d_version checksum ok"
}

pull_image() {
	local attempt
	docker image inspect "$1" >/dev/null 2>&1 && return 0
	for attempt in 1 2 3; do
		timeout 1800 docker pull -q "$1" >/dev/null && return 0
		sleep $((attempt * 10))
	done
	return 1
}

# A fresh k3d node pulls every image again. Pulling once into the host's Docker and
# importing keeps readiness about the operator, not about download speed.
pull_images() {
	local started=$SECONDS image
	for image in "$@"; do
		pull_image "$image" || die "cannot pull $image"
	done
	note "images on the host after $((SECONDS - started))s"
}

# --- cluster --------------------------------------------------------------------

create_cluster() {
	if "$k3d" cluster get "$cluster" >/dev/null 2>&1; then
		die "cluster $cluster already exists; delete it with: $k3d cluster delete $cluster"
	fi
	note "creating cluster $cluster ($k3s_image)"
	timeout 600 "$k3d" cluster create "$cluster" --image "$k3s_image" \
		--kubeconfig-update-default=false --kubeconfig-switch-context=false >/dev/null ||
		die "cannot create the cluster"
	"$k3d" kubeconfig get "$cluster" >"$KUBECONFIG" || die "cannot write the kubeconfig"
	chmod 600 "$KUBECONFIG"

	# The node object appears a few seconds after k3d returns; kubectl wait fails on no match.
	local _
	for _ in $(seq 60); do
		[ -n "$(kubectl get nodes -o name 2>/dev/null)" ] && break
		sleep 2
	done
	kubectl wait --for=condition=Ready node --all --timeout=300s >/dev/null || die "node not ready"
	note "node $node_name ready"
	raise_inotify_limit ||
		die "fs.inotify.max_user_instances is $inotify_original and cannot be raised to $inotify_wanted; Envoy aborts without a free inotify instance"
}

import_images() {
	note "importing the images into the node"
	local started=$SECONDS
	timeout 1800 "$k3d" image import -c "$cluster" "$@" >/dev/null 2>&1 ||
		die "cannot import the images into the cluster"
	note "images imported in $((SECONDS - started))s"
}

install_operator() { # chart version
	note "installing supabase-operator $1"
	timeout 600 helm install supabase-operator supabase-operator --repo "$chart_repo" --version "$1" \
		--namespace "$operator_ns" --create-namespace --wait --timeout 10m >/dev/null ||
		die "operator chart did not install and become ready in 10 minutes"
	kubectl wait -n "$operator_ns" --for=condition=Available deployment --all --timeout=300s >/dev/null ||
		die "operator deployment not available"
	note "operator ready"
}

# --- project state ---------------------------------------------------------------

# Prints "<pod> <phase> <ready>" per pod.
pod_states() {
	kubectl get pods -n "$1" -o go-template='{{range .items}}{{.metadata.name}} {{.status.phase}} {{range .status.conditions}}{{if eq .type "Ready"}}{{.status}}{{end}}{{end}}{{"\n"}}{{end}}'
}

# Pods of completed jobs are Succeeded and never Ready; every other pod must be Ready.
pods_ready() {
	local states
	states=$(pod_states "$1") || return 1
	[ -n "$states" ] || return 1
	! printf '%s\n' "$states" | awk '$2 != "Succeeded" && $3 != "True"' | grep -q .
}

project_ready() {
	kubectl get project -n "$1" "$(fullname "$1")" \
		-o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null
}

project_ready_now() { # namespace
	[ "$(project_ready "$1")" = True ] && pods_ready "$1"
}

# Prints "<container>=<image>" for every container in the namespace, sorted and unique.
pod_images() {
	kubectl get pods -n "$1" -o go-template='{{range .items}}{{range .spec.initContainers}}{{.name}}={{.image}}{{"\n"}}{{end}}{{range .spec.containers}}{{.name}}={{.image}}{{"\n"}}{{end}}{{end}}' 2>/dev/null |
		sort -u
}

# Prints "<deployment-or-statefulset>=<image>" for every workload in the namespace,
# which still works when no pod of a component exists for a moment.
workload_images() {
	{
		kubectl get deployment -n "$1" -o go-template='{{range .items}}{{range .spec.template.spec.initContainers}}{{.name}}={{.image}}{{"\n"}}{{end}}{{range .spec.template.spec.containers}}{{.name}}={{.image}}{{"\n"}}{{end}}{{end}}' 2>/dev/null
		kubectl get statefulset -n "$1" -o go-template='{{range .items}}{{range .spec.template.spec.initContainers}}{{.name}}={{.image}}{{"\n"}}{{end}}{{range .spec.template.spec.containers}}{{.name}}={{.image}}{{"\n"}}{{end}}{{end}}' 2>/dev/null
	} | sort -u
}

# Every container image of a project, from the pods and, when the pods are missing, from
# the workloads that own them.
project_images() {
	local images
	images=$(pod_images "$1")
	[ -n "$images" ] || images=$(workload_images "$1")
	printf '%s\n' "$images" | grep -v '^$'
}

secret_value() { # namespace secret key
	kubectl get secret -n "$1" "$2" -o go-template="{{index .data \"$3\" | base64decode}}" 2>/dev/null
}

http_code() { # port path [apikey]
	curl -s -o /dev/null -m 10 -w '%{http_code}' ${3:+-H "apikey: $3"} "http://127.0.0.1:$1$2"
}

# A forward is bound to the pod the Service pointed at when it started, so it has to be
# restarted after an upgrade replaces that pod.
restart_forward() { # namespace local_port
	stop_forwards
	forward_envoy "$1" "$2"
}

# True once the forwarded Envoy answers a real request with the given key.
wait_envoy() { # local_port apikey
	local _
	for _ in $(seq 60); do
		[ "$(http_code "$1" /auth/v1/health "$2")" = 200 ] && return 0
		sleep 1
	done
	return 1
}

forward_envoy() { # namespace local_port
	kubectl port-forward -n "$1" "svc/$(fullname "$1")-envoy" "$2:8000" >/dev/null 2>&1 &
	forward_pids+=($!)
	local _
	for _ in $(seq 30); do
		[ "$(http_code "$2" /auth/v1/health)" != 000 ] && return 0
		sleep 1
	done
	return 1
}

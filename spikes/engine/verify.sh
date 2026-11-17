#!/usr/bin/env bash
# Spike 2, part 1: two isolated projects on one k3s cluster with the community
# operator, unmodified.
set -u -o pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
bin="$here/.bin" # gitignored, holds the downloaded k3d
cluster="sibilla-spike-engine"
repo_name="supabase-community"
repo_url="https://supabase-community.github.io/supabase-kubernetes"
chart_version="0.8.4"
k3d_version="v5.9.0"
k3s_image="rancher/k3s:v1.37.2-k3s1"
operator_release="sibilla-operator"
ns_a="sibilla-a"
ns_b="sibilla-b"

rc_proxy_pid=
kubeconfig_for_cleanup=

failures=0

pass() {
	printf 'PASS %s: %s\n' "$1" "$2"
}

fail() {
	printf 'FAIL %s: %s\n' "$1" "$2"
	failures=$((failures + 1))
}

skip() {
	printf 'SKIP %s: %s\n' "$1" "$2"
}

note() {
	printf '   > %s\n' "$1"
}

cleanup() {
	for pid in $rc_proxy_pid; do
		kill "$pid" 2>/dev/null
	done
	if [ -n "$kubeconfig_for_cleanup" ]; then
		KUBECONFIG=$kubeconfig_for_cleanup "$bin/k3d" cluster delete "$cluster" >/dev/null 2>&1
	fi
}
trap cleanup EXIT

# --- download k3d -----------------------------------------------------------------

mkdir -p "$bin"
if [ ! -x "$bin/k3d" ]; then
	curl -fsSL "https://github.com/k3d-io/k3d/releases/download/$k3d_version/k3d-linux-amd64" -o "$bin/k3d" ||
		{ echo "cannot download k3d" >&2; exit 1; }
fi
sum=$(sha256sum "$bin/k3d" | awk '{print $1}')
want=$(curl -fsSL "https://github.com/k3d-io/k3d/releases/download/$k3d_version/checksums.txt" | awk '$2 ~ /k3d-linux-amd64$/{print $1}')
if [ "$sum" != "$want" ]; then
	echo "k3d checksum mismatch: $sum != $want" >&2
	exit 1
fi
chmod +x "$bin/k3d"

"$bin/k3d" version | head -1

# --- cluster ----------------------------------------------------------------------

"$bin/k3d" cluster create "$cluster" --image "$k3s_image" --kubeconfig-update-default=false >/dev/null ||
	{ echo "cannot create the cluster" >&2; exit 1; }
kubeconfig="$bin/kubeconfig-$cluster.yaml"
"$bin/k3d" kubeconfig write -o "$kubeconfig" "$cluster" >/dev/null
kubeconfig_for_cleanup=$kubeconfig
export KUBECONFIG=$kubeconfig

docker exec "k3d-$cluster-server-0" sh -c 'echo 512 > /proc/sys/fs/inotify/max_user_instances' 2>/dev/null ||
	note "cannot raise fs.inotify.max_user_instances on the node"

note "waiting for the node to be ready"
node_seen=0
for _ in $(seq 60); do
	if [ "$(kubectl get nodes -o name 2>/dev/null | wc -l)" -gt 0 ]; then
		node_seen=1
		break
	fi
	sleep 5
done
if [ $node_seen = 0 ] || ! kubectl wait --for=condition=Ready node --all --timeout=300s >/dev/null; then
	echo "node not ready" >&2
	exit 1
fi

# --- operator ---------------------------------------------------------------------

curl -fsSL -o /dev/null "$repo_url/index.yaml" ||
	{ echo "cannot reach $repo_url" >&2; exit 1; }
helm repo add "$repo_name" "$repo_url" >/dev/null 2>&1 ||
	helm repo add "$repo_name" "$repo_url" ||
	{ echo "cannot add the chart repo" >&2; exit 1; }
helm repo update >/dev/null

note "installing the operator $chart_version"
helm upgrade --install "$operator_release" "$repo_name/supabase-operator" --version "$chart_version" >/dev/null ||
	{ fail "setup" "operator chart does not install"; exit 1; }

# the chart installs into the release namespace, not a dedicated one (no dedicated namespace in its values)
operator_ns=$(helm status "$operator_release" -o json | jq -r '.namespace')

operator_start=$(date +%s)
note "waiting for the operator pod (namespace $operator_ns)"
kubectl wait -n "$operator_ns" --for=condition=Ready pod \
	--selector=app.kubernetes.io/name=supabase-operator --timeout=300s >/dev/null ||
	{ fail "setup" "operator pod not ready in 5 min"; exit 1; }
operator_ready_at=$(date +%s)

# --- two projects -----------------------------------------------------------------

for ns in $ns_a $ns_b; do
	kubectl create namespace "$ns" >/dev/null
	helm upgrade --install "$ns" "$repo_name/supabase-project" --version "$chart_version" \
		--namespace "$ns" -f "$here/values-project.yaml" >/dev/null ||
		{ fail "setup" "project chart does not install in $ns"; exit 1; }
done

# --- Criterion A: ready within 15 minutes ------------------------------------------

wait_projects() { # ns, expected deployments and statefulsets, polls until all are ready
	local ns=$1 deadline=$((SECONDS + 900)) n_deploy n_sts
	while [ $SECONDS -lt $deadline ]; do
		n_deploy=$(kubectl get deploy -n "$ns" -o name 2>/dev/null | wc -l)
		n_sts=$(kubectl get statefulset -n "$ns" -o name 2>/dev/null | wc -l)
		if [ "$n_deploy" -ge 5 ] && [ "$n_sts" -ge 3 ] &&
			kubectl wait -n "$ns" --for=condition=Available deploy --all --timeout=15s >/dev/null 2>&1 &&
			kubectl wait -n "$ns" --for=condition=Ready statefulset --all --timeout=15s >/dev/null 2>&1; then
			return 0
		fi
		sleep 15
	done
	return 1
}

ready_a_ok=1
ready_b_ok=1
note "waiting for both projects to become ready (${ns_a}, ${ns_b}), up to 15 min"
SECONDS=0
if ! wait_projects $ns_a; then ready_a_ok=0; fi
if ! wait_projects $ns_b; then ready_b_ok=0; fi
elapsed_for_ready=$SECONDS

# every non-terminated pod must be Ready (the one-shot password-sync job is Succeeded, not Ready)
for ns in $ns_a $ns_b; do
	pods_ready=$(kubectl get pod -n "$ns" -o json | jq -r '[.items[] | select(.status.phase == "Running") | (.status.containerStatuses | all(.ready))] | all')
	if [ "$pods_ready" != true ]; then
		[ "$ns" = "$ns_a" ] && ready_a_ok=0 || ready_b_ok=0
	fi
done

cr_ready_a=$(kubectl get project -n $ns_a "${ns_a}-supabase-project" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null)
cr_ready_b=$(kubectl get project -n $ns_b "${ns_b}-supabase-project" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null)
note "Project CR Ready condition (status.conditions[?(@.type==\"Ready\")].status): a=$cr_ready_a b=$cr_ready_b"

# the status field is status.conditions[?(@.type=="Ready")].status on the Project resource
[ "$cr_ready_a" = True ] || ready_a_ok=0
[ "$cr_ready_b" = True ] || ready_b_ok=0
if [ $ready_a_ok = 1 ] && [ $ready_b_ok = 1 ]; then
	pass "A ready-in-15-min" "all pods and both Project resources (status.conditions Ready=True) ready in ${elapsed_for_ready}s"
else
	fail "A ready-in-15-min" "a=$ready_a_ok (cr=$cr_ready_a) b=$ready_b_ok (cr=$cr_ready_b) after ${elapsed_for_ready}s"
fi

# --- Criterion B: through Envoy, auth and REST answer -------------------------------

get_secret_kv() { # ns name key
	command kubectl -n "$1" get secret "$2" -o jsonpath="{.data.$3}" 2>/dev/null | base64 -d
}
key_a=$(get_secret_kv $ns_a "${ns_a}-supabase-project-jwt" publishable-key)
key_b=$(get_secret_kv $ns_b "${ns_b}-supabase-project-jwt" publishable-key)
if [ -z "$key_a" ] || [ -z "$key_b" ]; then
	skip "B via-envoy" "no publishable-key in the *-supabase-project-jwt secrets"
else
	port_forward() { # ns local_port
		local ns=$1 lport=$2
		# two port-forwards cannot share the listening socket, so kill the old one first
		for pid in $rc_proxy_pid; do kill "$pid" 2>/dev/null; done
		rc_proxy_pid=
		kubectl port-forward -n "$ns" "svc/${ns}-supabase-project-envoy" "${lport}:8000" >/dev/null 2>&1 &
		rc_proxy_pid=$!
		local i
		for i in $(seq 30); do
			curl -so /dev/null "http://127.0.0.1:${lport}/auth/v1/health" && return 0
			sleep 1
		done
		return 1
	}

	b_ok=1
	port_forward $ns_a 18001 || b_ok=0
	if [ $b_ok = 1 ]; then
		health_a=$(curl -s -o /dev/null -w '%{http_code}' -H "apikey: $key_a" http://127.0.0.1:18001/auth/v1/health)
		rest_a=$(curl -s -o /dev/null -w '%{http_code}' -H "apikey: $key_a" http://127.0.0.1:18001/rest/v1/)
		note "${ns_a}: /auth/v1/health=$health_a /rest/v1/=$rest_a"
		[ "$health_a" = 200 ] && [ "$rest_a" = 200 ] || b_ok=0
	fi
	port_forward $ns_b 18002 || b_ok=0
	if [ $b_ok = 1 ]; then
		health_b=$(curl -s -o /dev/null -w '%{http_code}' -H "apikey: $key_b" http://127.0.0.1:18002/auth/v1/health)
		rest_b=$(curl -s -o /dev/null -w '%{http_code}' -H "apikey: $key_b" http://127.0.0.1:18002/rest/v1/)
		note "${ns_b}: /auth/v1/health=$health_b /rest/v1/=$rest_b"
		[ "$health_b" = 200 ] && [ "$rest_b" = 200 ] || b_ok=0
	fi
	if [ $b_ok = 1 ]; then
		pass "B via-envoy" "auth health and REST return 200 through each project's Envoy"
	else
		fail "B via-envoy" "auth/rest not reachable through Envoy (a: $health_a/$rest_a b: $health_b/$rest_b)"
	fi

	# --- Criterion C: isolation ---------------------------------------------------------

	db_a_pass=$(get_secret_kv $ns_a "${ns_a}-supabase-project-postgres-auth" password)
	db_b_pass=$(get_secret_kv $ns_b "${ns_b}-supabase-project-postgres-auth" password)
	db_a_pod=$(kubectl -n $ns_a get pod -o name | grep -m1 '^pod/.*-postgres-0$')
	db_b_pod=$(kubectl -n $ns_b get pod -o name | grep -m1 '^pod/.*-postgres-0$')
	db_a_uuid=$(kubectl -n $ns_a get pvc -o jsonpath='{.items[0].metadata.uid}')
	db_b_uuid=$(kubectl -n $ns_b get pvc -o jsonpath='{.items[0].metadata.uid}')

	c1="OK"
	[ "${#key_a}" -gt 0 ] && [ "${#key_b}" -gt 0 ] && [ "$key_a" != "$key_b" ] || c1="publishable keys equal or missing"
	jwta=$(get_secret_kv $ns_a "${ns_a}-supabase-project-jwt" secret-key)
	jwtb=$(get_secret_kv $ns_b "${ns_b}-supabase-project-jwt" secret-key)
	c1b="OK"
	[ -n "$jwta" ] && [ -n "$jwtb" ] && [ "$jwta" != "$jwtb" ] || c1b="jwt secrets equal or missing"
	c2="OK"
	[ -n "$db_a_pass" ] && [ -n "$db_b_pass" ] && [ "$db_a_pass" != "$db_b_pass" ] || c2="db passwords equal or missing"
	c3="OK"
	[ -n "$db_a_pod" ] && [ -n "$db_b_pod" ] && [ "$db_a_pod" != "$db_b_pod" ] || c3="same or missing postgres pod"
	c4="OK"
	[ -n "$db_a_uuid" ] && [ -n "$db_b_uuid" ] && [ "$db_a_uuid" != "$db_b_uuid" ] || c4="same or missing pvc"
	if [ $b_ok = 1 ]; then
		code_a_via_b=$(curl -s -o /dev/null -w '%{http_code}' -H "apikey: $key_a" http://127.0.0.1:18002/rest/v1/)
		code_b_via_a=$(curl -s -o /dev/null -w '%{http_code}' -H "apikey: $key_b" http://127.0.0.1:18001/rest/v1/)
		note "project A key against B envoy: $code_a_via_b, project B key against A envoy: $code_b_via_a"
		c5="OK"
		[ "$code_a_via_b" = 401 ] && [ "$code_b_via_a" = 401 ] || c5="cross-envoy codes: $code_a_via_b/$code_b_via_a (want 401/401)"
	else
		c5="cross-envoy check skipped (envoy not reachable)"
	fi
	if [ "$c1" = OK ] && [ "$c1b" = OK ] && [ "$c2" = OK ] && [ "$c3" = OK ] && [ "$c4" = OK ] && [ "${c5:-OK}" = OK ]; then
		pass "C isolation" "cross keys rejected with 401, jwt secrets and db passwords differ, own postgres pod and volume each"
	else
		fail "C isolation" "keys=$c1 jwt=$c1b cross=$c5 dbpass=$c2 pg-pod=$c3 pvc=$c4"
	fi

fi

# --- Criterion D: cross-namespace TCP to the other project's Postgres ----------------

# busybox nc: exit code 0 means the TCP connection opened
probe_pod="netcheck-$RANDOM"
kubectl run "$probe_pod" -n $ns_a --image=docker.io/library/busybox:1.37.0 --restart=Never --command -- sleep 600 >/dev/null 2>&1
if ! kubectl wait -n $ns_a --for=condition=Ready pod "$probe_pod" --timeout=300s >/dev/null 2>&1; then
	fail "D network" "probe pod $probe_pod never became ready"
else
	pg_svc_b=${ns_b}-supabase-project-postgres
	if kubectl exec -n $ns_a "$probe_pod" -- nc -z -w 5 "$pg_svc_b" 5432 >/dev/null 2>&1; then
		note "TCP ${ns_a} -> ${pg_svc_b}:5432 OPEN"
		pass "D network" "no network isolation between namespaces: a pod in $ns_a reaches the other project's Postgres"
	else
		note "TCP ${ns_a} -> ${pg_svc_b}:5432 BLOCKED"
		pass "D network" "namespaces are isolated at the network level: the pod in $ns_a cannot reach the other project's Postgres"
	fi
	kubectl delete pod "$probe_pod" -n $ns_a --ignore-not-found >/dev/null 2>&1
fi

# --- Criterion E: memory ------------------------------------------------------------

note "letting both projects idle for 5 minutes"
sleep 300

if ! command -v jq >/dev/null; then
	skip "E memory" "jq is not installed"
else
	pods=$(kubectl get --raw /apis/metrics.k8s.io/v1beta1/pods)
	# usage.memory is like "123456Ki"; byte_unit turns it into bytes
	mem_sum() { # namespace
		printf '%s' "$pods" | jq -r --arg ns "$1" '
			.items[]
			| select(.metadata.namespace == $ns)
			| .containers[].usage.memory
			| if endswith("Ki") then .[:-2] | tonumber * 1024
			  elif endswith("Mi") then .[:-2] | tonumber * 1048576
			  elif endswith("Gi") then .[:-2] | tonumber * 1073741824
			  else tonumber end' | awk '{s+=$1} END{printf "%d", s}'
	}
	total_a=$(mem_sum "$ns_a")
	total_b=$(mem_sum "$ns_b")
	operator_mem=$(mem_sum "$operator_ns")
	node_mem=$(kubectl get node -o jsonpath='{.items[0].status.allocatable.memory}')

	printf '%-12s %-44s %10s\n' "NAMESPACE" "POD" "MEMORY"
	printf '%s\n' "$pods" | jq -r --arg a "$ns_a" --arg b "$ns_b" --arg op "$operator_ns" '
		.items[]
		| select(.metadata.namespace==$a or .metadata.namespace==$b or .metadata.namespace==$op)
		| .metadata.namespace as $ns
		| [.metadata.name, ([.containers[].usage.memory
			| if endswith("Ki") then .[:-2] | tonumber * 1024
			  elif endswith("Mi") then .[:-2] | tonumber * 1048576
			  else tonumber end] | add)]
		| sprintf("%-12s %-44s %8.1f MiB", $ns, .[0], .[1]/1048576)'
	printf '%-12s %-44s %8.1f MiB\n' "$ns_a" "TOTAL" "$(awk "BEGIN{printf \"%.1f\", $total_a/1048576}")"
	printf '%-12s %-44s %8.1f MiB\n' "$ns_b" "TOTAL" "$(awk "BEGIN{printf \"%.1f\", $total_b/1048576}")"
	printf '%-12s %-44s %8.1f MiB\n' "$operator_ns" "TOTAL(operator)" "$(awk "BEGIN{printf \"%.1f\", $operator_mem/1048576}")"
	if [ -n "$total_a" ] && [ -n "$total_b" ] && [ -n "$operator_mem" ]; then
		pass "E memory" "a=$((total_a / 1024 / 1024))MiB b=$((total_b / 1024 / 1024))MiB operator=$((${operator_mem:-0} / 1024 / 1024))MiB node-allocatable=$node_mem"
	else
		fail "E memory" "metrics API empty (a=$total_a b=$total_b op=$operator_mem)"
	fi
fi

# --- Criterion F: cleanup -----------------------------------------------------------

for pid in $rc_proxy_pid; do kill "$pid" 2>/dev/null; done
rc_proxy_pid=
if [ "${SIBILLA_SPIKE_KEEP:-0}" = "1" ]; then
	skip "F cleanup" "SIBILLA_SPIKE_KEEP=1"
	kubeconfig_for_cleanup=
else
	"$bin/k3d" cluster delete "$cluster" >/dev/null 2>&1
	kubeconfig_for_cleanup=
	if docker ps -a --format '{{.Names}}' | grep -q "$cluster" || docker volume ls --format '{{.Name}}' | grep -q "$cluster"; then
		fail "F cleanup" "containers or volumes named $cluster still exist"
	else
		pass "F cleanup" "no containers or volumes named $cluster"
	fi
fi

# --- verdict ------------------------------------------------------------------------

printf '\nResult: '
if [ $failures -gt 0 ]; then
	echo "$failures criterion(a) failed"
	exit 1
else
	echo "all criteria passed"
fi

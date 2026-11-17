#!/usr/bin/env bash
# Spike 2, part 1: two projects on one k3s cluster with the community operator, unmodified.
# SIBILLA_SPIKE_KEEP=1 keeps the cluster; SIBILLA_SPIKE_IDLE sets the idle seconds before measuring memory.
set -u -o pipefail

# shellcheck source=lib.sh
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

chart_version="0.8.4"
# Defaults of operator v0.8.4 (internal/defaults/images.go) for the components we enable.
preload_images=(
	ghcr.io/supabase-community/supabase-operator:v0.8.4
	supabase/postgres:17.6.1.136
	supabase/gotrue:v2.197.0
	postgrest/postgrest:v14.18
	supabase/postgres-meta:v0.100.0
	supabase/realtime:v2.148.3
	supabase/storage-api:v1.89.12
	darthsim/imgproxy:v4.0.21
	supabase/studio:2026.11.02-sha-a05e7ec
	envoyproxy/envoy:v1.39.6
	"$probe_image"
)
ns_a="sibilla-a"
ns_b="sibilla-b"
ready_budget=900
idle_seconds=${SIBILLA_SPIKE_IDLE:-300}
port_a=18001
port_b=18002

# --- k3d ------------------------------------------------------------------------

download_k3d
pull_images "${preload_images[@]}"

# --- cluster --------------------------------------------------------------------

create_cluster
import_images "${preload_images[@]}"

# --- operator -------------------------------------------------------------------

install_operator "$chart_version"
operator_ready_at=$SECONDS

# --- two projects ---------------------------------------------------------------

for ns in $ns_a $ns_b; do
	note "installing supabase-project $chart_version as release $ns in namespace $ns"
	timeout 300 helm install "$ns" supabase-project --repo "$chart_repo" --version "$chart_version" \
		--namespace "$ns" --create-namespace -f "$here/values-project.yaml" >/dev/null ||
		die "project chart did not install in $ns"
done

# --- A: ready within 15 minutes of the operator being ready ---------------------

note "waiting up to $((ready_budget / 60)) min for both projects"
a_ok=0
while [ $((SECONDS - operator_ready_at)) -lt $ready_budget ]; do
	if [ "$(project_ready $ns_a)" = True ] && [ "$(project_ready $ns_b)" = True ] &&
		pods_ready $ns_a && pods_ready $ns_b; then
		a_ok=1
		break
	fi
	sleep 10
done
ready_after=$((SECONDS - operator_ready_at))
idle_since=$SECONDS

for ns in $ns_a $ns_b; do
	note "$ns pods:"
	pod_states "$ns" | sed 's/^/       /'
	note "$ns Project conditions:"
	kubectl get project -n "$ns" "$(fullname "$ns")" \
		-o go-template='{{range .status.conditions}}       {{.type}}={{.status}} {{.reason}}: {{.message}}{{"\n"}}{{end}}'
done
if [ $a_ok = 1 ]; then
	pass "A ready" "every pod Ready (completed job pods excepted) and both Project resources status.conditions[type=Ready].status=True, ${ready_after}s after the operator was ready"
else
	fail "A ready" "not ready after ${ready_after}s: Project Ready a=$(project_ready $ns_a) b=$(project_ready $ns_b)"
	for ns in $ns_a $ns_b; do
		kubectl get events -n "$ns" --sort-by=.lastTimestamp 2>/dev/null | grep -v Normal | tail -15
	done
fi

# --- B: auth and REST through each project's Envoy -------------------------------

pub_a=$(secret_value $ns_a "$(fullname $ns_a)-jwt" publishable-key)
pub_b=$(secret_value $ns_b "$(fullname $ns_b)-jwt" publishable-key)
note "jwt secret keys in $ns_a: $(kubectl get secret -n $ns_a "$(fullname $ns_a)-jwt" -o go-template='{{range $k, $v := .data}}{{$k}} {{end}}' 2>/dev/null)"

fwd_ok=1
forward_envoy $ns_a $port_a || fwd_ok=0
forward_envoy $ns_b $port_b || fwd_ok=0
if [ $fwd_ok = 0 ]; then
	fail "B envoy" "cannot port-forward to the Envoy services"
elif [ -z "$pub_a" ] || [ -z "$pub_b" ]; then
	fail "B envoy" "publishable-key missing from the jwt secrets"
else
	health_a=$(http_code $port_a /auth/v1/health "$pub_a")
	rest_a=$(http_code $port_a /rest/v1/ "$pub_a")
	health_b=$(http_code $port_b /auth/v1/health "$pub_b")
	rest_b=$(http_code $port_b /rest/v1/ "$pub_b")
	result="publishable key: a: health=$health_a rest=$rest_a, b: health=$health_b rest=$rest_b"
	if [ "$health_a$rest_a$health_b$rest_b" = 200200200200 ]; then
		pass "B envoy" "$result"
	else
		fail "B envoy" "$result (want 200 everywhere)"
	fi
	# Not part of the verdict: shows where a 401 or 403 above comes from.
	secret_a=$(secret_value $ns_a "$(fullname $ns_a)-jwt" secret-key)
	note "a: /auth/v1/health without key=$(http_code $port_a /auth/v1/health)," \
		"/rest/v1/ with secret-key=$(http_code $port_a /rest/v1/ "$secret_a")," \
		"/rest/v1/nosuchtable with publishable key=$(http_code $port_a /rest/v1/nosuchtable "$pub_a")"
fi

# --- C: isolation ----------------------------------------------------------------

c_problems=()
if [ $fwd_ok = 1 ] && [ -n "$pub_a" ] && [ -n "$pub_b" ]; then
	a_on_b=$(http_code $port_b /rest/v1/ "$pub_a")
	b_on_a=$(http_code $port_a /rest/v1/ "$pub_b")
	note "A's publishable key on B's Envoy: $a_on_b, B's on A's: $b_on_a"
	[ "$a_on_b" = 401 ] && [ "$b_on_a" = 401 ] || c_problems+=("cross keys got $a_on_b/$b_on_a, want 401/401")
else
	c_problems+=("cross-key check impossible without Envoy and keys")
fi

differs() { # label value_a value_b
	if [ -z "$2" ] || [ -z "$3" ]; then
		c_problems+=("$1 missing")
	elif [ "$2" = "$3" ]; then
		c_problems+=("$1 identical")
	fi
}
differs "publishable key" "$pub_a" "$pub_b"
differs "JWT signing secret (jwt-secret)" \
	"$(secret_value $ns_a "$(fullname $ns_a)-jwt" jwt-secret)" \
	"$(secret_value $ns_b "$(fullname $ns_b)-jwt" jwt-secret)"
differs "database password" \
	"$(secret_value $ns_a "$(fullname $ns_a)-postgres-auth" password)" \
	"$(secret_value $ns_b "$(fullname $ns_b)-postgres-auth" password)"

postgres_pod() { kubectl get pods -n "$1" -o name | grep -- '-postgres-0$'; }
# Prints the PersistentVolume bound to the Postgres pod's claims.
postgres_volume() {
	local pod claim
	pod=$(postgres_pod "$1" | cut -d/ -f2)
	[ -n "$pod" ] || return
	for claim in $(kubectl get pod -n "$1" "$pod" -o jsonpath='{.spec.volumes[*].persistentVolumeClaim.claimName}'); do
		kubectl get pvc -n "$1" "$claim" -o jsonpath='{.spec.volumeName}{"\n"}'
	done
}
pg_pod_a=$(postgres_pod $ns_a)
pg_pod_b=$(postgres_pod $ns_b)
pg_vol_a=$(postgres_volume $ns_a)
pg_vol_b=$(postgres_volume $ns_b)
note "Postgres $ns_a: $pg_pod_a on volume $pg_vol_a"
note "Postgres $ns_b: $pg_pod_b on volume $pg_vol_b"
[ -n "$pg_pod_a" ] && [ -n "$pg_pod_b" ] || c_problems+=("a project has no Postgres pod")
differs "Postgres volume" "$pg_vol_a" "$pg_vol_b"

if [ ${#c_problems[@]} = 0 ]; then
	pass "C isolation" "cross keys get 401, JWT secrets, publishable keys and DB passwords differ, one Postgres pod and volume per project"
else
	fail "C isolation" "$(IFS=';'; echo "${c_problems[*]}")"
fi
stop_forwards

# --- D: network between namespaces -----------------------------------------------

pg_service_b=$(kubectl get svc -n $ns_b -o go-template='{{range .items}}{{$n := .metadata.name}}{{range .spec.ports}}{{if eq (print .port) "5432"}}{{$n}}{{"\n"}}{{end}}{{end}}{{end}}' | head -1)
note "NetworkPolicies in the cluster: $(kubectl get networkpolicy -A --no-headers 2>/dev/null | wc -l)"
if [ -z "$pg_service_b" ]; then
	fail "D network" "no Service on port 5432 in $ns_b"
else
	target="$pg_service_b.$ns_b.svc.cluster.local"
	kubectl run netprobe -n $ns_a --image="$probe_image" --restart=Never --command -- sleep 600 >/dev/null
	if ! kubectl wait -n $ns_a --for=condition=Ready pod/netprobe --timeout=180s >/dev/null; then
		fail "D network" "probe pod in $ns_a never became ready"
	elif kubectl exec -n $ns_a netprobe -- nc -z -w 5 "$target" 5432; then
		pass "D network" "OPEN: a pod in $ns_a opened TCP to $target:5432, namespaces are not isolated"
	else
		pass "D network" "BLOCKED: a pod in $ns_a could not open TCP to $target:5432"
	fi
	kubectl delete pod -n $ns_a netprobe --wait=false >/dev/null 2>&1
fi

# --- E: idle memory --------------------------------------------------------------

wait_left=$((idle_seconds - (SECONDS - idle_since)))
if [ $wait_left -gt 0 ]; then
	note "letting both projects idle ${wait_left}s more (${idle_seconds}s since ready)"
	sleep "$wait_left"
fi

if ! kubectl top pod -A >/dev/null 2>&1; then
	fail "E memory" "metrics API not answering: $(kubectl top pod -A 2>&1 | tail -1)"
else
	# kubectl top prints Mi for pods; sums are in Mi
	top_ns() { kubectl top pod -n "$1" --no-headers | awk '{sub(/Mi$/, "", $3); print $1, $3}'; }
	printf '\n%-12s %-48s %8s\n' NAMESPACE POD MEMORY
	declare -A total
	for ns in $ns_a $ns_b $operator_ns kube-system; do
		total[$ns]=0
		while read -r pod mem; do
			printf '%-12s %-48s %6s Mi\n' "$ns" "$pod" "$mem"
			total[$ns]=$((total[$ns] + mem))
		done < <(top_ns "$ns")
	done
	printf '\n%-40s %8s\n' WHAT MEMORY
	printf '%-40s %6s Mi\n' "project $ns_a" "${total[$ns_a]}" "project $ns_b" "${total[$ns_b]}" \
		"operator ($operator_ns)" "${total[$operator_ns]}" "kube-system pods" "${total[kube-system]}"
	node_used=$(kubectl top node --no-headers | awk '{sub(/Mi$/, "", $4); print $4}')
	pods_sum=$((total[$ns_a] + total[$ns_b] + total[$operator_ns] + total[kube-system]))
	printf '%-40s %6s Mi\n' "node $node_name (metrics API)" "$node_used" \
		"node minus all pods (k3s, containerd)" "$((node_used - pods_sum))"
	printf '%-40s %9s\n' "node container (docker stats)" \
		"$(docker stats --no-stream --format '{{.MemUsage}}' "$node_name" | cut -d/ -f1)"
	if [ "${total[$ns_a]}" -gt 0 ] && [ "${total[$ns_b]}" -gt 0 ]; then
		pass "E memory" "a=${total[$ns_a]}Mi b=${total[$ns_b]}Mi operator=${total[$operator_ns]}Mi node=${node_used}Mi"
	else
		fail "E memory" "metrics API returned no pod memory for the projects"
	fi
fi

# --- F: cleanup ------------------------------------------------------------------

stop_forwards
if [ "${SIBILLA_SPIKE_KEEP:-0}" = 1 ]; then
	skip "F cleanup" "SIBILLA_SPIKE_KEEP=1, cluster kept (KUBECONFIG=$KUBECONFIG)"
else
	delete_cluster
	cleanup_done=1
	left=$(leftovers)
	if [ -z "$left" ]; then
		pass "F cleanup" "no container, volume or network named $cluster left"
	else
		fail "F cleanup" "left behind: $(echo $left)"
	fi
fi

echo
if [ $failures -gt 0 ]; then
	echo "Result: $failures criterion(s) failed"
	exit 1
fi
echo "Result: all criteria passed"

#!/usr/bin/env bash
# Spike 2, part 2: a project run by the community operator, exercised with supabase-js,
# then upgraded from chart 0.8.3 to 0.8.4 through the operator.
# SIBILLA_SPIKE_KEEP=1 keeps the cluster.
set -u -o pipefail

# shellcheck source=lib.sh
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

ns="sibilla-a"
port=18003
old_version=0.8.3
new_version=0.8.4
supabase_js_version=2.119.0
ready_budget=900
upgrade_ready_budget=900
work=$(mktemp -d "${TMPDIR:-/tmp}/sibilla-spike-clients.XXXXXX")
state="$work/state.json"
clients_log="$work/clients.log"

# Component images of operator v0.8.3 and v0.8.4 (internal/defaults/images.go), same
# order. The operator image itself is checked separately: it runs in another namespace.
images_old=(
	supabase/postgres:17.6.1.136
	supabase/gotrue:v2.197.0
	postgrest/postgrest:v14.18
	supabase/postgres-meta:v0.100.0
	supabase/realtime:v2.143.3
	supabase/storage-api:v1.81.0
	darthsim/imgproxy:v3.31.4
	supabase/studio:2026.10.12-sha-3699278
	envoyproxy/envoy:v1.39.1
)
images_new=(
	supabase/postgres:17.6.1.136
	supabase/gotrue:v2.197.0
	postgrest/postgrest:v14.18
	supabase/postgres-meta:v0.100.0
	supabase/realtime:v2.148.3
	supabase/storage-api:v1.89.12
	darthsim/imgproxy:v4.0.21
	supabase/studio:2026.11.02-sha-a05e7ec
	envoyproxy/envoy:v1.39.6
)

# lib.sh runs this from its own EXIT trap, so the cluster and the work directory go
# away together, also when a check fails.
extra_cleanup=remove_work
remove_work() { rm -rf "$work"; }
mkdir -p "$work"

# --- tooling --------------------------------------------------------------------

command -v docker >/dev/null || die "docker is not installed"
command -v kubectl >/dev/null || die "kubectl is not installed"
command -v helm >/dev/null || die "helm is not installed"
command -v node >/dev/null || die "node is not installed"
command -v npm >/dev/null || die "npm is not installed"
note "node $(node --version), npm $(npm --version), helm $(helm version --short 2>/dev/null), kubectl $(kubectl version --client -o json 2>/dev/null | awk -F'"' '/gitVersion/{print $4; exit}')"

download_k3d
pull_images "ghcr.io/supabase-community/supabase-operator:v$old_version" \
	"ghcr.io/supabase-community/supabase-operator:v$new_version" \
	"${images_old[@]}" "${images_new[@]}" "$probe_image"

# --- cluster and 0.8.3 -----------------------------------------------------------

inotify_at_start=$(cat "$inotify_limit")
create_cluster
import_images "ghcr.io/supabase-community/supabase-operator:v$old_version" \
	"ghcr.io/supabase-community/supabase-operator:v$new_version" \
	"${images_old[@]}" "${images_new[@]}" "$probe_image"

install_operator "$old_version"
operator_ready_at=$SECONDS

note "installing supabase-project $old_version as release $ns in namespace $ns"
timeout 300 helm install "$ns" supabase-project --repo "$chart_repo" --version "$old_version" \
	--namespace "$ns" --create-namespace -f "$here/values-project.yaml" >/dev/null ||
	die "project chart did not install in $ns"

note "waiting up to $((ready_budget / 60)) min for the project"
a_ok=0
while [ $((SECONDS - operator_ready_at)) -lt $ready_budget ]; do
	if project_ready_now "$ns"; then
		a_ok=1
		break
	fi
	sleep 5
done
note "project ready after $((SECONDS - operator_ready_at))s"
pod_states "$ns" | sed 's/^/       /'

# --- migration through the operator's own Migration resource ---------------------

migration_applied=0
if [ $a_ok = 1 ]; then
	note "applying the user schema as Migration sibilla-a-spike-schema"
	kubectl apply -f "$here/migration.yaml" >/dev/null || note "cannot apply the Migration resource"
	for _ in $(seq 120); do
		[ "$(kubectl get migration -n "$ns" sibilla-a-spike-schema \
			-o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null)" = True ] && {
			migration_applied=1
			break
		}
		sleep 5
	done
	kubectl get migration -n "$ns" sibilla-a-spike-schema \
		-o go-template='{{range .status.conditions}}       {{.type}}={{.status}} {{.reason}}: {{.message}}{{"\n"}}{{end}}' 2>/dev/null
fi

if [ $a_ok = 1 ] && [ $migration_applied = 1 ]; then
	pass "A ready" "at $old_version the project is ready and Migration sibilla-a-spike-schema applied"
elif [ $a_ok = 1 ]; then
	fail "A ready" "at $old_version the project is ready but the Migration did not apply"
else
	fail "A ready" "at $old_version the project was not ready after $((ready_budget / 60)) min"
	kubectl get events -n "$ns" --sort-by=.lastTimestamp 2>/dev/null | grep -v Normal | tail -15
fi

# --- supabase-js, from a temporary directory -------------------------------------

note "installing @supabase/supabase-js $supabase_js_version in $work"
(
	cd "$work" &&
		npm install --silent --no-audit --no-fund --cache "$work/.npm-cache" \
			"@supabase/supabase-js@$supabase_js_version" >/dev/null 2>&1
) || die "cannot install @supabase/supabase-js $supabase_js_version"
cp "$here/clients.mjs" "$work/clients.mjs"

operator_images() {
	kubectl get pods -n "$operator_ns" -o jsonpath='{range .items[*]}{.spec.containers[0].image}{"\n"}{end}' 2>/dev/null | sort -u
}

# True when every container image in the namespace is a 0.8.4 default and every image
# that differs between the two releases is present.
images_moved() { # pod_images output
	local stale missing i
	stale=$(printf '%s\n' "$1" | awk -F= '{print $2}' | sort -u | while read -r image; do
		[ -z "$image" ] && continue
		printf '%s\n' "${images_new[@]}" | grep -qxF "$image" || echo "$image"
	done)
	missing=$(for i in "${!images_new[@]}"; do
		[ "${images_old[$i]}" = "${images_new[$i]}" ] && continue
		printf '%s\n' "$1" | grep -qF "=${images_new[$i]}" || echo "${images_new[$i]}"
	done)
	[ -z "$stale" ] && [ -z "$missing" ]
}

pub=$(secret_value "$ns" "$(fullname "$ns")-jwt" publishable-key)
if [ -z "$pub" ]; then
	fail "B clients" "publishable-key missing from the jwt secret"
elif ! forward_envoy "$ns" "$port"; then
	fail "B clients" "cannot port-forward to the Envoy service"
else
	url="http://127.0.0.1:$port"
	run_clients() { # extra-args...
		(cd "$work" && node clients.mjs --url "$url" --key "$pub" --state "$state" "$@") 2>&1 |
			tee "$clients_log"
		return "${PIPESTATUS[0]}"
	}
	if run_clients >/dev/null; then
		pass "B clients" "at $old_version every supabase-js check passed: $(grep -c '^PASS' "$clients_log") checks"
	else
		fail "B clients" "at $old_version supabase-js reported failures"
	fi
	sed 's/^/   > /' "$clients_log"

	# --- upgrade -----------------------------------------------------------------

	before_images=$(project_images "$ns")
	before_operator=$(operator_images)
	note "operator images before the upgrade: $(printf '%s ' $before_operator)"
	note "project images before the upgrade:"
	printf '%s\n' "$before_images" | sed 's/^/       /'

	upgrade_started=$SECONDS
	note "upgrading supabase-operator to $new_version"
	timeout 600 helm upgrade supabase-operator supabase-operator --repo "$chart_repo" --version "$new_version" \
		--namespace "$operator_ns" --wait --timeout 10m >/dev/null ||
		note "operator helm upgrade did not settle in 10 minutes"
	note "upgrading supabase-project to $new_version"
	timeout 300 helm upgrade "$ns" supabase-project --repo "$chart_repo" --version "$new_version" \
		--namespace "$ns" -f "$here/values-project.yaml" >/dev/null ||
		note "project helm upgrade failed"

	# helm upgrade returns before the operator has moved anything, so poll until the
	# project is ready on the new images; the not-ready window is the gap in between.
	not_ready_from=
	not_ready_until=
	ready_again=0
	while [ $((SECONDS - upgrade_started)) -lt $upgrade_ready_budget ]; do
		after_images=$(project_images "$ns")
		if project_ready_now "$ns"; then
			[ -n "$not_ready_from" ] && [ -z "$not_ready_until" ] && not_ready_until=$SECONDS
			if images_moved "$after_images"; then
				ready_again=1
				break
			fi
		else
			[ -n "$not_ready_from" ] || not_ready_from=$SECONDS
		fi
		sleep 3
	done
	upgrade_seconds=$((SECONDS - upgrade_started))
	not_ready_seconds=0
	[ -n "$not_ready_from" ] && not_ready_seconds=$(( ${not_ready_until:-$SECONDS} - not_ready_from ))

	after_images=$(project_images "$ns")
	after_operator=$(operator_images)
	note "operator images after the upgrade: $(printf '%s ' $after_operator)"
	note "project images after the upgrade:"
	printf '%s\n' "$after_images" | sed 's/^/       /'
	note "project not ready for ${not_ready_seconds}s during the upgrade (helm upgrade to ready on $new_version: ${upgrade_seconds}s)"

	# Every image in the namespace must be a 0.8.4 default, and every image that
	# differs between the two releases must be there.
	stale=$(printf '%s\n' "$after_images" | awk -F= '{print $2}' | sort -u | while read -r image; do
		[ -z "$image" ] && continue
		printf '%s\n' "${images_new[@]}" | grep -qxF "$image" || echo "$image"
	done)
	missing=$(for i in "${!images_new[@]}"; do
		[ "${images_old[$i]}" = "${images_new[$i]}" ] && continue
		printf '%s\n' "$after_images" | grep -qF "=${images_new[$i]}" || echo "${images_new[$i]}"
	done)
	want_operator="ghcr.io/supabase-community/supabase-operator:v$new_version"
	[ "$after_operator" = "$want_operator" ] || stale="$stale operator=$after_operator"
	if [ -z "$after_images" ] || [ -z "$before_images" ]; then
		fail "C upgrade" "cannot read the container images: before=$(printf '%s ' "$before_images") after=$(printf '%s ' "$after_images")"
	elif [ $ready_again = 1 ] && [ -z "$stale" ] && [ -z "$missing" ]; then
		pass "C upgrade" "every component on the $new_version images, ready again ${upgrade_seconds}s after the upgrade started, not ready for ${not_ready_seconds}s"
	elif [ $ready_again = 0 ]; then
		fail "C upgrade" "not ready on the $new_version images $((upgrade_ready_budget / 60)) min after the upgrade; stale=$(printf '%s ' $stale) missing=$(printf '%s ' $missing)"
	else
		fail "C upgrade" "images not moved to $new_version: stale=$(printf '%s ' $stale) missing=$(printf '%s ' $missing)"
	fi

	# --- data and users survive ---------------------------------------------------

	# The upgrade replaced the Envoy pod, so the forward from before it talks to nothing.
	note "restarting the port-forward to the Envoy service"
	if restart_forward "$ns" "$port" && wait_envoy "$port" "$pub"; then
		envoy_after=1
		note "Envoy answers again on 127.0.0.1:$port"
	else
		envoy_after=0
		note "Envoy does not answer on 127.0.0.1:$port after the upgrade"
	fi

	if [ $envoy_after = 0 ]; then
		fail "D kept" "cannot reach the Envoy service after the upgrade, so the old users and data cannot be checked"
	elif run_clients --reuse >/dev/null; then
		pass "D kept" "notes and files written before the upgrade are still there and the old users can sign in"
	else
		fail "D kept" "something written before the upgrade is gone, or an old user cannot sign in"
	fi
	sed 's/^/   > /' "$clients_log"

	if [ $envoy_after = 0 ]; then
		fail "E clients" "cannot reach the Envoy service after the upgrade"
	elif run_clients >/dev/null; then
		pass "E clients" "at $new_version every supabase-js check passed again with new users"
	else
		fail "E clients" "at $new_version supabase-js reported failures with new users"
	fi
	sed 's/^/   > /' "$clients_log"
fi
stop_forwards

# --- cleanup ---------------------------------------------------------------------

if [ "${SIBILLA_SPIKE_KEEP:-0}" = 1 ]; then
	skip "F cleanup" "SIBILLA_SPIKE_KEEP=1, cluster kept (KUBECONFIG=$KUBECONFIG)"
else
	delete_cluster
	cleanup_done=1
	left=$(leftovers)
	inotify_now=$(cat "$inotify_limit")
	if [ -z "$left" ] && [ "$inotify_now" = "$inotify_at_start" ]; then
		pass "F cleanup" "no container, volume or network named $cluster left, fs.inotify.max_user_instances back to $inotify_now"
	elif [ -n "$left" ]; then
		fail "F cleanup" "left behind: $(echo $left)"
	else
		fail "F cleanup" "fs.inotify.max_user_instances is $inotify_now, was $inotify_at_start before the run"
	fi
fi

echo
if [ $failures -gt 0 ]; then
	echo "Result: $failures criterion(s) failed"
	exit 1
fi
echo "Result: all criteria passed"

#!/usr/bin/env bash
# Spike 2, part 3: project A pinned to the 0.8.3 images under operator 0.8.4,
# B on the 0.8.4 defaults, then A moved with `helm upgrade`.
# SIBILLA_SPIKE_KEEP=1 keeps the cluster.
set -u -o pipefail

# shellcheck source=lib.sh
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

chart_version="0.8.4"
pin_file="$here/values-pin-0.8.3.yaml"

preload_images=(
	ghcr.io/supabase-community/supabase-operator:v0.8.4
	supabase/postgres:17.6.1.136
	supabase/gotrue:v2.197.0
	postgrest/postgrest:v14.18
	supabase/postgres-meta:v0.100.0
	supabase/realtime:v2.148.3
	supabase/realtime:v2.143.3
	supabase/storage-api:v1.89.12
	supabase/storage-api:v1.81.0
	darthsim/imgproxy:v4.0.21
	darthsim/imgproxy:v3.31.4
	supabase/studio:2026.11.02-sha-a05e7ec
	supabase/studio:2026.10.12-sha-3699278
	envoyproxy/envoy:v1.39.6
	envoyproxy/envoy:v1.39.1
	"$probe_image"
)
ns_a="sibilla-a"
ns_b="sibilla-b"
port_a=18001
port_b=18002
ready_budget=900
pin_seconds=180

# Containers whose image differs between the operator's 0.8.3 and 0.8.4 defaults,
# measured in part 2, as name|old-tag|new-tag. auth, rest, meta, postgres and its
# job pods use the same tag in both releases.
differing=(
	"realtime|supabase/realtime:v2.143.3|supabase/realtime:v2.148.3"
	"storage|supabase/storage-api:v1.81.0|supabase/storage-api:v1.89.12"
	"imgproxy|darthsim/imgproxy:v3.31.4|darthsim/imgproxy:v4.0.21"
	"studio|supabase/studio:2026.10.12-sha-3699278|supabase/studio:2026.11.02-sha-a05e7ec"
	"envoy|envoyproxy/envoy:v1.39.1|envoyproxy/envoy:v1.39.6"
	"envoy-init|envoyproxy/envoy:v1.39.1|envoyproxy/envoy:v1.39.6"
)

name_of() { local IFS='|'; set -- $1; echo "$1"; }
old_tag_of() { local IFS='|'; set -- $1; echo "$2"; }
new_tag_of() { local IFS='|'; set -- $1; echo "$3"; }

# The full container set of the default project (part 2), per release: the
# differing components on their release tag and the stable ones on the common tag.
expected_images() { # old(0=0.8.4, 1=0.8.3)
	for entry in "${differing[@]}"; do
		[ "$1" = 1 ] && printf '%s=%s\n' "$(name_of "$entry")" "$(old_tag_of "$entry")" ||
			printf '%s=%s\n' "$(name_of "$entry")" "$(new_tag_of "$entry")"
	done
	printf 'auth=supabase/gotrue:v2.197.0\n'
	printf 'rest=postgrest/postgrest:v14.18\n'
	printf 'meta=supabase/postgres-meta:v0.100.0\n'
	printf 'postgres=supabase/postgres:17.6.1.136\n'
	printf 'migration=supabase/postgres:17.6.1.136\n'
	printf 'password-sync=supabase/postgres:17.6.1.136\n'
	printf 'init-pgsodium=supabase/postgres:17.6.1.136\n'
}

# True when the namespace runs exactly the expected container set. Job pods
# only exist the first time they run, so the stable job containers are allowed
# to be missing, but the four deployments' containers must all be there.
images_complete() { # namespace old(0|1)
	local got missing stable
	got=$(project_images "$1")
	[ -n "$got" ] || return 1
	missing=$(comm -23 <(expected_images "$2" | sort -u) <(printf '%s\n' "$got" | sort -u))
	stable='migration|password-sync|init-pgsodium'
	[ -z "$(printf '%s\n' "$missing" | grep -Ev "^($stable)=")" ] &&
		[ -z "$(printf '%s\n' "$got" | grep -vFf <(expected_images "$2") | grep -Ev '^(migration|password-sync|init-pgsodium)=')" ]
}

# Prints "<container>=<image>" for each entry of `differing` found in the
# namespace, prefixed by "found " when the container exists there.
found_images() { # namespace
	local entry name wanted got
	for entry in "${differing[@]}"; do
		name=$(name_of "$entry")
		got=$(project_images "$1" | grep "^$name=" | head -1)
		[ -n "$got" ] && printf 'found %s\n' "$got"
	done
}

# True when every differing container in the namespace runs the expected tag
# (old=1 means the 0.8.3 pin, old=0 the 0.8.4 default).
images_match() { # namespace old(0|1)
	local entry name wanted got problems=0 found=0
	for entry in "${differing[@]}"; do
		name=$(name_of "$entry")
		[ "$2" = 1 ] && wanted=$(old_tag_of "$entry") || wanted=$(new_tag_of "$entry")
		got=$(project_images "$1" | grep "^$name=" | head -1)
		if [ -z "$got" ]; then
			note "$1: container $name not found in the image list"
			problems=$((problems + 1))
		elif [ "$got" != "$name=$wanted" ]; then
			note "$1: $got, want $wanted"
			problems=$((problems + 1))
		else
			found=$((found + 1))
		fi
	done
	[ $problems = 0 ] && [ $found = ${#differing[@]} ]
}

# True once the namespace is ready and every differing container runs the
# expected tag (old=1 means the 0.8.3 pin, old=0 the 0.8.4 default).
wait_ready_and_pinned() { # namespace old(0|1)
	local waited=0
	while [ $waited -lt $ready_budget ]; do
		if project_ready_now "$1" && images_match "$1" "$2"; then
			return 0
		fi
		sleep 10
		waited=$((waited + 10))
	done
	return 1
}

install_project() { # namespace pin?("pin" or empty)
	local args=(-f "$here/values-project.yaml")
	[ -n "$2" ] && args+=(-f "$pin_file")
	note "installing supabase-project $chart_version as release $1 in namespace $1"
	timeout 300 helm install "$1" supabase-project --repo "$chart_repo" --version "$chart_version" \
		--namespace "$1" --create-namespace "${args[@]}" >/dev/null ||
		die "project chart did not install in $1"
}


# Prints "<pod> <restarts> <phase>" per pod, to prove a later step did not
# recreate or restart any of them.
pod_fingerprint() { # namespace
	kubectl get pods -n "$1" -o jsonpath='{range .items[*]}{.metadata.name} {.status.containerStatuses[0].restartCount} {.status.phase}{"\n"}{end}' 2>/dev/null
}

# --- k3d ------------------------------------------------------------------------

download_k3d
pull_images "${preload_images[@]}"
create_cluster
import_images "${preload_images[@]}"
install_operator "$chart_version"
operator_ready_at=$SECONDS

# --- criterion A: A pinned to 0.8.3, B on the 0.8.4 defaults, both ready -----------

install_project "$ns_a" "pin"
install_project "$ns_b" ""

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

for ns in $ns_a $ns_b; do
	note "$ns images:"
	found_images "$ns" | sed 's/^/       /'
done

a_match=1
images_match $ns_a 1 && images_complete $ns_a 1 || a_match=0
images_match $ns_b 0 && images_complete $ns_b 0 || a_match=0
if [ $a_ok = 1 ] && [ $a_match = 1 ]; then
	pass "A pin" "both projects ready ${ready_after}s after the operator; every differing container in $ns_a on its 0.8.3 image, every one in $ns_b on 0.8.4"
else
	fail "A pin" "after ${ready_after}s: ready a=$(project_ready $ns_a) b=$(project_ready $ns_b);$(images_match $ns_a 1 || echo " $ns_a not on the 0.8.3 images;")$(images_match $ns_b 0 || echo " $ns_b not on the 0.8.4 images")"
	for ns in $ns_a $ns_b; do
		kubectl get events -n "$ns" --sort-by=.lastTimestamp 2>/dev/null | grep -v Normal | tail -15
	done
fi

# Snapshot of B's pods, to prove C did not touch it.
b_pods_before=$(pod_fingerprint $ns_b)

# --- criterion B: the pin survives a forced reconcile ----------------------------

sleep $pin_seconds
note "forcing a reconcile of the $ns_a component resources"
for kind in Realtime Storage Studio Envoy; do
	kubectl annotate -n $ns_a "$kind" "$(fullname $ns_a)" "sibilla-spike/verify=$SECONDS" --overwrite >/dev/null 2>&1
done
# Give the operator time to notice, then re-check the images.
sleep 30
b_ok=1
images_match $ns_a 1 && images_complete $ns_a 1 || b_ok=0
if [ $b_ok = 1 ] && [ "$(project_ready $ns_a)" = True ] && pods_ready $ns_a; then
	pass "B holds" "3 min after ready and 30s after annotating the Realtime, Storage, Studio and Envoy resources of $ns_a, every $ns_a image is still the 0.8.3 one"
else
	fail "B holds" "after the forced reconcile, $ns_a is not on the 0.8.3 images any more (or not ready)"
fi

# --- criterion C: unpin A with helm upgrade, B untouched --------------------------

unpin_started=$SECONDS
note "helm upgrade of $ns_a without the pin values"
timeout 300 helm upgrade "$ns_a" supabase-project --repo "$chart_repo" --version "$chart_version" \
	--namespace "$ns_a" -f "$here/values-project.yaml" >/dev/null ||
	die "helm upgrade of $ns_a failed"
if wait_ready_and_pinned $ns_a 0 && images_complete $ns_a 0 && images_complete $ns_b 0; then
	pass "C unpin" "$ns_a on the 0.8.4 images and ready again, $((SECONDS - unpin_started))s after the upgrade started; $ns_b still complete on 0.8.4"
else
	fail "C unpin" "$ns_a did not come back ready on the 0.8.4 images within $((ready_budget / 60)) min"
fi
note "$ns_a images now:"
found_images $ns_a | sed 's/^/       /'

b_pods_after=$(pod_fingerprint $ns_b)
pod_count=$(pod_states $ns_b | grep -c .)
compared_ok=1
[ "$(printf '%s\n' "$b_pods_before" | grep -c .)" -ge "$pod_count" ] || compared_ok=0
[ "$(printf '%s\n' "$b_pods_after" | grep -c .)" -ge "$pod_count" ] || compared_ok=0
[ -n "$b_pods_before" ] && [ "$b_pods_before" = "$b_pods_after" ] || compared_ok=0
if [ $compared_ok = 1 ]; then
	pass "C untouched" "$(echo "$b_pods_after" | awk '{printf "%s: %s restarts, ", $1, $2}')no pod in $ns_b changed"
else
	fail "C untouched" "$ns_b changed or the list is short ($compared_ok, $pod_count pods): before [$b_pods_before], after [$b_pods_after]"
fi

# --- criterion D: Envoy answers through both projects ----------------------------

pub_a=$(secret_value $ns_a "$(fullname $ns_a)-jwt" publishable-key)
pub_b=$(secret_value $ns_b "$(fullname $ns_b)-jwt" publishable-key)
forward_envoy $ns_a $port_a || true
forward_envoy $ns_b $port_b || true
for pair in "$ns_a $port_a $pub_a" "$ns_b $port_b $pub_b"; do
	set -- $pair
	if wait_envoy "$2" "$3"; then
		pass "D envoy $1" "GET /auth/v1/health through Envoy with the publishable key returns 200"
	else
		fail "D envoy $1" "GET /auth/v1/health through Envoy did not return 200"
	fi
done
stop_forwards

# --- cleanup ---------------------------------------------------------------------

stop_forwards
if [ "${SIBILLA_SPIKE_KEEP:-0}" = 1 ]; then
	skip "cleanup" "SIBILLA_SPIKE_KEEP=1, cluster kept (KUBECONFIG=$KUBECONFIG)"
else
	delete_cluster
	cleanup_done=1
	left=$(leftovers)
	if [ -z "$left" ]; then
		pass "cleanup" "no container, volume or network named $cluster left"
	else
		fail "cleanup" "left behind: $(echo $left)"
	fi
fi

echo
if [ $failures -gt 0 ]; then
	echo "Result: $failures criterion(s) failed"
	exit 1
fi
echo "Result: all criteria passed"

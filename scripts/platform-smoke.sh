#!/usr/bin/env bash
# Smoke test of the platform: against a running `make env-up`, bootstrap,
# one authenticated request, the RBAC check, and a restart of both pods.
# shellcheck disable=SC2329
set -uo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cache="$here/.cache/local-env"

# The kubectl calls in this script need the environment's cluster.
[ -f "$cache/kubeconfig" ] || { printf 'FAIL prerequisites: no environment found, run make env-up\n' >&2; exit 1; }
export KUBECONFIG="$cache/kubeconfig"

api_url="http://api.sibilla.localhost:18000"
email="smoke-$(date +%Y%m%d%H%M%S)@example.com"
org_slug="smoke-org"
org_name="Smoke Org"
token_file="$cache/platform-token"

failures=0
step_out=$(mktemp)
trap 'rm -f "$step_out"' EXIT
note() { printf '   > %s\n' "$*"; }

# step <name> <command...>: silent on success, output shown on failure so the
# FAIL line sits next to the relevant output.
step() {
	local name=$1
	shift
	if "$@" >"$step_out" 2>&1; then
		printf 'PASS %s\n' "$name"
	else
		printf 'FAIL %s\n' "$name"
		sed 's/^/   > /' "$step_out"
		failures=$((failures + 1))
	fi
}

bootstrap() {
	make -C "$here" env-bootstrap EMAIL="$email" ORG_SLUG="$org_slug" ORG_NAME="$org_name" >/dev/null 2>&1 ||
		{ note "make env-bootstrap failed; is the environment up?"; return 1; }
	[ -s "$token_file" ] || { note "no token in $token_file"; return 1; }
	token=$(tr -d '\n' <"$token_file")
	[ "${token:0:4}" = "sbp_" ] || { note "the token has the wrong shape"; return 1; }
}

list_organizations() { # [expected_count]
	local body code
	body=$(curl -s -m 10 -w '\n%{http_code}' -H "Authorization: Bearer $token" "$api_url/v1/organizations")
	code=$(tail -n1 <<<"$body")
	body=$(sed '$d' <<<"$body")
	[ "$code" = 200 ] || { note "expected 200, got $code: $body"; return 1; }
	local expected=${1:-}
	if [ -n "$expected" ]; then
		local count
		count=$(python3 -c 'import json,sys; print(len(json.load(sys.stdin)))' <<<"$body" 2>/dev/null) ||
			{ note "the answer is not a JSON list: $body"; return 1; }
		[ "$count" = "$expected" ] || { note "expected $expected organizations, got $count: $body"; return 1; }
	fi
	python3 - "$body" <<'EOF' || return 1
import json, sys
orgs = json.loads(sys.argv[1])
assert any(o["id"] == "smoke-org" and o["name"] == "Smoke Org" for o in orgs), orgs
EOF
}

refused_without_token() {
	local code body
	body=$(curl -s -m 10 -w '\n%{http_code}' "$api_url/v1/organizations")
	code=$(tail -n1 <<<"$body")
	body=$(sed '$d' <<<"$body")
	[ "$code" = 401 ] || { note "expected 401 without a token, got $code: $body"; return 1; }
	python3 - "$body" <<'EOF' || return 1
import json, sys
error = json.loads(sys.argv[1])
assert isinstance(error, dict) and error.get("message"), error
EOF
}

# kubectl auth can-i runs with the API's own ServiceAccount, so the answer is
# what the engine would get in the pod. Every verb here is a real Kubernetes
# verb: "read" is not one and would answer "no" whatever the rules say.
can_i() { # <yes|no> <resource>...
	local want=$1
	shift
	local got
	got=$(kubectl auth can-i "$@" --as=system:serviceaccount:sibilla-system:sibilla-api 2>/dev/null)
	[ "$got" = "$want" ] || { note "can-i $* = $got, want $want"; return 1; }
}

check_permissions() {
	can_i yes create namespaces &&
		can_i yes delete namespaces &&
		can_i yes create rolebindings &&
		can_i yes bind clusterrole/sibilla-project &&
		can_i no get secrets -n sibilla-system &&
		can_i no list secrets -n sibilla-system &&
		can_i no get secrets -n kube-system &&
		can_i no get secrets -n supabase-operator &&
		can_i no get pods -n sibilla-system &&
		can_i no get projects.core.supabase.io -n sibilla-system &&
		can_i no create clusterroles &&
		can_i no delete nodes &&
		can_i no create deployments
}

# Bound in one namespace the account becomes able to read that namespace's
# secrets, and only there: the same flow the engine runs per project, done by
# the account itself to prove the bind permission really is enough.
check_rolebinding_flow() {
	local ns="smoke-rbac-$$" sa=system:serviceaccount:sibilla-system:sibilla-api
	# The label at creation time, the way the engine creates a project
	# namespace; the account cannot add labels to an existing namespace.
	if ! kubectl create -f - --as="$sa" <<EOF >/dev/null 2>&1
apiVersion: v1
kind: Namespace
metadata:
  name: $ns
  labels:
    sibilla.dev/project: "true"
EOF
	then
		note "cannot create namespace $ns"
		return 1
	fi
	if ! kubectl create rolebinding "$ns-engine" -n "$ns" --clusterrole=sibilla-project \
		--serviceaccount=sibilla-system:sibilla-api --as="$sa" >/dev/null 2>&1; then
		note "the account cannot create the RoleBinding in $ns"
		kubectl delete namespace "$ns" >/dev/null 2>&1
		return 1
	fi
	can_i yes get secrets -n "$ns" || { kubectl delete namespace "$ns" >/dev/null 2>&1; return 1; }
	can_i yes get pods -n "$ns" || { kubectl delete namespace "$ns" >/dev/null 2>&1; return 1; }
	can_i yes get projects.core.supabase.io -n "$ns" || { kubectl delete namespace "$ns" >/dev/null 2>&1; return 1; }
	can_i yes create singledatabases.core.supabase.io -n "$ns" || { kubectl delete namespace "$ns" >/dev/null 2>&1; return 1; }
	can_i no get secrets -n sibilla-system || { kubectl delete namespace "$ns" >/dev/null 2>&1; return 1; }
	kubectl delete namespace "$ns" >/dev/null 2>&1
}

# restart_and_wait deletes the pod(s) behind the selector and waits until the
# API answers /healthz again.
restart_and_wait() { # <label of pods to delete>
	kubectl delete pod -n sibilla-system -l "$1" >/dev/null 2>&1
	local _ code
	for _ in $(seq 90); do
		code=$(curl -s -o /dev/null -m 5 -w '%{http_code}' "$api_url/healthz" 2>/dev/null)
		[ "$code" = 200 ] && return 0
		sleep 2
	done
	note "the API did not come back in 3 minutes after deleting $1"
		return 1
}

token_never_logged() {
	local logs
	logs=$(kubectl logs -n sibilla-system deployment/sibilla-api --tail=-1 2>/dev/null)
	if grep -q "$token" <<<"$logs"; then
		note "the token appears in the API pod's logs"
		return 1
	fi
}

# The two escalations the admission policy closes; each step failed against
# the same environment with the policy removed. A namespace the account did
# not create is only ever touched with --dry-run=server.
check_no_self_binding() {
	local sa=system:serviceaccount:sibilla-system:sibilla-api
	local out
	if out=$(kubectl create rolebinding denied-self-bind -n sibilla-system \
		--clusterrole=sibilla-project --serviceaccount=sibilla-system:sibilla-api \
		--as="$sa" 2>&1); then
		note "the RoleBinding was created: $out"
		kubectl delete rolebinding denied-self-bind -n sibilla-system >/dev/null 2>&1
		return 1
	fi
	if ! grep -q "sibilla.dev/project" <<<"$out"; then
		note "the RoleBinding failed for the wrong reason: $out"
		return 1
	fi
}

check_no_foreign_namespace_delete() {
	local sa=system:serviceaccount:sibilla-system:sibilla-api
	local out
	if out=$(kubectl delete namespace supabase-operator --dry-run=server --as="$sa" 2>&1); then
		note "the dry-run deletion of supabase-operator went through: $out"
		return 1
	fi
	if ! grep -q "sibilla.dev/project" <<<"$out"; then
		note "the deletion failed for the wrong reason: $out"
		return 1
	fi
}

# restart_then_list: delete the pods behind the selector, wait for the API to
# answer, prove the same token still works.
restart_then_list() {
	restart_and_wait "$1" && list_organizations 1
}

token=
step "bootstrap a user and an organization" bootstrap
step "healthz answers ok" test "$(curl -s -m 10 "$api_url/healthz")" = ok
step "GET /v1/organizations with the token returns the bootstrapped organization" list_organizations 1
step "GET /v1/organizations without a token gets 401 with a JSON error" refused_without_token
step "the ServiceAccount has exactly the engine's permissions" check_permissions
step "the account cannot give itself the project role in sibilla-system" check_no_self_binding
step "the account cannot delete namespaces that are not projects" check_no_foreign_namespace_delete
step "the account binds sibilla-project in one new namespace and reads secrets only there" check_rolebinding_flow
step "the same token works after the API pod restarts" restart_then_list app=sibilla-api
step "the same token works after the database pod restarts" restart_then_list app=sibilla-db
step "the token never appears in the API's logs" token_never_logged

if [ "$failures" -eq 0 ]; then
	printf 'platform-smoke: all steps passed\n'
else
	printf 'platform-smoke: %d step(s) failed\n' "$failures"
fi
exit $((failures > 0))

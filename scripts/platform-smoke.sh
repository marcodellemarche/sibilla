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
# Every host is signed by the environment's local CA.
export CURL_CA_BUNDLE="$cache/ca.crt"

api_url="https://api.sibilla.localhost:18443"
email="smoke-$(date +%Y%m%d%H%M%S)@example.com"
org_slug="smoke-org"
org_name="Smoke Org"
token_file="$cache/platform-token"

failures=0
step_out=$(mktemp)
outsider_token_file=$(mktemp)
project_ref=
project_deleted=0
cleanup() {
	# A project left behind by a failed run is deleted through the API, so a
	# later run does not find a namespace in the way.
	if [ -n "$project_ref" ] && [ "$project_deleted" -eq 0 ]; then
		printf '   > cleaning up project %s\n' "$project_ref"
		curl -s -o /dev/null -m 10 -X DELETE -H "Authorization: Bearer $token" \
			"$api_url/v1/projects/$project_ref" 2>/dev/null
		for _ in $(seq 60); do
			kubectl get namespace "$project_ref" >/dev/null 2>&1 || break
			sleep 5
		done
	fi
	rm -f "$step_out" "$outsider_token_file"
}
trap cleanup EXIT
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

# A second user in a second organization: it must not see the smoke's project.
bootstrap_outsider() {
	make -C "$here" env-bootstrap EMAIL="outsider-$email" ORG_SLUG="smoke-outsider" \
		ORG_NAME="Smoke Outsider" >/dev/null 2>&1 ||
		{ note "make env-bootstrap failed for the outsider"; return 1; }
	cp "$token_file" "$outsider_token_file" || { note "cannot keep the outsider token"; return 1; }
}

# project_json <path> [token]: GET a project route and print the body, failing
# on any status but 200.
project_json() {
	local path=$1 who=${2:-$token} body code
	body=$(curl -s -m 30 -w '\n%{http_code}' -H "Authorization: Bearer $who" "$api_url$path")
	code=$(tail -n1 <<<"$body")
	body=$(sed '$d' <<<"$body")
	[ "$code" = 200 ] || { note "GET $path: expected 200, got $code: $body"; return 1; }
	printf '%s' "$body"
}

# create_project posts a project and keeps its ref for the steps after it.
create_project() {
	local body code
	body=$(curl -s -m 30 -w '\n%{http_code}' -X POST -H "Authorization: Bearer $token" \
		-H 'Content-Type: application/json' \
		-d "{\"name\":\"smoke project\",\"organization_slug\":\"$org_slug\"}" \
		"$api_url/v1/projects")
	code=$(tail -n1 <<<"$body")
	body=$(sed '$d' <<<"$body")
	[ "$code" = 201 ] || { note "POST /v1/projects: expected 201, got $code: $body"; return 1; }
	project_ref=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["ref"])' <<<"$body" 2>/dev/null) ||
		{ note "the create answer is not JSON: $body"; return 1; }
	[ "${#project_ref}" = 20 ] || { note "the ref $project_ref is not 20 characters"; return 1; }
	python3 - "$body" <<'EOF' || return 1
import json, sys
project = json.loads(sys.argv[1])
for field in ("id", "ref", "organization_id", "organization_slug", "name", "region", "created_at", "status"):
    assert project.get(field), f"the create answer has no {field}: {project}"
assert project["id"] == project["ref"], project
assert project["status"] == "COMING_UP", project
EOF
	note "created project $project_ref"
}

# wait_for_status polls GET /v1/projects/{ref} until it reports the status.
wait_for_status() { # <status> <seconds>
	local want=$1 seconds=$2 deadline=$((SECONDS + $2)) body status
	while [ "$SECONDS" -lt "$deadline" ]; do
		body=$(project_json "/v1/projects/$project_ref") || return 1
		status=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["status"])' <<<"$body" 2>/dev/null)
		[ "$status" = "$want" ] && return 0
		[ "$status" = "INIT_FAILED" ] && { note "the project failed: $body"; return 1; }
		sleep 5
	done
	note "the project was not $want after $seconds seconds (last status: ${status:-unknown})"
	return 1
}

# read_publishable_key reads api-keys?reveal=true and keeps the publishable key.
read_publishable_key() {
	local body
	body=$(project_json "/v1/projects/$project_ref/api-keys?reveal=true") || return 1
	publishable_key=$(python3 - "$body" <<'EOF'
import json, sys
keys = json.loads(sys.argv[1])
by_type = {(k["type"], k["name"]): k for k in keys}
for wanted in (("legacy", "anon"), ("legacy", "service_role"), ("publishable", "default"), ("secret", "default")):
    assert wanted in by_type, f"no {wanted} key in {keys}"
    assert by_type[wanted].get("api_key"), f"{wanted} has no value with reveal=true"
print(by_type[("publishable", "default")]["api_key"])
EOF
	) || { note "the api-keys answer is not what link expects: $body"; return 1; }
	[ -n "$publishable_key" ] || { note "no publishable key"; return 1; }
}

# The publishable key is the apikey a project's clients send.
project_answers() {
	local code
	code=$(curl -s -o /dev/null -m 20 -w '%{http_code}' \
		-H "apikey: $publishable_key" "https://$project_ref.sibilla.localhost:18443/auth/v1/health")
	[ "$code" = 200 ] || { note "auth/v1/health answered $code, want 200"; return 1; }
}

# The outsider is a member of another organization: the project is not found,
# never forbidden, so the ref does not leak.
outsider_gets_404() {
	local outsider path code body
	outsider=$(tr -d '\n' <"$outsider_token_file")
	for path in "/v1/projects/$project_ref" "/v1/projects/$project_ref/api-keys?reveal=true"; do
		body=$(curl -s -m 20 -w '\n%{http_code}' -H "Authorization: Bearer $outsider" "$api_url$path")
		code=$(tail -n1 <<<"$body")
		body=$(sed '$d' <<<"$body")
		[ "$code" = 404 ] || { note "GET $path as the outsider: expected 404, got $code: $body"; return 1; }
	done
}

# A login role is a database credential: another organization's token must not
# get one, and the answer must not leak that the ref exists.
outsider_cannot_mint_a_login_role() {
	local outsider body code
	outsider=$(tr -d '\n' <"$outsider_token_file")
	body=$(curl -s -m 30 -w '\n%{http_code}' -X POST -H "Authorization: Bearer $outsider" \
		-H 'Content-Type: application/json' -d '{"read_only":false}' \
		"$api_url/v1/projects/$project_ref/cli/login-role")
	code=$(tail -n1 <<<"$body")
	body=$(sed '$d' <<<"$body")
	[ "$code" = 404 ] || { note "POST cli/login-role as the outsider: expected 404, got $code: $body"; return 1; }
	if grep -q '"password"' <<<"$body"; then
		note "the refused mint still carries a password: $body"
		return 1
	fi
}

delete_project() {
	local body code
	body=$(curl -s -m 30 -w '\n%{http_code}' -X DELETE -H "Authorization: Bearer $token" \
		"$api_url/v1/projects/$project_ref")
	code=$(tail -n1 <<<"$body")
	body=$(sed '$d' <<<"$body")
	[ "$code" = 200 ] || { note "DELETE: expected 200, got $code: $body"; return 1; }
	python3 - "$body" "$project_ref" <<'EOF' || return 1
import json, sys
answer = json.loads(sys.argv[1])
assert answer.get("ref") == sys.argv[2], answer
assert answer.get("name"), answer
assert "id" in answer, answer
EOF
}

# The audit log has the whole lifecycle of the project, and the reconciler's
# changes carry the system actor.
audit_log_records_the_lifecycle() {
	local rows
	rows=$(kubectl exec -n sibilla-system sibilla-db-0 -- \
		psql -U sibilla -d sibilla -tAc \
		"select action || ' ' || details::text from audit_events where project_ref = '$project_ref' order by at" \
		2>&1) || { note "cannot read the audit log: $rows"; return 1; }
	grep -q "project.created" <<<"$rows" || { note "no project.created in: $rows"; return 1; }
	grep -q "project.deleted" <<<"$rows" || { note "no project.deleted in: $rows"; return 1; }
	grep -q 'project.status_changed.*"to": "healthy".*"actor": "system"' <<<"$rows" ||
		{ note "no system status change to healthy in: $rows"; return 1; }
}

# wait_project_gone waits for the project to answer 404 and its namespace to go.
wait_project_gone() {
	local deadline=$((SECONDS + 600)) code
	while [ "$SECONDS" -lt "$deadline" ]; do
		code=$(curl -s -o /dev/null -m 20 -w '%{http_code}' -H "Authorization: Bearer $token" \
			"$api_url/v1/projects/$project_ref")
		[ "$code" = 404 ] && break
		sleep 5
	done
	[ "$code" = 404 ] || { note "the project still answers $code after 10 minutes"; return 1; }
	if kubectl get namespace "$project_ref" >/dev/null 2>&1; then
		note "namespace $project_ref is still there"
		return 1
	fi
	project_deleted=1
}

# Restarting the API mid-install must not lose the project: the new pod resumes
# from the store. The namespace appears as soon as the engine starts, so waiting
# for it puts the restart inside the install, not before it.
restart_api_during_create() {
	local deadline=$((SECONDS + 180))
	while [ "$SECONDS" -lt "$deadline" ]; do
		kubectl get namespace "$project_ref" >/dev/null 2>&1 && break
		sleep 2
	done
	kubectl get namespace "$project_ref" >/dev/null 2>&1 || { note "the engine never created the namespace"; return 1; }
	note "namespace $project_ref exists, restarting the API"
	restart_and_wait app=sibilla-api || return 1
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
	# The Helm SDK applies the chart server-side, so it patches what it created.
	can_i yes patch secrets -n "$ns" || { kubectl delete namespace "$ns" >/dev/null 2>&1; return 1; }
	can_i yes patch ingresses -n "$ns" || { kubectl delete namespace "$ns" >/dev/null 2>&1; return 1; }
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
project_ref=
publishable_key=
step "bootstrap an outsider user in another organization" bootstrap_outsider
step "bootstrap a user and an organization" bootstrap
step "healthz answers ok" test "$(curl -s -m 10 "$api_url/healthz")" = ok
step "GET /v1/organizations with the token returns the bootstrapped organization" list_organizations 1
step "GET /v1/organizations without a token gets 401 with a JSON error" refused_without_token
step "the ServiceAccount has exactly the engine's permissions" check_permissions
step "the account cannot give itself the project role in sibilla-system" check_no_self_binding
step "the account cannot delete namespaces that are not projects" check_no_foreign_namespace_delete
step "the account binds sibilla-project in one new namespace and reads secrets only there" check_rolebinding_flow
step "POST /v1/projects creates a project that is COMING_UP" create_project
step "the API pod restarting during the install does not lose the project" restart_api_during_create
step "the project becomes ACTIVE_HEALTHY on its own" wait_for_status ACTIVE_HEALTHY 900
step "GET /v1/projects/{ref}/api-keys?reveal=true returns the four keys" read_publishable_key
step "the project answers /auth/v1/health with the publishable key" project_answers
step "a user of another organization gets 404 on the project and its keys" outsider_gets_404
step "a user of another organization cannot mint a login role" outsider_cannot_mint_a_login_role
step "DELETE /v1/projects/{ref} answers with the project" delete_project
step "the project is gone: 404 and no namespace" wait_project_gone
step "the audit log records the lifecycle, the reconciler's changes as the system" audit_log_records_the_lifecycle
step "the same token works after the API pod restarts" restart_then_list app=sibilla-api
step "the same token works after the database pod restarts" restart_then_list app=sibilla-db
step "the token never appears in the API's logs" token_never_logged

if [ "$failures" -eq 0 ]; then
	printf 'platform-smoke: all steps passed\n'
else
	printf 'platform-smoke: %d step(s) failed\n' "$failures"
fi
exit $((failures > 0))

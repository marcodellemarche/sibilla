#!/usr/bin/env bash
# Smoke test of a server the bundle installed: a project, its auth, a migration
# through the router with the pinned CLI, then the project goes away.
# shellcheck disable=SC2329 # the checks are named so step can run them
set -uo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
# shellcheck disable=SC1091
# the versions file is part of the repository
source "$here/deploy/versions.env"

vm_dir="$here/.cache/vm"
ssh_key="$vm_dir/id_ed25519"
known_hosts="$vm_dir/known_hosts"
ssh_port=2222
https_port=18443
domain=vm.sibilla.localhost
# The CA scripts/vm.sh signed the VM's certificate with: curl and the CLI
# trust it the way an operator's clients trust a real one.
export CURL_CA_BUNDLE="$vm_dir/ca.crt"
export NODE_EXTRA_CA_CERTS="$vm_dir/ca.crt"
vm_user=ubuntu

api_url="https://api.$domain:$https_port"
mail_api="https://mail.$domain:$https_port/api/v1"
cli_profile="$vm_dir/cli-profile.yaml"
cli="$here/e2e/node_modules/supabase/dist/supabase.js"

failures=0
token=
ref=
out=$(mktemp)
workdir=
trap 'rm -f "$out"; [ -n "$workdir" ] && rm -rf "$workdir"' EXIT

note() { printf '   > %s\n' "$*" ; }

step() { # name command...
	local name=$1
	shift
	if "$@" >"$out" 2>&1; then
		printf 'PASS %s\n' "$name"
		return 0
	fi
	printf 'FAIL %s\n' "$name"
	sed 's/^/   > /' "$out"
	failures=$((failures + 1))
	return 1
}

vm_ssh() {
	ssh -i "$ssh_key" -o "UserKnownHostsFile=$known_hosts" -o StrictHostKeyChecking=accept-new \
		-o LogLevel=ERROR -o ConnectTimeout=10 -o BatchMode=yes -p "$ssh_port" "$vm_user@127.0.0.1" "$@"
}

# api <method> <path> [curl args...]: the body on stdout, non-zero on a non-2xx.
api() {
	local method=$1 path=$2 status
	shift 2
	local response
	response=$(curl -sS -m 60 -w '\n%{http_code}' -X "$method" -H "Authorization: Bearer $token" "$@" "$api_url$path")
	status=$(tail -n1 <<<"$response")
	sed '$d' <<<"$response"
	[ "${status:0:1}" = 2 ]
}

json_value() { python3 -c 'import json,sys; print(json.load(sys.stdin)[sys.argv[1]])' "$1"; }

read_token() {
	token=$(vm_ssh 'sudo cat /var/lib/sibilla/admin-token' 2>/dev/null)
	[ -n "$token" ]
}

create_project() {
	local name=smoke org created
	org=$(api GET /v1/organizations | python3 -c 'import json,sys; print(json.load(sys.stdin)[0]["id"])') || return 1
	created=$(api POST /v1/projects -H 'Content-Type: application/json' \
		-d "{\"name\":\"$name\",\"organization_slug\":\"$org\"}") || return 1
	ref=$(json_value ref <<<"$created") || return 1
	[ "${#ref}" = 20 ] || { printf 'the ref %s is not 20 letters\n' "$ref"; return 1; }
	note "project $name, ref $ref"
}

wait_healthy() {
	local deadline=$((SECONDS + 900)) status
	while :; do
		status=$(api GET "/v1/projects/$ref" | json_value status) || return 1
		case "$status" in
		ACTIVE_HEALTHY) note "project $status"; return 0 ;;
		INIT_FAILED) printf 'the project failed to install\n'; return 1 ;;
		esac
		[ "$SECONDS" -lt "$deadline" ] || { printf 'the project was %s after 15 minutes\n' "$status"; return 1; }
		sleep 5
	done
}

read_key() {
	local keys
	keys=$(api GET "/v1/projects/$ref/api-keys?reveal=true") || return 1
	publishable=$(python3 -c 'import json,sys; print(next(k["api_key"] for k in json.load(sys.stdin) if k["type"]=="publishable"))' <<<"$keys") || return 1
	[ -n "$publishable" ]
}

mailpit_answers() {
	local code
	code=$(curl -s -o /dev/null -m 30 -w '%{http_code}' "$mail_api/messages")
	[ "$code" = 200 ] || { printf 'Mailpit answered %s\n' "$code"; return 1; }
}

auth_health() {
	local code
	code=$(curl -s -o /dev/null -m 30 -w '%{http_code}' \
		-H "apikey: $publishable" "https://$ref.$domain:$https_port/auth/v1/health")
	[ "$code" = 200 ] || { printf 'auth health answered %s\n' "$code"; return 1; }
}

# push_migration runs the pinned CLI against the profile of this domain: link
# then db push --remote with no database password, so the CLI mints a login
# role and the push goes through the router.
push_migration() {
	mkdir -p "$vm_dir"
	cat >"$cli_profile" <<EOF
name: sibilla-vm
api_url: $api_url
dashboard_url: https://console.$domain:$https_port
project_host: $domain
EOF
	workdir=$(mktemp -d) || return 1
	cp -r "$here/e2e/supabase" "$workdir/supabase" || return 1
	local env_args=(SUPABASE_ACCESS_TOKEN="$token" SUPABASE_PROFILE=sibilla-vm
		SUPABASE_TELEMETRY_DISABLED=1 DO_NOT_TRACK=1 SUPABASE_NO_UPDATE_NOTIFIER=1)
	env -u SUPABASE_DB_PASSWORD "${env_args[@]}" node "$cli" link --project-ref "$ref" \
		--agent yes --profile "$cli_profile" --workdir "$workdir" >"$out" 2>&1 || {
		sed 's/^/   > /' "$out"
		printf 'link failed\n'
		return 1
	}
	env -u SUPABASE_DB_PASSWORD "${env_args[@]}" node "$cli" db push --remote --yes \
		--agent yes --profile "$cli_profile" --workdir "$workdir" >"$out" 2>&1 || {
		sed 's/^/   > /' "$out"
		printf 'db push failed\n'
		return 1
	}
	grep -q '"upToDate":false' "$out" || {
		sed 's/^/   > /' "$out"
		printf 'db push applied nothing\n'
		return 1
	}
	note "the migration reached the project through the router"
}

delete_project() {
	api DELETE "/v1/projects/$ref" >/dev/null || return 1
	local deadline=$((SECONDS + 600))
	while api GET "/v1/projects/$ref" >/dev/null 2>&1; do
		[ "$SECONDS" -lt "$deadline" ] || { printf 'the project still answers after 10 minutes\n'; return 1; }
		sleep 5
	done
}

# The checks run in order and each one needs the one before it.
step 'the install recorded a token' read_token || exit 1
step 'a project is created through the API' create_project || exit 1
step 'the project becomes ACTIVE_HEALTHY' wait_healthy || exit 1
step 'the publishable key is readable' read_key || exit 1
step 'Mailpit answers at mail.<domain>' mailpit_answers
step 'the project auth answers health with the publishable key' auth_health
step 'the CLI links the project and pushes a migration through the router' push_migration
step 'the project is deleted through the API' delete_project

[ "$failures" -eq 0 ] && printf 'vm smoke: all steps passed\n'
exit "$failures"

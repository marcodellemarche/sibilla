#!/usr/bin/env bash
# Smoke test of the local environment: against a running `make env-up`, it
# creates a project and exercises a full magic-link login through Mailpit.
set -uo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)

# Every host is signed by the environment's local CA.
export CURL_CA_BUNDLE="$here/.cache/local-env/ca.crt"

project="smoke"
url="https://$project.sibilla.localhost:18443"
# The project's ref, read from env-project-create's output: the platform
# generates it, and every later step addresses the project through it.
ref=
mail_api="https://mail.sibilla.localhost:18443/api/v1"
# Unique per run: a leftover mail from an earlier smoke must never be
# read as this run's magic link.
address="smoke-$(date +%Y%m%d%H%M%S)-$$@example.com"

failures=0
key=
magic_link=
step_out=$(mktemp)
trap 'rm -f "$step_out"' EXIT
note() { printf '   > %s\n' "$*"; }

cleanup() {
	if [ -n "$ref" ]; then
		make -C "$here" env-project-delete NAME="$ref" >/dev/null 2>&1 || true
	else
		make -C "$here" env-project-delete NAME="$project" >/dev/null 2>&1 || true
	fi
}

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

create_project() {
	local out
	out=$(make -C "$here" env-project-create NAME="$project" 2>&1) || { printf '%s\n' "$out"; return 1; }
	ref=$(awk -F': ' '/^  ref:/{print $2}' <<<"$out")
	key=$(awk -F': ' '/^  publishable key:/{print $2}' <<<"$out")
	if [ -z "$ref" ] || [ -z "$key" ]; then
		printf '%s\n' "$out"
		return 1
	fi
	url="https://$ref.sibilla.localhost:18443"
	note "ref: $ref"
	note "publishable key: $key"
}

check_health() {
	[ -n "$key" ] || return 1
	local code
	code=$(curl -s -o /dev/null -m 10 -w '%{http_code}' -H "apikey: $key" "$url/auth/v1/health")
	[ "$code" = 200 ] || { note "health returned $code"; return 1; }
}

request_magic_link() {
	[ -n "$key" ] || return 1
	local code
	code=$(curl -s -o /dev/null -m 10 -w '%{http_code}' -X POST -H "apikey: $key" \
		-H 'Content-Type: application/json' \
		-d "{\"email\":\"$address\",\"create_user\":true}" "$url/auth/v1/otp")
	[ "$code" = 200 ] || { note "otp returned $code"; return 1; }
}

find_link() {
	local id _
	for _ in $(seq 20); do
		id=$(curl -s -m 10 "$mail_api/messages" |
			jq -r --arg to "$address" '[.messages[] | select((.To // []) | length > 0) | select(.To[0].Address == $to) | .ID] | first // empty' 2>/dev/null)
		[ -n "$id" ] && break
		sleep 1
	done
	[ -n "$id" ] || { note "no mail to $address in Mailpit"; return 1; }
	magic_link=$(curl -s -m 10 "$mail_api/message/$id" |
		jq -r '(.HTML // "") | [capture("(?i)href=\"(?<u>[^\"]+)\""; "g")] | .[0].u | gsub("&amp;"; "&")' 2>/dev/null) || magic_link=
	if [ -z "$magic_link" ]; then
		note "mail $id found but no link in it"
		return 1
	fi
	note "magic link: $magic_link"
}

follow_link() {
	[ -n "$magic_link" ] || return 1
	local redirect
	redirect=$(curl -s -m 20 -o /dev/null -w '%{redirect_url}' "$magic_link")
	[ -n "$redirect" ] || { note "no redirect from the magic-link URL"; return 1; }
	case "$redirect" in
	*access_token*) note "redirect: ${redirect%%\?*}? ... (carries access_token)" ; return 0 ;;
	*) note "redirect without access_token: $redirect"; return 1 ;;
	esac
}

command -v jq >/dev/null || { printf 'FAIL prerequisites: jq is not installed\n' >&2; exit 1; }
[ -f "$here/.cache/local-env/kubeconfig" ] || { printf 'FAIL prerequisites: no environment found, run: make env-up\n' >&2; exit 1; }

trap cleanup EXIT
step "create the project smoke" create_project
step "auth health with the publishable key" check_health
step "request a magic link for a new address" request_magic_link
step "find the mail in Mailpit by recipient" find_link
step "follow the link and its redirect carries an access_token" follow_link
trap - EXIT

cleanup
if [ "$failures" -ne 0 ]; then
	printf 'smoke: %d step(s) failed, project deleted anyway\n' "$failures"
	exit 1
fi
printf 'smoke: every step passed, project deleted\n'
rm -f "$step_out"

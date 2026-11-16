#!/usr/bin/env bash
# Verifies that the pinned official CLI talks to the stub Management API and
# nothing else. Prints one PASS/FAIL line per criterion, exits non-zero when any
# criterion failed.
set -u -o pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
cli_version="3.2.0"
# 18321 rather than the upstream local stack's 54321, which collides with `supabase start`.
port=18321
token="sbp_$(printf 'a%.0s' $(seq 40))"
wrong_token="sbp_$(printf 'b%.0s' $(seq 40))"
profile="$here/profile.yaml"

tmp=$(mktemp -d)
stub_pid=
failures=0

cleanup() {
	if [ -n "$stub_pid" ] && kill -0 "$stub_pid" 2>/dev/null; then
		kill "$stub_pid" 2>/dev/null
		wait "$stub_pid" 2>/dev/null
	fi
	rm -rf "$tmp"
}
trap cleanup EXIT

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

# Prints the stub's request log, for a failing criterion to quote.
show_log() {
	printf -- '--- stub log ---\n'
	cat "$tmp/stub.log"
	printf -- '----------------\n'
}

# Runs the CLI in a fresh working directory with a throwaway HOME.
# $1: directory name, rest: CLI arguments.
run_cli() {
	local dir="$tmp/$1"
	shift
	mkdir -p "$dir"
	local trace=()
	if [ -n "${CLI_STRACE_OUT:-}" ]; then
		trace=(strace -f -e trace=connect -o "$CLI_STRACE_OUT")
	fi
	(
		cd "$dir" &&
			env -u SUPABASE_PROFILE \
				HOME="$tmp/home" \
				SUPABASE_ACCESS_TOKEN="${CLI_TOKEN:-$token}" \
				SUPABASE_TELEMETRY_DISABLED=1 \
				DO_NOT_TRACK=1 \
				SUPABASE_NO_UPDATE_NOTIFIER=1 \
				${CLI_PROXY_ENV:-} \
				${trace[@]+"${trace[@]}"} \
				node "$tmp/cli/node_modules/supabase/dist/supabase.js" --profile "$profile" "$@"
	)
}

# Build the stub.
if ! (cd "$here/stub" && go build -o "$tmp/stub" .); then
	fail "setup" "stub does not build"
	exit 1
fi

mkdir -p "$tmp/home" "$tmp/cli"
# Keeping the npm cache makes reruns take seconds instead of re-downloading the CLI.
npm_cache="${SIBILLA_CLI_NPM_CACHE:-$here/.npm-cache}"
mkdir -p "$npm_cache"

# Install the pinned CLI once: `npx -y` re-resolves through npm on every run,
# which stalls for a minute per call when the proxy points at a closed port.
if ! (cd "$tmp/cli" && NPM_CONFIG_CACHE="$npm_cache" npm install --silent --no-fund --no-audit \
	--no-save "supabase@$cli_version" >"$tmp/npm-install.log" 2>&1); then
	fail "setup" "npm could not install supabase@$cli_version: $(tail -5 "$tmp/npm-install.log")"
	exit 1
fi
cli="$tmp/cli/node_modules/supabase/dist/supabase.js"
if [ ! -f "$cli" ]; then
	fail "setup" "supabase@$cli_version installed without dist/supabase.js"
	exit 1
fi
cli_version_run=$(node "$cli" --version 2>&1)
echo "CLI: supabase@$cli_version_run"
if [ "$cli_version_run" != "$cli_version" ]; then
	fail "setup" "npm installed version $cli_version_run, expected $cli_version"
	exit 1
fi

"$tmp/stub" -addr "127.0.0.1:$port" -token "$token" >"$tmp/stub.log" 2>"$tmp/stub.err" &
stub_pid=$!

# Wait for the readiness line the stub prints after binding.
for _ in $(seq 50); do
	grep -q "listening on" "$tmp/stub.err" 2>/dev/null && break
	sleep 0.1
done
if ! grep -q "listening on" "$tmp/stub.err" 2>/dev/null; then
	if grep -q "address already in use" "$tmp/stub.err" 2>/dev/null; then
		fail "setup" "port 127.0.0.1:$port is busy, stop whatever holds it and rerun"
	else
		fail "setup" "stub never listened on 127.0.0.1:$port ($(cat "$tmp/stub.err"))"
	fi
	exit 1
fi

# A. projects list against the stub.
out=$(run_cli list projects list 2>"$tmp/list.err")
status=$?
if [ "$status" -ne 0 ]; then
	fail "A" "projects list exited $status: $(cat "$tmp/list.err")"
	show_log
elif ! grep -q "sibillafirstprojecta" <<<"$out" || ! grep -q "sibillasecondproject" <<<"$out"; then
	fail "A" "output is missing one of the fake project refs"
	printf '%s\n' "$out"
else
	pass "A" "projects list exited 0 and listed both fake project refs"
fi

# B. link against the stub; a failure on a real-project step still satisfies it.
link_out=$(run_cli link link --project-ref sibillafirstprojecta 2>"$tmp/link.err")
link_status=$?
if [ "$link_status" -eq 0 ]; then
	pass "B" "link exited 0"
elif grep -qE "https://sibillafirstprojecta|db\.|connect|probe|dial tcp|ECONNREFUSED" "$tmp/link.err"; then
	pass "B" "link exited $link_status on a step that needs a real project: $(cat "$tmp/link.err")"
else
	fail "B" "link exited $link_status: $(cat "$tmp/link.err")"
fi

# C. A wrong token must be rejected by the stub with 401.
CLI_TOKEN="$wrong_token" run_cli wrong projects list >"$tmp/wrong.out" 2>"$tmp/wrong.err"
wrong_status=$?
if [ "$wrong_status" -eq 0 ]; then
	fail "C" "projects list with a wrong token exited 0"
elif ! grep -q "GET /v1/projects 401" "$tmp/stub.log"; then
	fail "C" "projects list failed but the stub logged no 401"
	show_log
else
	pass "C" "projects list with a wrong token exited $wrong_status and the stub logged a 401"
fi

# D. Every route the CLI used must be one the stub knows.
if grep -q UNHANDLED "$tmp/stub.log"; then
	fail "D" "stub logged unhandled routes: $(grep UNHANDLED "$tmp/stub.log" | tr '\n' ';')"
	show_log
else
	pass "D" "stub logged no UNHANDLED route"
fi

# E. Same behaviour with the proxy pointed at a closed port. The stub log is counted
# around these runs, because criterion A already logged a 200 for the same route.
proxy_env="HTTPS_PROXY=http://127.0.0.1:9 HTTP_PROXY=http://127.0.0.1:9 NO_PROXY=localhost,127.0.0.1,.sibilla.localhost"
before=$(grep -c "GET /v1/projects 200" "$tmp/stub.log")
CLI_PROXY_ENV="$proxy_env" out_proxy=$(run_cli list-proxy projects list 2>"$tmp/list-proxy.err")
status_proxy=$?
after_list=$(grep -c "GET /v1/projects 200" "$tmp/stub.log")
before_link=$(grep -c "GET /v1/projects/sibillafirstprojecta 200" "$tmp/stub.log")
CLI_PROXY_ENV="$proxy_env" link_out_proxy=$(run_cli link-proxy link --project-ref sibillafirstprojecta 2>"$tmp/link-proxy.err")
link_status_proxy=$?
after_link=$(grep -c "GET /v1/projects/sibillafirstprojecta 200" "$tmp/stub.log")
if [ "$status_proxy" -ne "$status" ] || [ "$link_status_proxy" -ne "$link_status" ]; then
	fail "E" "exit codes differ with the proxy at a closed port (list $status_proxy vs $status, link $link_status_proxy vs $link_status)"
elif [ "$out_proxy" != "$out" ] || [ "$link_out_proxy" != "$link_out" ]; then
	fail "E" "output differs with the proxy at a closed port"
elif [ "$after_list" -le "$before" ]; then
	fail "E" "the proxy list run did not reach the stub"
elif [ "$after_link" -le "$before_link" ]; then
	fail "E" "the proxy link run did not reach the stub"
else
	pass "E" "both commands behave the same with HTTPS_PROXY/HTTP_PROXY at a closed port"
fi

# H. With the proxy closed, every connect() must stay on 127.0.0.1. strace is not
# required by the brief, so its absence is a skip rather than a failure.
if ! command -v strace >/dev/null; then
	skip "H" "strace not installed, outbound connections not observed"
else
	CLI_STRACE_OUT="$tmp/connect-list.txt" CLI_PROXY_ENV="$proxy_env" \
		run_cli trace-list projects list >/dev/null 2>&1
	CLI_STRACE_OUT="$tmp/connect-link.txt" CLI_PROXY_ENV="$proxy_env" \
		run_cli trace-link link --project-ref sibillafirstprojecta >/dev/null 2>&1
	outside=$(cat "$tmp/connect-list.txt" "$tmp/connect-link.txt" 2>/dev/null |
		grep -o 'sin_addr=inet_addr("[^"]*")' | grep -v '127\.0\.0\.1' | sort -u)
	outside6=$(cat "$tmp/connect-list.txt" "$tmp/connect-link.txt" 2>/dev/null |
		grep 'AF_INET6' | grep -v 'inet_pton(AF_INET6, "::1"' | head -3)
	if [ ! -s "$tmp/connect-list.txt" ] || [ ! -s "$tmp/connect-link.txt" ]; then
		fail "H" "strace recorded no connect() for one of the commands"
	elif [ -n "$outside" ] || [ -n "$outside6" ]; then
		fail "H" "the CLI connected outside loopback: $outside $outside6"
	else
		pass "H" "with the proxy closed, every connect() stayed on 127.0.0.1"
	fi
fi

# Formatting and vet, from the brief's acceptance criteria.
if [ -z "$(gofmt -l "$here")" ]; then
	pass "F" "gofmt reports no files"
else
	fail "F" "gofmt wants to reformat: $(gofmt -l "$here" | tr '\n' ' ')"
fi
if (cd "$here/stub" && go vet ./...); then
	pass "G" "go vet passes in stub/"
else
	fail "G" "go vet failed in stub/"
fi

echo
if [ "$failures" -ne 0 ]; then
	echo "$failures criterion(s) failed"
	exit 1
fi
echo "all criteria passed"

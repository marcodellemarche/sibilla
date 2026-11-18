#!/usr/bin/env bash
# Spike 3: the stock Studio of each project, opened from the console, already signed in.
# SIBILLA_SPIKE_KEEP=1 keeps the cluster and the console for a look around.
set -u -o pipefail

# shellcheck source=../engine/lib.sh
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/../engine/lib.sh"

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
)
playwright_version="1.65.1"
# The console and the Studio hosts are all under sibilla.localhost, so one
# session cookie serves both. *.localhost resolves to 127.0.0.1 and ::1 here.
console_port=18080
console_host="console.sibilla.localhost:$console_port"
console_addr="127.0.0.1:$console_port"
console_addr6="[::1]:$console_port"
console_url="http://$console_host"
ns_a="sibilla-a"
ns_b="sibilla-b"
port_a=18001
port_b=18002
ready_budget=900
# Marker tables, one per project, named after it.
table_a="spike_marker_${ns_a//-/_}"
table_b="spike_marker_${ns_b//-/_}"
markers="{\"$ns_a\":\"$table_a\",\"$ns_b\":\"$table_b\"}"

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/sibilla-studio-spike.XXXXXX")
# SIBILLA_SPIKE_LOG=<file> keeps the browser and console logs after the run.
keep_logs=${SIBILLA_SPIKE_LOG:-}
console_bin="$work/console"
console_log="$work/console.log"
console_pid=
path_verdict=""

# lib.sh runs this from its own EXIT trap, so the console and the work directory go
# away together with the cluster, also when a check fails.
extra_cleanup=remove_work
remove_work() {
	stop_console
	if [ -n "$keep_logs" ]; then
		mkdir -p "$(dirname "$keep_logs")"
		cat "$work"/*.log >"$keep_logs" 2>/dev/null
		cp "$work"/*.json "$(dirname "$keep_logs")/" 2>/dev/null
		note "logs kept in $keep_logs"
	fi
	rm -rf "$work"
}
mkdir -p "$work"

stop_console() {
	if [ -n "$console_pid" ]; then
		kill "$console_pid" 2>/dev/null
		wait "$console_pid" 2>/dev/null
		console_pid=
	fi
	pkill -f "$console_bin" 2>/dev/null
}

# --- tooling ---------------------------------------------------------------------

for tool in docker kubectl helm go node npm curl; do
	command -v "$tool" >/dev/null || die "$tool is not installed"
done
note "go $(go version | awk '{print $3}'), node $(node --version), helm $(helm version --short 2>/dev/null), Playwright $playwright_version"

# The console is stdlib only, so it builds offline.
(cd "$here/console" && go build -o "$console_bin" .) || die "cannot build the console"

note "installing Playwright $playwright_version and its Chromium into $here"
export PLAYWRIGHT_BROWSERS_PATH="$here/.playwright"
export npm_config_cache="$here/.npm-cache"
if [ ! -d "$here/node_modules/playwright" ]; then
	(cd "$here" && timeout 900 npm install --no-audit --no-fund --loglevel=error) ||
		die "cannot install Playwright from npm"
fi
if [ -z "$(ls -A "$PLAYWRIGHT_BROWSERS_PATH" 2>/dev/null)" ]; then
	(cd "$here" && timeout 1800 npx --no-install playwright install chromium) ||
		die "cannot download the Chromium build Playwright needs"
fi

download_k3d
pull_images "${preload_images[@]}"

# --- cluster and two projects ----------------------------------------------------

inotify_at_start=$(cat "$inotify_limit")
create_cluster
import_images "${preload_images[@]}"
install_operator "$chart_version"
operator_ready_at=$SECONDS

for ns in $ns_a $ns_b; do
	note "installing supabase-project $chart_version as release $ns in namespace $ns"
	timeout 300 helm install "$ns" supabase-project --repo "$chart_repo" --version "$chart_version" \
		--namespace "$ns" --create-namespace -f "$here/../engine/values-project.yaml" >/dev/null ||
		die "project chart did not install in $ns"
done

note "waiting up to $((ready_budget / 60)) min for both projects"
ready=0
while [ $((SECONDS - operator_ready_at)) -lt $ready_budget ]; do
	if [ "$(project_ready $ns_a)" = True ] && [ "$(project_ready $ns_b)" = True ] &&
		pods_ready $ns_a && pods_ready $ns_b; then
		ready=1
		break
	fi
	sleep 10
done
[ $ready = 1 ] || die "the projects were not ready after $((SECONDS - operator_ready_at))s"
note "both projects ready $((SECONDS - operator_ready_at))s after the operator"

# The marker tables go in after the first ready, like the engine spike does it.
for ns in $ns_a $ns_b; do
	sed -e "s/\${ns}/$ns/g" -e "s/\${ns_underscore}/${ns//-/_}/g" "$here/migration.yaml" |
		kubectl apply -f - >/dev/null || die "cannot apply the marker migration in $ns"
done
for ns in $ns_a $ns_b; do
	mig="$ns-studio-marker"
	for _ in $(seq 120); do
		[ "$(kubectl get migration -n "$ns" "$mig" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null)" = True ] && break
		sleep 5
	done
	[ "$(kubectl get migration -n "$ns" "$mig" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null)" = True ] ||
		die "marker migration $mig never became Ready"
done
note "marker tables applied: $ns_a.$table_a, $ns_b.$table_b"

# --- port-forwards, one per project ----------------------------------------------

# kubectl port-forward listens on both loopback families by itself, and which one
# wins is not ours to guess, so it is asked for 127.0.0.1 explicitly and the
# readiness probe uses the same address the console will dial.
forward_envoy_v4() { # namespace local_port
	kubectl port-forward --address 127.0.0.1 -n "$1" "svc/$(fullname "$1")-envoy" "$2:8000" >/dev/null 2>&1 &
	forward_pids+=($!)
	local _
	for _ in $(seq 30); do
		[ "$(http_code "$2" /)" != 000 ] && return 0
		sleep 1
	done
	return 1
}

forward_envoy_v4 $ns_a $port_a || die "cannot port-forward to the Envoy of $ns_a"
forward_envoy_v4 $ns_b $port_b || die "cannot port-forward to the Envoy of $ns_b"
note "port-forwards: $ns_a on 127.0.0.1:$port_a, $ns_b on 127.0.0.1:$port_b"

# --- the console ----------------------------------------------------------------

# The basic auth credentials come from each project's envoy-auth secret. They are
# written to a file the console reads and nothing else does, and the browser check
# uses them only to prove they never reach a page.
config="$work/console.json"
{
	printf '{"projects":['
	printf '{"ref":"%s","upstream":"http://127.0.0.1:%s","username":"%s","password":"%s","studio_host":"studio-%s.sibilla.localhost","prefix":"/projects/%s/studio"},' \
		"$ns_a" "$port_a" "$(secret_value $ns_a "$(fullname $ns_a)-envoy-auth" username)" \
		"$(secret_value $ns_a "$(fullname $ns_a)-envoy-auth" password)" "$ns_a" "$ns_a"
	printf '{"ref":"%s","upstream":"http://127.0.0.1:%s","username":"%s","password":"%s","studio_host":"studio-%s.sibilla.localhost","prefix":"/projects/%s/studio"}' \
		"$ns_b" "$port_b" "$(secret_value $ns_b "$(fullname $ns_b)-envoy-auth" username)" \
		"$(secret_value $ns_b "$(fullname $ns_b)-envoy-auth" password)" "$ns_b" "$ns_b"
	printf '],"users":['
	printf '{"name":"alice","password":"alice-spike","sees":["%s"]},' "$ns_a"
	printf '{"name":"bob","password":"bob-spike","sees":["%s","%s"]}' "$ns_a" "$ns_b"
	printf ']}'
} >"$config"
chmod 600 "$config"

# What browser.mjs needs to prove the credentials never reach a page: the two
# basic auth passwords and the console logins.
secrets="$work/secrets.json"
printf '{"passwords":["%s","%s"],"login":{"alice":"alice-spike","bob":"bob-spike"}}' \
	"$(secret_value $ns_a "$(fullname $ns_a)-envoy-auth" password)" \
	"$(secret_value $ns_b "$(fullname $ns_b)-envoy-auth" password)" >"$secrets"
chmod 600 "$secrets"

# A console left over from an earlier run would answer for this one, so the port
# has to be free before we start.
if curl -fsS -o /dev/null -m 2 "$console_url/login" 2>/dev/null; then
	die "something already answers on $console_url, stop it first"
fi

"$console_bin" -addr "$console_addr" -addr6 "$console_addr6" -cookie-domain sibilla.localhost -projects "$config" >"$console_log" 2>&1 &
console_pid=$!
for _ in $(seq 60); do
	curl -fsS -o /dev/null -m 2 "$console_url/login" && break
	sleep 1
done
curl -fsS -o /dev/null -m 2 "$console_url/login" || die "the console did not start: $(tail -5 "$console_log")"
note "console on $console_url"

# --- the browser, as bob and as alice -------------------------------------------

projects_arg="$ns_a=studio-$ns_a.sibilla.localhost:$console_port,$ns_b=studio-$ns_b.sibilla.localhost:$console_port"

# Playwright's Chromium is a downloaded, dynamically linked build; on a machine
# where LD_LIBRARY_PATH points at another libc (nix here) it dies with a symbol
# lookup error in librt. It needs nothing from that path, so the browser runs
# without it. Everything else in the environment is kept.
browser_env() {
	env -u LD_LIBRARY_PATH PLAYWRIGHT_BROWSERS_PATH="$PLAYWRIGHT_BROWSERS_PATH" "$@"
}

run_browser() { # user mode log
	local log=$3
	(cd "$here" && browser_env timeout 1200 node browser.mjs \
		--user "$1" --mode "$2" --projects "$projects_arg" --tables "$markers" \
		--sees "$(sees_of "$1")" --secrets "$secrets") 2>&1 | tee -a "$log"
	return "${PIPESTATUS[0]}"
}

sees_of() { # user
	case "$1" in
	alice) printf '%s' "$ns_a" ;;
	*) printf '%s,%s' "$ns_a" "$ns_b" ;;
	esac
}

# Prints the FAIL lines of one browser run, without the user and mode prefix.
browser_failures() { # log
	grep '^FAIL ' "$1" | sed 's/^FAIL \[[^]]*\] //' | paste -sd';' - | sed 's/;/; /g'
}

# Criterion A: bob sees both projects and both Studios work for him.
a_log="$work/browser-bob.log"
a_ok=0
if run_browser bob host "$a_log"; then a_ok=1; fi
if [ $a_ok = 1 ]; then
	pass "A bob" "both Studios open from the console with no basic auth prompt, each table editor lists only its own marker table, and the SQL editor of each returns 42 for select 6 * 7"
else
	fail "A bob" "$(browser_failures "$a_log")"
fi

# Criterion B: alice sees project A only, and every path on project B's Studio host refuses her.
b_log="$work/browser-alice.log"
b_ok=0
if run_browser alice host "$b_log"; then b_ok=1; fi

cookie=$(curl -s -o /dev/null -D - -X POST -d 'user=alice&pass=alice-spike' "$console_url/login" |
	awk 'tolower($1) == "set-cookie:" {print $2}' | cut -d';' -f1)
refusals=()
for path in / /project/default /api/platform/profile /api/platform/projects/default/database/tables /rest/v1/spike_marker_sibilla_b; do
	code=$(curl -s -o /dev/null -m 10 -w '%{http_code}' -H "Cookie: $cookie" "http://studio-$ns_b.sibilla.localhost:$console_port$path")
	refusals+=("$path=$code")
done
without_cookie=$(curl -s -o /dev/null -m 10 -w '%{http_code}' "http://studio-$ns_a.sibilla.localhost:$console_port/")
note "alice's cookie on $ns_b's Studio host: ${refusals[*]}; $ns_a's host with no cookie: $without_cookie"
if printf '%s\n' "${refusals[@]}" | grep -qv '=403$'; then
	fail "B alice" "the console proxy let alice through to $ns_b on: $(printf '%s\n' "${refusals[@]}" | grep -v '=403$' | tr '\n' ' ')"
elif [ "$without_cookie" != 403 ]; then
	fail "B alice" "$ns_a's Studio host answered $without_cookie with no session, want 403"
elif [ $b_ok = 1 ]; then
	pass "B alice" "project A's Studio works as for bob (own marker table, select 6 * 7 gives 42), $ns_b is not in her project list, and every request to $ns_b's Studio host gets 403 from the console proxy, including Studio API paths (${refusals[*]})"
else
	fail "B alice" "$(browser_failures "$b_log")"
fi

# Criterion C is inside browser.mjs, which fails if a credential reached a page or
# the browser left the console and the Studio hosts. Repeat the tally here so the
# criterion has its own line.
# Criterion C is checked inside every browser run; this line gathers all of them.
c_log="$work/browser-c.log"
cat "$a_log" "$b_log" >"$c_log"
stray_hosts=$(grep 'all hosts contacted' "$c_log" | sed 's/.*: //' | tr ',' '\n' | tr -d ' ' |
	grep -v -e '^$' -e "^$console_host$" -e "^studio-sibilla-a.sibilla.localhost:$console_port$" -e "^studio-sibilla-b.sibilla.localhost:$console_port$")
if grep -q '^FAIL .*no basic auth credential' "$c_log" || grep -q '^FAIL .*browser stayed on' "$c_log"; then
	fail "C no leak" "$(grep '^FAIL .*no basic auth credential\|^FAIL .*browser stayed on' "$c_log" | sed 's/^FAIL \[[^]]*\] //' | tr '\n' ' ')"
elif [ -n "$stray_hosts" ]; then
	fail "C no leak" "the browser also contacted: $(echo $stray_hosts)"
else
	pass "C no leak" "no response that reached the browser carried the basic auth credentials or a WWW-Authenticate header, and every request went to the console or a Studio host"
fi

# --- question 2: the same Studio under a path of the console host ----------------

path_log="$work/browser-path.log"
path_ok=0
if run_browser bob path "$path_log"; then path_ok=1; fi
grep -e '^PASS' -e '^FAIL' "$path_log" | sed 's/^/   /'
if [ $path_ok = 1 ]; then
	path_verdict="works"
	pass "D path prefix" "the path-prefix variant works with the same checks as A: $console_url/projects/<ref>/studio/"
else
	path_verdict="fails"
	pass "D path prefix" "the path-prefix variant fails, which is a valid result (FINDINGS.md says what breaks): $(browser_failures "$path_log")"
	note "first failing check: $(grep '^FAIL ' "$path_log" | head -1)"
fi

# --- E: cleanup ------------------------------------------------------------------

stop_console
stop_forwards
if [ "${SIBILLA_SPIKE_KEEP:-0}" = 1 ]; then
	skip "E cleanup" "SIBILLA_SPIKE_KEEP=1, cluster and console kept (KUBECONFIG=$KUBECONFIG, console $console_url)"
else
	inotify_before=$(cat "$inotify_limit")
	delete_cluster
	cleanup_done=1
	inotify_after=$(cat "$inotify_limit")
	left=$(leftovers)
	proc_left=$(pgrep -f "$console_bin|$work/console" 2>/dev/null)
	if [ -z "$left" ] && [ -z "$proc_left" ] && [ "$inotify_after" = "$inotify_at_start" ]; then
		pass "E cleanup" "no container, volume or network named $cluster left, no console or port-forward process left, fs.inotify.max_user_instances back to $inotify_after"
	else
		fail "E cleanup" "left behind: $(echo $left) ${proc_left} (inotify was $inotify_at_start, now $inotify_after)"
	fi
fi

echo
if [ $failures -gt 0 ]; then
	echo "Result: $failures criterion(s) failed"
	exit 1
fi
echo "Result: all criteria passed (path prefix: $path_verdict)"

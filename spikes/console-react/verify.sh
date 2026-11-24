#!/usr/bin/env bash
# The console-react spike: builds web/ and server/, prepares a project, drives a
# browser through the console and prints one PASS, FAIL or SKIP line per criterion.
# Needs the environment make env-up made. SIBILLA_SPIKE_KEEP=1 keeps the console.
set -u -o pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
repo=$(cd "$here/../.." && pwd)
cache="$repo/.cache/console-react"
env_cache="$repo/.cache/local-env"
domain="sibilla.localhost"
console_name="console.spike.$domain"
# The console answers on every loopback address, since *.localhost resolves to
# ::1 first and 127.0.0.1 second.
console_port=${SIBILLA_SPIKE_CONSOLE_PORT:-18090}
console_url="https://$console_name:$console_port"
api_url="https://api.$domain:18443"
work=$(mktemp -d "${TMPDIR:-/tmp}/sibilla-console-react.XXXXXX")
keep=${SIBILLA_SPIKE_KEEP:-}
console_pid=
project_ref=
results="$work/results"

note() { printf '   > %s\n' "$*"; }
die() {
	printf 'FAIL: %s\n' "$*" >&2
	exit 1
}
record() { printf '%s %s\n' "$2" "$1" >>"$results"; }
skip() { printf 'SKIP %s\n' "$1" | tee -a "$results"; }

cleanup() {
	local status=$?
	stop_console
	if [ -n "$project_ref" ] && [ -z "$keep" ]; then
		note "deleting project $project_ref"
		NAME="$project_ref" "$repo/scripts/env.sh" project-delete >"$work/delete.log" 2>&1 ||
			note "could not delete $project_ref, see $work/delete.log"
	fi
	if [ -n "$keep" ]; then
		note "kept: console pid log in $work, project ${project_ref:-none}"
	else
		rm -rf "$work"
	fi
	exit "$status"
}
trap cleanup EXIT

stop_console() {
	if [ -n "$console_pid" ]; then
		kill "$console_pid" 2>/dev/null
		wait "$console_pid" 2>/dev/null
		console_pid=
	fi
}

for tool in go node npm curl openssl python3; do
	command -v "$tool" >/dev/null || die "$tool is not installed"
done
node_version=$(node --version)
go_version=$(go version | awk '{print $3}')
note "go $go_version, node $node_version"

# --- the environment --------------------------------------------------------------

[ -s "$env_cache/ca.crt" ] || die "no local environment: run make env-up first"
[ -s "$env_cache/platform-token" ] || die "no platform token in $env_cache: run make env-up first"
curl -fsS --cacert "$env_cache/ca.crt" "$api_url/healthz" >/dev/null 2>&1 ||
	die "the platform API at $api_url does not answer: run make env-up"

# --- the web build ---------------------------------------------------------------

note "npm ci in web/"
(cd "$here/web" && npm ci --no-fund --no-audit >"$work/npm-ci.log" 2>&1) || {
	tail -20 "$work/npm-ci.log" >&2
	die "npm ci failed"
}
if grep -q '"node_modules/next"' "$here/web/package-lock.json"; then
	record "A: no Next.js package in the lockfile" FAIL
else
	record "A: no Next.js package in the lockfile" PASS
fi

note "type checking"
if (cd "$here/web" && npx tsc -p tsconfig.app.json --noEmit >"$work/tsc.log" 2>&1); then
	record "A: type checking passes" PASS
else
	tail -20 "$work/tsc.log" >&2
	record "A: type checking passes" FAIL
fi

note "the production build"
build_start=$(date +%s)
if (cd "$here/web" && npx vite build >"$work/vite.log" 2>&1); then
	build_seconds=$(($(date +%s) - build_start))
	record "A: the production build succeeds" PASS
	note "the build took ${build_seconds}s"
else
	tail -20 "$work/vite.log" >&2
	die "the production build failed, see $work/vite.log"
fi

# The numbers of question 5: what the browser downloads on the first page,
# compressed, and what the dependency tree costs.
node -e '
const fs = require("fs")
const path = require("path")
const dist = path.join(process.argv[1], "dist", "assets")
let raw = 0
let gzip = 0
const rows = []
for (const name of fs.readdirSync(dist)) {
  const buf = fs.readFileSync(path.join(dist, name))
  const gz = require("zlib").gzipSync(buf, { level: 9 }).length
  raw += buf.length
  gzip += gz
  rows.push([name, buf.length, gz])
}
rows.sort((a, b) => b[1] - a[1])
const out = { raw, gzip, files: rows.length, biggest: rows.slice(0, 6) }
fs.writeFileSync(path.join(process.argv[2], "bundle.json"), JSON.stringify(out, null, 2))
' "$here/web" "$work"
note "the whole dist is $(node -e 'const b=require(process.argv[1]); console.log((b.raw/1048576).toFixed(1)+" MB raw, "+(b.gzip/1048576).toFixed(2)+" MB gzipped, "+b.files+" files")' "$work/bundle.json")"

# --- the stand-in console ---------------------------------------------------------

note "building the stand-in console"
rm -rf "$here/server/webdist"
cp -r "$here/web/dist" "$here/server/webdist"
(cd "$here/server" && go build -o "$work/console" .) || die "the console does not build"

# A certificate for the console host from the environment's own CA, so the
# browser trusts it through the same authority the rest of the environment uses.
(umask 077 && openssl req -new -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes \
	-keyout "$work/console.key" -out "$work/console.csr" -subj "/CN=$console_name" \
	>"$work/openssl.log" 2>&1) || {
	cat "$work/openssl.log" >&2
	die "cannot make a key for $console_name"
}
(umask 077 && openssl x509 -req -in "$work/console.csr" -days 2 \
	-CA "$env_cache/ca.crt" -CAkey "$env_cache/ca.key" -CAcreateserial \
	-CAserial "$work/console.srl" \
	-extfile <(printf 'subjectAltName=DNS:%s,DNS:*.%s\nbasicConstraints=critical,CA:FALSE\nkeyUsage=critical,digitalSignature,keyEncipherment\nextendedKeyUsage=serverAuth\n' "$console_name" "$domain") \
	-out "$work/console.crt" >>"$work/openssl.log" 2>&1) || {
	cat "$work/openssl.log" >&2
	die "cannot sign a certificate for $console_name"
}

# Refuse to run on a port something else already answers on: an old console
# silently serving the wrong build is how a spike reports a lie.
if curl -fsS --cacert "$env_cache/ca.crt" --max-time 2 "$console_url/" >/dev/null 2>&1; then
	die "$console_url already answers: something else is listening on $console_port"
fi

note "starting the console on $console_url"
"$work/console" \
	-listen "127.0.0.1:$console_port,[::1]:$console_port" \
	-api "$api_url" \
	-domain "$domain" \
	-console-host "$console_name" \
	-ca "$env_cache/ca.crt" \
	-tls-cert "$work/console.crt" \
	-tls-key "$work/console.key" \
	>"$work/console.log" 2>&1 &
console_pid=$!

for _ in $(seq 1 40); do
	if curl -fsS --cacert "$env_cache/ca.crt" --max-time 2 "$console_url/" >/dev/null 2>&1; then
		break
	fi
	sleep 0.5
done
curl -fsS --cacert "$env_cache/ca.crt" --max-time 2 "$console_url/" >/dev/null 2>&1 || {
	cat "$work/console.log" >&2
	die "the console did not come up"
}
note "the console answers on $console_url"

# --- the project the pages show ----------------------------------------------------

# One project, with a table of three rows, two users, a bucket and a secret, put
# in through the normal APIs, which is what the pages then have to show.
name="console-spike-$(date +%s)"
note "creating project $name"
NAME="$name" "$repo/scripts/env.sh" project-create >"$work/project.log" 2>&1 || {
	cat "$work/project.log" >&2
	die "cannot create the project"
}
project_ref=$(sed -n 's/^ *ref: //p' "$work/project.log")
[ "${#project_ref}" = 20 ] || die "the project log holds no ref: $(cat "$work/project.log")"
project_url="https://$project_ref.$domain:18443"
publishable=$(sed -n 's/^ *publishable key: //p' "$work/project.log")
secret_key=$(sed -n 's/^ *SECRET_KEY=//p' "$env_cache/project-$project_ref.env")
[ -n "$secret_key" ] || die "no secret key for $project_ref"

# The project's own key for the project's hosts, the platform token for the
# platform API: two different credentials, as the CLI and the console use them.
curl_project() {
	curl -fsS --cacert "$env_cache/ca.crt" -H "apikey: $secret_key" -H "Authorization: Bearer $secret_key" "$@"
}
curl_platform() {
	curl -fsS --cacert "$env_cache/ca.crt" -H "Authorization: Bearer $(cat "$env_cache/platform-token")" "$@"
}

note "putting the table, the rows, the users and the bucket in"
# POST .../database/query takes one statement per call, so the table and its rows
# are two. A project is ACTIVE_HEALTHY before its database answers, so the setup
# retries for a while instead of failing on the first 503.
run_sql() {
	local sql="$1" attempt
	for attempt in $(seq 1 40); do
		if printf '{"query":%s}' "$(printf '%s' "$sql" | python3 -c 'import json,sys; print(json.dumps(sys.stdin.read()))')" >"$work/sql.json" &&
			curl_platform -H 'Content-Type: application/json' -d @"$work/sql.json" \
				"$api_url/v1/projects/$project_ref/database/query" >"$work/table.json" 2>"$work/table.err"; then
			return 0
		fi
		sleep 5
	done
	cat "$work/table.err" "$work/table.json" >&2
	return 1
}
run_sql 'create table public.spike_notes (id bigserial primary key, body text not null)' ||
	die "cannot create the table"
run_sql "insert into public.spike_notes (body) values ('first'), ('second'), ('third')" ||
	die "cannot fill the table"
for user in one two; do
	curl_project -H 'Content-Type: application/json' \
		-d "{\"email\":\"$user@spike.example.test\",\"password\":\"spike-password-$user\",\"email_confirm\":true}" \
		"$project_url/auth/v1/admin/users" >"$work/user-$user.json" 2>&1 ||
		die "cannot create the user $user"
done
curl_project -H 'Content-Type: application/json' -d '{"name":"spike-bucket","public":false}' \
	"$project_url/storage/v1/bucket" >"$work/bucket.json" 2>&1 || die "cannot create the bucket"
curl_platform -H 'Content-Type: application/json' -d '[{"name":"SPIKE_FROM_VERIFY","value":"one"}]' \
	"$api_url/v1/projects/$project_ref/secrets" >"$work/secret.json" 2>&1 ||
	die "cannot set the secret"
# The Envoy credential the API adds to every Studio request. It must never reach
# the browser, so the browser run searches every answer for it.
export KUBECONFIG="$env_cache/kubeconfig"
envoy_password=$(kubectl -n "$project_ref" get secret "$project_ref-supabase-project-envoy-auth" \
	-o jsonpath='{.data.password}' 2>/dev/null | base64 -d 2>/dev/null)
if [ -z "$envoy_password" ]; then
	note "could not read the Envoy credential, the leak check runs without it"
fi
note "the project is ready: $project_ref"

# --- the browser -------------------------------------------------------------------

note "installing Playwright"
(cd "$here" && npm ci --no-fund --no-audit >"$work/pw-install.log" 2>&1) || {
	tail -20 "$work/pw-install.log" >&2
	die "cannot install Playwright"
}
# The browsers go in a gitignored cache next to the spike, not in the shared one.
export PLAYWRIGHT_BROWSERS_PATH="$cache/browsers"
if [ ! -d "$PLAYWRIGHT_BROWSERS_PATH" ]; then
	note "downloading the browsers"
	(cd "$here" && npx playwright install chromium firefox >>"$work/pw-install.log" 2>&1) || {
		tail -20 "$work/pw-install.log" >&2
		die "cannot download the browsers"
	}
fi

mkdir -p "$cache/screens"
note "driving the browser"
# Chromium on a nix host dies at launch with LD_LIBRARY_PATH set to another libc.
env -u LD_LIBRARY_PATH NODE_EXTRA_CA_CERTS="$env_cache/ca.crt" \
	CONSOLE_URL="$console_url" \
	CONSOLE_HOST="$console_name:$console_port" \
	SIBILLA_DOMAIN="$domain" \
	STUDIO_ORIGIN="https://*.$domain:18443" \
	PROJECT_REF="$project_ref" \
	PROJECT_URL="$project_url" \
	PLATFORM_EMAIL="$(cat "$env_cache/platform-email")" \
	PLATFORM_PASSWORD_FILE="$env_cache/platform-password" \
	SCREENS="$cache/screens" \
	SPIKE_SECRET_KEY="$secret_key" \
	SPIKE_ENVOY_PASSWORD="$envoy_password" \
	node "$here/browser.mjs" >"$work/browser.log" 2>&1
browser_status=$?
cat "$work/browser.log"
[ -s "$work/browser.log" ] || note "the browser printed nothing, see $work/console.log"

# --- the report --------------------------------------------------------------------

printf '\n==> criteria\n'
if [ -s "$results" ]; then
	sort -u "$results" | while read -r verdict rest; do
		printf '%s %s\n' "$verdict" "$rest"
	done
fi
if grep -q '^FAIL' "$results" 2>/dev/null || [ "$browser_status" -ne 0 ]; then
	exit 1
fi

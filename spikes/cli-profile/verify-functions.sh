#!/usr/bin/env bash
# Verifies `functions deploy` in both modes against the stub Management API, and
# serves what it uploaded with the unmodified upstream Edge Runtime. One
# PASS/FAIL/SKIP line per criterion; non-zero exit on any failure.
set -u -o pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
source "$here/lib.sh"
cli_version="3.2.0"
stub_port=18321
token="sbp_$(printf 'a%.0s' $(seq 40))"
profile="$here/profile.yaml"
edge_runtime_image="supabase/edge-runtime:v1.77.9"
ref="sibillafunctionsproj"
runtime_port=19400

# The CLI names its Deno cache volume and its Docker network after the config's
# project_id, sanitized. The sibilla-spike- prefix is what makes them findable.
project_id="sibilla-spike-functions-$$"

containers=()
stub_pid=
failures=0

tmp=$(mktemp -d)
if [ -n "${SIBILLA_SPIKE_KEEP:-}" ]; then echo "workdir: $tmp"; fi

cleanup() {
	if [ -n "$stub_pid" ] && kill -0 "$stub_pid" 2>/dev/null; then
		kill "$stub_pid" 2>/dev/null
		wait "$stub_pid" 2>/dev/null
	fi
	for c in "${containers[@]+"${containers[@]}"}"; do
		docker rm -f "$c" >/dev/null 2>&1
	done
	# The CLI's own bundler containers run with --rm; its volume and network do not.
	for v in $(docker volume ls --format '{{.Name}}' | grep -F "$project_id"); do
		docker volume rm -f "$v" >/dev/null 2>&1
	done
	for n in $(docker network ls --format '{{.Name}}' | grep -F "$project_id"); do
		docker network rm "$n" >/dev/null 2>&1
	done
	if [ -n "${SIBILLA_SPIKE_KEEP:-}" ]; then
		echo "kept workdir: $tmp"
	else
		rm -rf "$tmp"
	fi
}
trap cleanup EXIT

pass() { printf 'PASS %s: %s\n' "$1" "$2"; }
fail() { printf 'FAIL %s: %s\n' "$1" "$2"; failures=$((failures + 1)); }
skip() { printf 'SKIP %s: %s\n' "$1" "$2"; }

show_stub_log() {
	printf -- '--- stub log ---\n'
	cat "$tmp/stub.log"
	printf -- '----------------\n'
}

# Runs the CLI in the project directory with a throwaway HOME.
run_cli() {
	(
		cd "$tmp/project" &&
			env -u SUPABASE_PROFILE -u SUPABASE_DB_PASSWORD \
				HOME="$tmp/home" \
				SUPABASE_ACCESS_TOKEN="$token" \
				SUPABASE_TELEMETRY_DISABLED=1 \
				DO_NOT_TRACK=1 \
				SUPABASE_NO_UPDATE_NOTIFIER=1 \
				node "$tmp/cli/node_modules/supabase/dist/supabase.js" --profile "$profile" "$@"
	)
}

# The uploads the stub captured, as "<mode> <slug> <dir>" lines, one per upload.
uploads_of_mode() {
	local mode="$1"
	for meta in "$tmp/uploads"/*/meta.json; do
		[ -f "$meta" ] || continue
		python3 -c '
import json, sys
meta = json.load(open(sys.argv[1]))
if meta["mode"] == sys.argv[2]:
    print(meta["mode"], meta["slug"], sys.argv[1].rsplit("/", 1)[0])
' "$meta" "$mode"
	done
}

# True when the upload's body starts with the four EZBR bytes.
body_has_magic() {
	local body="$1"
	[ -f "$body" ] && [ "$(head -c 4 "$body")" = "EZBR" ]
}

if ! command -v docker >/dev/null; then
	fail "setup" "docker is not installed"
	exit 1
fi
if ! docker info >/dev/null 2>&1; then
	fail "setup" "the Docker daemon is not reachable; the default bundling mode needs it"
	exit 1
fi

if ! (cd "$here/stub" && go build -o "$tmp/stub" .); then
	fail "setup" "stub does not build"
	exit 1
fi
if ! (cd "$here/fnprep" && go build -o "$tmp/fnprep" .); then
	fail "setup" "fnprep does not build"
	exit 1
fi

mkdir -p "$tmp/home" "$tmp/cli" "$tmp/uploads" "$tmp/services" "$tmp/project/supabase/functions"
npm_cache="${SIBILLA_CLI_NPM_CACHE:-$here/.npm-cache}"
mkdir -p "$npm_cache"
if ! (cd "$tmp/cli" && NPM_CONFIG_CACHE="$npm_cache" npm install --silent --no-fund --no-audit \
	--no-save "supabase@$cli_version" >"$tmp/npm-install.log" 2>&1); then
	fail "setup" "npm could not install supabase@$cli_version: $(tail -5 "$tmp/npm-install.log")"
	exit 1
fi
cli="$tmp/cli/node_modules/supabase/dist/supabase.js"
cli_version_run=$(node "$cli" --version 2>&1)
echo "CLI: supabase@$cli_version_run"
if [ "$cli_version_run" != "$cli_version" ]; then
	fail "setup" "npm installed version $cli_version_run, expected $cli_version"
	exit 1
fi

# Two functions: one that answers a fixed text, one that imports a sibling
# module. The second is what shows whether an upload carries the import graph.
cat >"$tmp/project/supabase/config.toml" <<EOF
project_id = "$project_id"
EOF
mkdir -p "$tmp/project/supabase/functions/plain" "$tmp/project/supabase/functions/withlib"
cat >"$tmp/project/supabase/functions/plain/index.ts" <<'EOF'
Deno.serve(() => new Response("plain function answered"));
EOF
cat >"$tmp/project/supabase/functions/withlib/index.ts" <<'EOF'
import { answer } from "./answer.ts";

Deno.serve(() => new Response(answer()));
EOF
cat >"$tmp/project/supabase/functions/withlib/answer.ts" <<'EOF'
export function answer(): string {
  return "withlib answered through its sibling module";
}
EOF
plain_text="plain function answered"
withlib_text="withlib answered through its sibling module"

"$tmp/stub" -addr "127.0.0.1:$stub_port" -token "$token" -uploads "$tmp/uploads" \
	>"$tmp/stub.log" 2>"$tmp/stub.err" &
stub_pid=$!
for _ in $(seq 50); do
	grep -q "listening on" "$tmp/stub.err" 2>/dev/null && break
	sleep 0.1
done
if ! grep -q "listening on" "$tmp/stub.err" 2>/dev/null; then
	fail "setup" "stub never listened on 127.0.0.1:$stub_port ($(cat "$tmp/stub.err"))"
	exit 1
fi

run_cli link --project-ref "$ref" >"$tmp/link.out" 2>"$tmp/link.err" </dev/null
if [ $? -ne 0 ]; then
	fail "setup" "link exited non-zero: $(cat "$tmp/link.err")"
	show_stub_log
	exit 1
fi

# A. Default mode: Docker bundling, one EZBR upload per function.
docker images --format '{{.Repository}}:{{.Tag}}' | grep edge-runtime | sort >"$tmp/images-before.txt" || true
run_cli functions deploy --yes >"$tmp/deploy-a.out" 2>"$tmp/deploy-a.err"
status_a=$?
bundled_a=$(uploads_of_mode bundled)
bundled_a_count=$(printf '%s' "$bundled_a" | grep -c . || true)
magic_a=0
content_types=()
for dir in $(printf '%s\n' "$bundled_a" | awk '{print $3}'); do
	[ -z "$dir" ] && continue
	if body_has_magic "$dir/body.eszip"; then magic_a=$((magic_a + 1)); fi
	content_types+=("$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["content_type"])' "$dir/meta.json")")
done
if [ "$status_a" -ne 0 ]; then
	fail "A" "functions deploy --yes exited $status_a: $(tail -5 "$tmp/deploy-a.err")"
	show_stub_log
elif [ "$bundled_a_count" -ne 2 ]; then
	fail "A" "expected 2 bundled uploads, the stub captured $bundled_a_count: $(printf '%s' "$bundled_a" | tr '\n' ';')"
	show_stub_log
elif [ "$magic_a" -ne 2 ]; then
	fail "A" "$magic_a of 2 uploads start with the EZBR magic: $(grep 'functions: created' "$tmp/stub.log" | tr '\n' ';')"
elif printf '%s\n' "${content_types[@]}" | grep -qv '^application/vnd.denoland.eszip$'; then
	fail "A" "unexpected content type: $(printf '%s ' "${content_types[@]}")"
else
	pass "A" "functions deploy --yes exited 0, the stub got one upload per function, content type application/vnd.denoland.eszip, first bytes EZBR"
fi

# The image the CLI's bundler resolved. It prints the pull only on a cache miss,
# so the local image list before and after is compared too.
docker images --format '{{.Repository}}:{{.Tag}}' | grep edge-runtime | sort >"$tmp/images-after.txt" || true
new_images=$(comm -13 "$tmp/images-before.txt" "$tmp/images-after.txt")
pulled_line=$(grep -oE 'Status: Downloaded newer image for [^ ]+' "$tmp/deploy-a.err" | tail -1)
echo "bundler image: the CLI pulled ${pulled_line:-nothing this run}; newly local: $(printf '%s' "$new_images" | tr '\n' ' ')"
native_binary=$(find "$tmp/cli/node_modules/@supabase" -path '*/bin/supabase' -type f | head -1)
if [ -n "$native_binary" ]; then
	echo "bundler image: the CLI binary pins $(strings "$native_binary" | grep -oE 'supabase/edge-runtime:v[0-9.]+' | sort -u | tr '\n' ' ')"
fi

# C. A second default-mode deploy of unchanged functions: no upload, only the
# list call. Runs before the --use-api deploy so the bundled uploads stay the
# ones A produced.
marker_c=$(wc -l <"$tmp/stub.log")
run_cli functions deploy --yes >"$tmp/deploy-c.out" 2>"$tmp/deploy-c.err"
status_c=$?
calls_c=$(tail -n +"$((marker_c + 1))" "$tmp/stub.log" | grep -oE '(GET|POST|PATCH|PUT|DELETE) /v1/[^ ]* [0-9]+' || true)
skipped_c=$(grep -c "No change found in Function:" "$tmp/deploy-c.err" || true)
redeployed_c=$(grep -c "Deploying Function:" "$tmp/deploy-c.err" || true)
echo "second deploy calls: $(printf '%s' "$calls_c" | tr '\n' ';')"
echo "second deploy: $skipped_c skipped, $redeployed_c re-uploaded"
if [ "$status_c" -ne 0 ]; then
	fail "C" "the second default-mode deploy exited $status_c: $(tail -5 "$tmp/deploy-c.err")"
elif [ "$skipped_c" -ne 2 ]; then
	fail "C" "the CLI skipped $skipped_c of 2 unchanged functions: $(cat "$tmp/deploy-c.err")"
elif printf '%s' "$calls_c" | grep -qE '^(POST|PATCH|PUT) '; then
	fail "C" "the second deploy still uploaded: $(printf '%s' "$calls_c" | tr '\n' ';')"
elif ! printf '%s' "$calls_c" | grep -q "^GET /v1/projects/$ref/functions 200"; then
	fail "C" "the second deploy did not list the remote functions: $(printf '%s' "$calls_c" | tr '\n' ';')"
else
	pass "C" "the second default-mode deploy exited 0, skipped both unchanged functions and made only the list call"
fi

# B. --use-api: one multipart upload per function, carrying the sources.
run_cli functions deploy --use-api --yes >"$tmp/deploy-b.out" 2>"$tmp/deploy-b.err"
status_b=$?
api_b=$(uploads_of_mode api)
api_b_count=$(printf '%s' "$api_b" | grep -c . || true)
withlib_files=$(python3 -c '
import json, glob
for path in glob.glob("'"$tmp"'/uploads/*/meta.json"):
    meta = json.load(open(path))
    if meta["mode"] == "api" and meta["slug"] == "withlib":
        print(",".join(sorted(meta.get("files") or [])))
' | tail -1)
sibling_content=$(cat "$tmp/uploads"/*-api-withlib/files/supabase/functions/withlib/answer.ts 2>/dev/null)
multipart=$(grep -c 'content_type.*multipart/form-data' "$tmp/uploads"/*-api-*/meta.json 2>/dev/null | grep -c ':1' || true)
if [ "$status_b" -ne 0 ]; then
	fail "B" "functions deploy --use-api --yes exited $status_b: $(tail -5 "$tmp/deploy-b.err")"
	show_stub_log
elif [ "$api_b_count" -ne 2 ]; then
	fail "B" "expected 2 --use-api uploads, the stub captured $api_b_count: $(printf '%s' "$api_b" | tr '\n' ';')"
	show_stub_log
elif [ "$multipart" -ne 2 ]; then
	fail "B" "$multipart of 2 uploads arrived as multipart/form-data"
elif [ "$withlib_files" != "supabase/functions/withlib/answer.ts,supabase/functions/withlib/index.ts" ]; then
	fail "B" "withlib uploaded $withlib_files, expected its index.ts and its sibling answer.ts"
elif ! printf '%s' "$sibling_content" | grep -q "answered through its sibling module"; then
	fail "B" "the uploaded answer.ts does not carry the sibling module's source"
else
	pass "B" "functions deploy --use-api --yes exited 0, the stub got a multipart upload per function including withlib's index.ts and its sibling answer.ts"
fi

# Turns the captured uploads into services the Edge Runtime can serve.
if ! "$tmp/fnprep" -uploads "$tmp/uploads" -out "$tmp/services" >"$tmp/fnprep.log" 2>&1; then
	fail "setup" "fnprep failed: $(cat "$tmp/fnprep.log")"
	show_stub_log
	exit 1
fi

# serve_and_call starts the unmodified runtime on one prepared service, calls
# it once and returns the body. $1: mode, $2: slug, $3: port.
serve_and_call() {
	local mode="$1" slug="$2" port="$3"
	local dir="$tmp/services/$mode/$slug"
	local container="sibilla-spike-fn-$mode-$slug-$$"
	local service entrypoint mount
	mount=$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["mount_host"])' "$dir/run.json")
	service=$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["service"])' "$dir/run.json")
	entrypoint=$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["entrypoint"])' "$dir/run.json")
	containers+=("$container")
	if ! docker run -d --name "$container" \
		-p "127.0.0.1:$port:9000" \
		-v "$mount:/service:ro" \
		"$edge_runtime_image" start --main-service "$service" --main-entrypoint "$entrypoint" \
		>"$tmp/runtime-$mode-$slug.log" 2>&1; then
		echo "docker run failed: $(cat "$tmp/runtime-$mode-$slug.log")"
		return 1
	fi
	local body=
	for _ in $(seq 60); do
		if body=$(curl -sf -m 2 "http://127.0.0.1:$port/"); then
			break
		fi
		body=
		sleep 0.5
	done
	if [ -z "$body" ]; then
		echo "no answer from $container: $(docker logs "$container" 2>&1 | tail -5)"
	fi
	docker rm -f "$container" >/dev/null 2>&1
	printf '%s' "$body"
}

# D. The runtime serves both functions from the default-mode uploads.
d_ok=1
d_detail=""
for slug in plain withlib; do
	port=$((runtime_port + 1))
	expected=$plain_text
	[ "$slug" = "withlib" ] && expected=$withlib_text
	body=$(serve_and_call bundled "$slug" "$port")
	if [ "$body" != "$expected" ]; then
		d_ok=0
		d_detail="$d_detail $slug: got '$body', expected '$expected';"
	fi
done
if [ "$d_ok" -ne 1 ]; then
	fail "D" "the Edge Runtime did not serve the bundled uploads:$d_detail"
else
	pass "D" "supabase/edge-runtime served both functions from the default-mode uploads and each answered its expected text"
fi

# E. The same from the --use-api uploads.
e_ok=1
e_detail=""
for slug in plain withlib; do
	port=$((runtime_port + 3))
	expected=$plain_text
	[ "$slug" = "withlib" ] && expected=$withlib_text
	body=$(serve_and_call api "$slug" "$port")
	if [ "$body" != "$expected" ]; then
		e_ok=0
		e_detail="$e_detail $slug: got '$body', expected '$expected';"
	fi
done
if [ "$e_ok" -ne 1 ]; then
	fail "E" "the Edge Runtime did not serve the --use-api uploads:$e_detail"
else
	pass "E" "supabase/edge-runtime served both functions from the --use-api uploads and each answered its expected text"
fi

# F. No unexpected route.
unhandled=$(grep -c UNHANDLED "$tmp/stub.log" 2>/dev/null || true)
if [ "$unhandled" -ne 0 ]; then
	fail "F" "the stub logged $unhandled UNHANDLED line(s): $(grep UNHANDLED "$tmp/stub.log" | tr '\n' ';')"
	show_stub_log
else
	pass "F" "the stub logged no UNHANDLED route"
fi

# G. Formatting, vet and unit tests.
if [ -z "$(gofmt -l "$here")" ]; then
	pass "G" "gofmt reports no files"
else
	fail "G" "gofmt wants to reformat: $(gofmt -l "$here" | tr '\n' ' ')"
fi
if (cd "$here/stub" && go vet ./...); then
	pass "H" "go vet passes in stub/"
else
	fail "H" "go vet failed in stub/"
fi
if (cd "$here/fnprep" && go vet ./...); then
	pass "H2" "go vet passes in fnprep/"
else
	fail "H2" "go vet failed in fnprep/"
fi
if (cd "$here/relay" && go vet ./... && go test -race ./... >"$tmp/go-test.log" 2>&1); then
	pass "I" "go vet and go test -race pass in relay/"
else
	fail "I" "go vet or go test -race failed in relay/: $(tail -20 "$tmp/go-test.log")"
fi

echo
if [ "$failures" -ne 0 ]; then
	echo "$failures criterion(s) failed"
	exit 1
fi
echo "all criteria passed"

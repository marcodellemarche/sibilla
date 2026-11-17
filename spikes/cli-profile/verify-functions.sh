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
	echo "bundler image: the CLI binary pins $(grep -a -o -E 'supabase/edge-runtime:v[0-9.]+' "$native_binary" | sort -u | tr '\n' ' ')"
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

# Turns the captured uploads into one project per mode: a main service that
# routes by path, plus one function per slug.
if ! "$tmp/fnprep" -uploads "$tmp/uploads" -out "$tmp/services" -main "$here/fnmain/index.ts" >"$tmp/fnprep.log" 2>&1; then
	fail "setup" "fnprep failed: $(cat "$tmp/fnprep.log")"
	show_stub_log
	exit 1
fi

# start_project starts the unmodified runtime once for a whole prepared project
# and leaves the container name in $started_container. $1: mode, $2: port.
started_container=
start_project() {
	local mode="$1" port="$2"
	local dir="$tmp/services/$mode"
	local container="sibilla-spike-fn-$mode-$$"
	local root runtime_mode
	root=$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["functions_dir"])' "$dir/run.json")
	runtime_mode=$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["runtime_mode"])' "$dir/run.json")
	started_container=
	# Registered before the run so cleanup sees it even if the run half-fails.
	containers+=("$container")
	if ! docker run -d --name "$container" \
		-p "127.0.0.1:$port:9000" \
		-e "FUNCTIONS_ROOT=$root" \
		-e "FUNCTIONS_MODE=$runtime_mode" \
		-v "$dir:/service:ro" \
		"$edge_runtime_image" start --main-service /service \
		>"$tmp/runtime-$mode.log" 2>&1; then
		echo "docker run failed for $mode: $(tail -2 "$tmp/runtime-$mode.log")"
		return 1
	fi
	for _ in $(seq 60); do
		if curl -sf -m 2 -o /dev/null "http://127.0.0.1:$port/" 2>/dev/null; then
			break
		fi
		sleep 0.5
	done
	started_container="$container"
	return 0
}

# call_function asks one project container for one function's text.
call_function() {
	local port="$1" slug="$2"
	curl -s -m 10 "http://127.0.0.1:$port/$slug"
}

# Serves each mode from exactly one container, and remembers what came back.
project_containers=0
project_detail=""
port=$((runtime_port + 1))
for mode in api bundled; do
	if ! start_project "$mode" "$port"; then
		project_detail="$project_detail $mode: container did not start;"
		port=$((port + 2))
		continue
	fi
	project_containers=$((project_containers + 1))
	for slug in plain withlib; do
		expected=$plain_text
		[ "$slug" = "withlib" ] && expected=$withlib_text
		body=$(call_function "$port" "$slug")
		printf '%s /%s -> %s\n' "$mode" "$slug" "$body"
		if [ "$body" != "$expected" ]; then
			project_detail="$project_detail $mode /$slug: got '$body', expected '$expected';"
		fi
	done
	missing=$(call_function "$port" nosuchfunction)
	if ! printf '%s' "$missing" | grep -q NOT_FOUND; then
		project_detail="$project_detail $mode unknown slug: got '$missing', expected a NOT_FOUND answer;"
	fi
	port=$((port + 2))
done

# G. One container per project, not one per function, from the --use-api
# uploads: a single container routes /plain and /withlib to their own workers.
if printf '%s' "$project_detail" | grep -q " api "; then
	fail "G" "one container per project did not serve the --use-api uploads by path:$project_detail"
elif [ "$project_containers" -ne 2 ]; then
	fail "G" "expected one container per mode, started $project_containers of 2"
else
	pass "G" "one Edge Runtime container served both --use-api functions, routing /plain and /withlib to their own workers"
fi

# G2. The same from the default-mode uploads, where the worker has to start from
# the decompressed eszip instead of a directory.
if printf '%s' "$project_detail" | grep -q " bundled "; then
	fail "G2" "userWorkers.create could not serve the bundled eszips by path:$project_detail"
else
	pass "G2" "userWorkers.create starts a worker from an eszip through maybeEszip, so one container serves the default-mode uploads by path too"
fi

# D and E repeat the per-mode answers on their own lines, as the brief words them.
if printf '%s' "$project_detail" | grep -q " bundled "; then
	fail "D" "the Edge Runtime did not serve the bundled uploads:$project_detail"
else
	pass "D" "the Edge Runtime served both functions from the default-mode uploads, each answering its expected text"
fi
if printf '%s' "$project_detail" | grep -q " api "; then
	fail "E" "the Edge Runtime did not serve the --use-api uploads:$project_detail"
else
	pass "E" "the Edge Runtime served both functions from the --use-api uploads, each answering its expected text"
fi

if [ "$project_containers" -ne 2 ]; then
	project_detail="$project_detail started $project_containers of 2 project containers;"
fi

# F. No unexpected route.
unhandled=$(grep -c UNHANDLED "$tmp/stub.log" 2>/dev/null || true)
if [ "$unhandled" -ne 0 ]; then
	fail "F" "the stub logged $unhandled UNHANDLED line(s): $(grep UNHANDLED "$tmp/stub.log" | tr '\n' ';')"
	show_stub_log
else
	pass "F" "the stub logged no UNHANDLED route"
fi

# K. A client-supplied name that escapes the upload directory is refused, not
# written: the CLI itself uploads `../`-relative names for out-of-workdir
# imports, so a stub that trusts them writes outside its own directory.
escape_status=$(curl -s -o /dev/null -w '%{http_code}' -X POST \
	-H "Authorization: Bearer $token" \
	-H 'Content-Type: multipart/form-data; boundary=spikeboundary' \
	--data-binary $'--spikeboundary\r\nContent-Disposition: form-data; name="metadata"\r\n\r\n{"entrypoint_path":"index.ts"}\r\n--spikeboundary\r\nContent-Disposition: form-data; name="file"; filename="../../../etc/escaped.ts"\r\n\r\nexport const x = 1;\r\n--spikeboundary--\r\n' \
	"http://127.0.0.1:$stub_port/v1/projects/$ref/functions/deploy?slug=escape")
escape_slug_status=$(curl -s -o /dev/null -w '%{http_code}' -X POST \
	-H "Authorization: Bearer $token" \
	-H 'Content-Type: application/vnd.denoland.eszip' \
	--data-binary 'EZBRnotreallybrotli' \
	"http://127.0.0.1:$stub_port/v1/projects/$ref/functions?slug=..%2Fescape")
if [ "$escape_status" != "400" ]; then
	fail "K" "a multipart file named ../../../etc/escaped.ts was not refused with 400 (got $escape_status)"
elif [ "$escape_slug_status" != "400" ]; then
	fail "K" "a slug of ../escape was not refused with 400 (got $escape_slug_status)"
elif [ -e "$tmp/uploads/../escaped.ts" ] || [ -e "$tmp/etc/escaped.ts" ]; then
	fail "K" "an escaping upload reached the filesystem"
else
	pass "K" "the stub refused a ../-relative file name and slug with 400 and wrote nothing outside its upload directory"
fi

# J. Formatting, vet and unit tests.
if [ -z "$(gofmt -l "$here")" ]; then
	pass "J" "gofmt reports no files"
else
	fail "J" "gofmt wants to reformat: $(gofmt -l "$here" | tr '\n' ' ')"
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

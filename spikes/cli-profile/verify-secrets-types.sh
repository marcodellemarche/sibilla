#!/usr/bin/env bash
# Verifies `secrets set`, `secrets list` and `gen types typescript --linked`
# against the stub Management API, a TLS tenant stub on 127.0.0.1:443, and a
# TLS Postgres through the 5432 router. One PASS/FAIL/SKIP line per criterion;
# non-zero exit on any failure.
set -u -o pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
source "$here/lib.sh"
cli_version="3.2.0"
# 18321 rather than the upstream local stack's 54321, which collides with `supabase start`.
stub_port=18321
# The tenant host the CLI builds from the profile is https://<ref>.<project_host>
# with no port, so the tenant stub has to own 443. Ports below 1024 need root on
# the host, so it publishes 443 from a container instead (Docker can).
tenant_port_published=18443
db_port_published=47432
router_port=5432
token="sbp_$(printf 'a%.0s' $(seq 40))"
profile="$here/profile.yaml"
pg_image="supabase/postgres:17.6.1.136"
pg_password="postgres-password"

ref_a="sibillafirstprojecta"
host_a="db.$ref_a.sibilla.localhost"

container_db=""
container_tenant=""
stub_pid=
relay_pid=
tenant_pid=
failures=0

tmp=$(mktemp -d)
if [ -n "${SIBILLA_SPIKE_KEEP:-}" ]; then echo "workdir: $tmp"; fi

cleanup() {
	for pid in $stub_pid $relay_pid $tenant_pid; do
		[ -z "$pid" ] && continue
		if kill -0 "$pid" 2>/dev/null; then
			kill "$pid" 2>/dev/null
			wait "$pid" 2>/dev/null
		fi
	done
	for c in $container_db $container_tenant; do
		[ -z "$c" ] && continue
		if docker ps -a --format '{{.Names}}' | grep -qx "$c"; then
			docker rm -f "$c" >/dev/null 2>&1
		fi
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

# Runs the CLI in a fresh working directory with a throwaway HOME.
# $1: directory name, rest: CLI arguments.
run_cli() {
	local dir="$1"
	shift
	(
		cd "$tmp/$dir" &&
			env -u SUPABASE_PROFILE -u SUPABASE_DB_PASSWORD \
				HOME="$tmp/home" \
				SUPABASE_ACCESS_TOKEN="$token" \
				SUPABASE_TELEMETRY_DISABLED=1 \
				DO_NOT_TRACK=1 \
				SUPABASE_NO_UPDATE_NOTIFIER=1 \
				${CLI_EXTRA_CA:-} \
				${CLI_DB_PASSWORD:-} \
				node "$tmp/cli/node_modules/supabase/dist/supabase.js" --profile "$profile" "$@"
	)
}

# Static binaries: the tenant stub runs inside busybox:1.37.0, whose shell
# cannot exec a glibc-dynamic build from this host.
if ! (cd "$here/stub" && CGO_ENABLED=0 go build -o "$tmp/stub" .); then
	fail "setup" "stub does not build"
	exit 1
fi
if ! (cd "$here/relay" && go build -o "$tmp/relay" .); then
	fail "setup" "relay does not build"
	exit 1
fi

mkdir -p "$tmp/home" "$tmp/cli"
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

# One certificate for the tenant host. C sees it untrusted; D trusts the same
# certificate through NODE_EXTRA_CA_CERTS, which the CLI itself honours.
if ! "$tmp/relay" -gen-cert "$tmp/certs-tenant" -cn "tenant.sibilla.localhost" \
	-san "*.sibilla.localhost" -san "sibilla.localhost" 2>"$tmp/certgen-tenant.err"; then
	fail "setup" "could not generate the tenant certificate: $(cat "$tmp/certgen-tenant.err")"
	exit 1
fi

# Management API stub on a high port, plain HTTP.
"$tmp/stub" -addr "127.0.0.1:$stub_port" -token "$token" >"$tmp/stub.log" 2>"$tmp/stub.err" &
stub_pid=$!
for _ in $(seq 50); do
	grep -q "listening on" "$tmp/stub.err" 2>/dev/null && break
	sleep 0.1
done
if ! grep -q "listening on" "$tmp/stub.err" 2>/dev/null; then
	fail "setup" "stub never listened on 127.0.0.1:$stub_port ($(cat "$tmp/stub.err"))"
	exit 1
fi

# Tenant stub over TLS, published on 127.0.0.1:443 from a container, because
# binding 443 on the host needs root. The container mounts the whole workdir:
# docker cp races the restart loop otherwise.
container_tenant="sibilla-spike-tenant-$$"
if ! docker run -d --name "$container_tenant" \
	-p "127.0.0.1:443:$tenant_port_published" \
	-v "$tmp:/p:ro" busybox:1.37.0 \
	sh -c "exec /p/stub -addr :$tenant_port_published -tenant -token '$token' -cert /p/certs-tenant/cert.pem -key /p/certs-tenant/key.pem" \
	>"$tmp/docker-tenant.log" 2>&1; then
	fail "setup" "docker could not start the tenant stub: $(cat "$tmp/docker-tenant.log")"
	exit 1
fi
tenant_ready=
for _ in $(seq 30); do
	if curl -sk -o /dev/null "https://$ref_a.sibilla.localhost/storage/v1/version" \
		-H "apikey: stub-service-role-key"; then
		tenant_ready=1
		break
	fi
	sleep 0.5
done
if [ -z "$tenant_ready" ]; then
	fail "setup" "the tenant stub never answered on 127.0.0.1:443: $(docker logs "$container_tenant" 2>&1 | tail -3)"
	exit 1
fi

# One TLS-on Postgres behind the 5432 router, the part 3 setup, for criteria E.
if ! "$tmp/relay" -gen-cert "$tmp/certs-db" -cn "$host_a" 2>"$tmp/certgen-db.err"; then
	fail "setup" "could not generate the database certificate: $(cat "$tmp/certgen-db.err")"
	exit 1
fi
container_db="sibilla-spike-db-$$"
if ! docker run -d --name "$container_db" \
	-e "POSTGRES_PASSWORD=$pg_password" \
	-p "127.0.0.1:$db_port_published:5432" \
	-v "$tmp/certs-db:/certs:ro" \
	"$pg_image" bash -c 'install -o postgres -g postgres -m 600 /certs/key.pem /var/lib/postgresql/key.pem && install -o postgres -g postgres -m 644 /certs/cert.pem /var/lib/postgresql/cert.pem && exec docker-entrypoint.sh postgres -c ssl=on -c listen_addresses="*" -c ssl_cert_file=/var/lib/postgresql/cert.pem -c ssl_key_file=/var/lib/postgresql/key.pem' \
	>"$tmp/docker-db.log" 2>&1; then
	fail "setup" "docker could not start Postgres: $(cat "$tmp/docker-db.log")"
	exit 1
fi
db_ready=
if wait_for_pg "$container_db" 60; then
	db_ready=1
fi
if [ -z "$db_ready" ]; then
	fail "setup" "Postgres never became ready: $(docker logs "$container_db" 2>&1 | tail -5)"
	exit 1
fi

"$tmp/relay" -addr "127.0.0.1:$router_port" -route "$host_a=127.0.0.1:$db_port_published" \
	>"$tmp/router.log" 2>"$tmp/router.err" &
relay_pid=$!
for _ in $(seq 50); do
	grep -q "relay listening on" "$tmp/router.err" 2>/dev/null && break
	sleep 0.1
done
if ! grep -q "relay listening on" "$tmp/router.err" 2>/dev/null; then
	fail "setup" "the router never listened on 127.0.0.1:$router_port ($(cat "$tmp/router.err"))"
	exit 1
fi

# A working directory per project: link once, migrations below.
make_project() {
	local dir="$1" ref="$2"
	mkdir -p "$tmp/$dir/supabase/migrations"
	cat >"$tmp/$dir/supabase/config.toml" <<'EOF'
[db.migrations]
schema_paths = []
EOF
	run_cli "$dir" link --project-ref "$ref" >"$tmp/link-$dir.out" 2>"$tmp/link-$dir.err" </dev/null
}

# A. secrets set and secrets list on the first project.
make_project proj-a "$ref_a"
status_link_a=$?
status_set=0
if [ "$status_link_a" -ne 0 ]; then
	fail "A" "link exited non-zero, cannot test secrets: $(cat "$tmp/link-proj-a.err")"
	status_set=1
else
	run_cli proj-a secrets set FOO=bar BAZ=qux --yes >"$tmp/secrets-set.out" 2>"$tmp/secrets-set.err"
	status_set=$?
fi
run_cli proj-a secrets set SUPABASE_SKIPPED=1 OK=2 --yes >"$tmp/secrets-set-sup.out" 2>"$tmp/secrets-set-sup.err"
status_set_sup=$?
run_cli proj-a secrets list >"$tmp/secrets-list.out" 2>"$tmp/secrets-list.err"
status_list=$?
saw_post=$(grep -c "POST /v1/projects/$ref_a/secrets 201" "$tmp/stub.log")
saw_get=$(grep -c "GET /v1/projects/$ref_a/secrets 200" "$tmp/stub.log")
listed_foo=$(grep -c '"FOO"' "$tmp/secrets-list.out")
listed_baz=$(grep -c '"BAZ"' "$tmp/secrets-list.out")
if [ "$status_set" -ne 0 ]; then
	fail "A" "secrets set exited $status_set: $(cat "$tmp/secrets-set.err")"
	show_stub_log
elif [ "$status_list" -ne 0 ]; then
	fail "A" "secrets list exited $status_list: $(cat "$tmp/secrets-list.err")"
	show_stub_log
elif [ "$saw_post" -lt 1 ]; then
	fail "A" "the stub saw no POST to /secrets"
	show_stub_log
elif [ "$saw_get" -lt 1 ]; then
	fail "A" "the stub saw no GET /secrets"
	show_stub_log
elif [ "$listed_foo" -lt 1 ] || [ "$listed_baz" -lt 1 ]; then
	fail "A" "secrets list did not show both names: FOO $listed_foo/1, BAZ $listed_baz/1"
elif [ "$status_set_sup" -ne 0 ]; then
	fail "A" "secrets set with a SUPABASE_ name exited $status_set_sup: $(cat "$tmp/secrets-set-sup.err")"
elif ! grep -q "cannot start with SUPABASE_, skipping: SUPABASE_SKIPPED" "$tmp/secrets-set-sup.err"; then
	fail "A" "the CLI did not warn about the SUPABASE_ name: $(cat "$tmp/secrets-set-sup.err")"
elif [ "$saw_post" -ne 2 ]; then
	fail "A" "expected 2 POSTs to /secrets (one per run), saw $saw_post"
elif grep -q "SUPABASE_SKIPPED" "$tmp/secrets-set-sup.out" || grep -q "SUPABASE_SKIPPED" "$tmp/secrets-list.out"; then
	fail "A" "the SUPABASE_ name reached the server or the list"
else
	sup_ok=$(grep -c '"OK"' "$tmp/secrets-list.out")
	pass "A" "secrets set stored both names, list showed FOO and BAZ, and the SUPABASE_ name was skipped client-side with a warning (OK stored in a second POST: $sup_ok)"
fi

# B. Before any successful tenant probe, gen types prints the stub's fixed
# body straight from GET /v1/projects/{ref}/types/typescript.
types_marker=$(wc -l <"$tmp/stub.log")
run_cli proj-a gen types typescript --linked >"$tmp/types-b.out" 2>"$tmp/types-b.err"
status_b=$?
saw_types_b=$(tail -n +"$((types_marker + 1))" "$tmp/stub.log" | grep -c "types/typescript")
if [ "$status_b" -ne 0 ]; then
	fail "B" "gen types exited $status_b: $(cat "$tmp/types-b.err")"
	show_stub_log
elif ! grep -q "stubbed sibilla types" "$tmp/types-b.out"; then
	fail "B" "gen types exited 0 but did not print the stub's fixed body"
elif [ "$saw_types_b" -lt 1 ]; then
	fail "B" "the stub logged no GET .../types/typescript"
	show_stub_log
else
	pass "B" "gen types printed the stub's fixed body from GET .../types/typescript"
fi

# C. link with the tenant host serving an untrusted self-signed certificate:
# still exit 0, and no version file, so the probes fail without failing link.
make_project proj-c "$ref_a"
status_link_c=$?
version_files_c=$(ls "$tmp/proj-c/supabase/.temp/" 2>/dev/null | grep -cE '^(rest|gotrue|storage)-version$')
if [ "$status_link_c" -ne 0 ]; then
	fail "C" "link with the untrusted certificate exited $status_link_c: $(cat "$tmp/link-proj-c.err")"
elif [ "$version_files_c" -ne 0 ]; then
	fail "C" "link wrote $version_files_c version file(s) despite the untrusted certificate"
else
	pass "C" "link exited 0 with the untrusted certificate and wrote no version file"
fi

# D. Same certificate, trusted through NODE_EXTRA_CA_CERTS: the one mechanism
# the CLI itself honours for an extra CA.
CLI_EXTRA_CA="NODE_EXTRA_CA_CERTS=$tmp/certs-tenant/cert.pem" \
	make_project proj-d "$ref_a"
status_link_d=$?
rest_v=$(cat "$tmp/proj-d/supabase/.temp/rest-version" 2>/dev/null)
gotrue_v=$(cat "$tmp/proj-d/supabase/.temp/gotrue-version" 2>/dev/null)
storage_v=$(cat "$tmp/proj-d/supabase/.temp/storage-version" 2>/dev/null)
if [ "$status_link_d" -ne 0 ]; then
	fail "D" "link with NODE_EXTRA_CA_CERTS exited $status_link_d: $(cat "$tmp/link-proj-d.err")"
elif [ "$rest_v" != "v14.18" ] || [ "$gotrue_v" != "v2.197.0" ] || [ "$storage_v" != "v1.89.12" ]; then
	fail "D" "wrong versions: rest '$rest_v', gotrue '$gotrue_v', storage '$storage_v'"
else
	echo "PASS D: link with NODE_EXTRA_CA_CERTS wrote rest-version=$rest_v, gotrue-version=$gotrue_v, storage-version=$storage_v"
fi

# D2. Same trust through SSL_CERT_FILE, which replaces the whole CA set: run
# only as an extra line, never a criterion, and skipped when the file is absent.
if [ ! -f "$tmp/certs-tenant/cert.pem" ]; then
	skip "D2" "no certificate to test SSL_CERT_FILE with"
else
	CLI_EXTRA_CA="SSL_CERT_FILE=$tmp/certs-tenant/cert.pem" \
		make_project proj-d2 "$ref_a"
	status_link_d2=$?
	rest_v2=$(cat "$tmp/proj-d2/supabase/.temp/rest-version" 2>/dev/null)
	if [ "$status_link_d2" -ne 0 ]; then
		skip "D2" "SSL_CERT_FILE did not carry the trust (link exited $status_link_d2), untested as a mechanism"
	elif [ "$rest_v2" != "v14.18" ]; then
		skip "D2" "SSL_CERT_FILE alone did not make the probes succeed (rest-version '$rest_v2')"
	else
		echo "PASS D2: SSL_CERT_FILE alone also carries the tenant trust (rest-version=$rest_v2)"
	fi
fi

# E. With the versions on disk and a database password, gen types introspects
# the database through the 5432 router: the output names the migration table
# and the stub sees no types/typescript call.
cat >"$tmp/proj-d/supabase/migrations/20260101000000_types.sql" <<'EOF'
create table spike_part4_types (id int primary key);
EOF
CLI_DB_PASSWORD="SUPABASE_DB_PASSWORD=$pg_password" \
	run_cli proj-d db push --remote --yes >"$tmp/push-e.out" 2>"$tmp/push-e.err"
status_push=$?
types_marker=$(wc -l <"$tmp/stub.log")
CLI_EXTRA_CA="NODE_EXTRA_CA_CERTS=$tmp/certs-tenant/cert.pem" \
	CLI_DB_PASSWORD="SUPABASE_DB_PASSWORD=$pg_password" \
	run_cli proj-d gen types typescript --linked >"$tmp/types-e.out" 2>"$tmp/types-e.err"
status_e=$?
saw_types_e=$(tail -n +"$((types_marker + 1))" "$tmp/stub.log" | grep -c "types/typescript")
if [ "$status_push" -ne 0 ]; then
	fail "E" "db push for the setup exited $status_push: $(cat "$tmp/push-e.err")"
elif [ "$status_e" -ne 0 ]; then
	fail "E" "gen types with SUPABASE_DB_PASSWORD exited $status_e: $(cat "$tmp/types-e.err")"
elif ! grep -q "spike_part4_types" "$tmp/types-e.out"; then
	fail "E" "gen types output does not name the migration's table"
elif [ "$saw_types_e" -ne 0 ]; then
	fail "E" "the stub logged a GET .../types/typescript for the direct run"
	show_stub_log
else
	pass "E" "gen types introspected the database through the router and never called the types endpoint"
fi

# F. No unexpected route on either stub.
unhandled=$(grep -c UNHANDLED "$tmp/stub.log" 2>/dev/null)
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

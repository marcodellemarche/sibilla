#!/usr/bin/env bash
# Verifies that one listener on 5432 routes two projects' databases by TLS
# server name, with TLS end to end, using the unmodified CLI and psql.
set -u -o pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
cli_version="3.2.0"
stub_port=18321
port_a=47432
port_b=47433
token="sbp_$(printf 'a%.0s' $(seq 40))"
profile="$here/profile.yaml"
pg_image="supabase/postgres:17.6.1.136"

ref_a="sibillafirstprojecta"
ref_b="sibillasecondproject"
# The stub knows this project; the router has no route for it.
ref_c="sibillathirdprojecta"
host_a="db.$ref_a.sibilla.localhost"
host_b="db.$ref_b.sibilla.localhost"
host_c="db.$ref_c.sibilla.localhost"
password_a="route-password-a"
password_b="route-password-b"

container_a=""
container_b=""
stub_pid=
relay_pid=

tmp=$(mktemp -d)
if [ -n "${SIBILLA_SPIKE_KEEP:-}" ]; then echo "workdir: $tmp"; fi
failures=0

cleanup() {
	for pid in $stub_pid $relay_pid; do
		[ -z "$pid" ] && continue
		if kill -0 "$pid" 2>/dev/null; then
			kill "$pid" 2>/dev/null
			wait "$pid" 2>/dev/null
		fi
	done
	for c in $container_a $container_b; do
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

show_stub_log() {
	printf -- '--- stub log ---\n'
	cat "$tmp/stub.log"
	printf -- '----------------\n'
}

show_relay_log() {
	printf -- '--- relay log ---\n'
	cat "$tmp/relay.log"
	printf -- '------------------\n'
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
				${CLI_DB_PASSWORD:-} \
				node "$tmp/cli/node_modules/supabase/dist/supabase.js" --profile "$profile" "$@"
	)
}

# psql from the Postgres image, on the host network, so the server name is sent
# as SNI without any name resolution inside the container.
# $1: password, $2: connection options, rest: psql arguments.
run_psql() {
	local password="$1" opts="$2"
	shift 2
	timeout 20 docker run --rm --network host -e PGPASSWORD="$password" "$pg_image" \
		psql "$opts" "$@" 2>&1
}

if ! (cd "$here/stub" && go build -o "$tmp/stub" .); then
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
cli_version_run=$(node "$tmp/cli/node_modules/supabase/dist/supabase.js" --version 2>&1)
echo "CLI: supabase@$cli_version_run"
if [ "$cli_version_run" != "$cli_version" ]; then
	fail "setup" "npm installed version $cli_version_run, expected $cli_version"
	exit 1
fi

# One TLS-enabled Postgres per project, each with its own password and its own
# certificate for its own database host name.
start_pg() {
	local name="$1" host="$2" password="$3" port="$4" certdir="$5"
	if ! "$tmp/relay" -gen-cert "$certdir" -cn "$host" 2>"$tmp/certgen-$name.err"; then
		fail "setup" "could not generate a certificate for $host: $(cat "$tmp/certgen-$name.err")"
		return 1
	fi
	if ! docker run -d --name "$name" \
		-e "POSTGRES_PASSWORD=$password" \
		-p "127.0.0.1:$port:5432" \
		-v "$certdir:/certs:ro" \
		"$pg_image" bash -c 'install -o postgres -g postgres -m 600 /certs/key.pem /var/lib/postgresql/key.pem && install -o postgres -g postgres -m 644 /certs/cert.pem /var/lib/postgresql/cert.pem && exec docker-entrypoint.sh postgres -c ssl=on -c listen_addresses="*" -c ssl_cert_file=/var/lib/postgresql/cert.pem -c ssl_key_file=/var/lib/postgresql/key.pem' \
		>"$tmp/docker-$name.log" 2>&1; then
		fail "setup" "docker could not start $name: $(cat "$tmp/docker-$name.log")"
		return 1
	fi
	for _ in $(seq 60); do
		if docker exec "$name" psql -U postgres -d postgres -qc 'select 1' >/dev/null 2>&1; then
			return 0
		fi
		sleep 1
	done
	fail "setup" "$name never became ready: $(docker logs "$name" 2>&1 | tail -5)"
	return 1
}

container_a="sibilla-spike-route-a-$$"
container_b="sibilla-spike-route-b-$$"
start_pg "$container_a" "$host_a" "$password_a" "$port_a" "$tmp/certs-a" || exit 1
start_pg "$container_b" "$host_b" "$password_b" "$port_b" "$tmp/certs-b" || exit 1

# A value only each project has, for criterion E.
docker exec "$container_a" psql -U postgres -d postgres -qc "create table spike_route_a (v text); insert into spike_route_a values ('value-a')" >/dev/null 2>&1
docker exec "$container_b" psql -U postgres -d postgres -qc "create table spike_route_b (v text); insert into spike_route_b values ('value-b')" >/dev/null 2>&1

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

"$tmp/relay" -addr 127.0.0.1:5432 \
	-route "$host_a=127.0.0.1:$port_a" \
	-route "$host_b=127.0.0.1:$port_b" \
	>"$tmp/relay.log" 2>"$tmp/relay.err" &
relay_pid=$!
for _ in $(seq 50); do
	grep -q "relay listening on" "$tmp/relay.err" 2>/dev/null && break
	sleep 0.1
done
if ! grep -q "relay listening on" "$tmp/relay.err" 2>/dev/null; then
	fail "setup" "router never listened on 127.0.0.1:5432 ($(cat "$tmp/relay.err"))"
	exit 1
fi

# One working directory per project: link, a config.toml the CLI insists on, and
# one migration each.
make_project() {
	local dir="$1" ref="$2" table="$3"
	mkdir -p "$tmp/$dir/supabase/migrations"
	cat >"$tmp/$dir/supabase/config.toml" <<'EOF'
[db.migrations]
schema_paths = []
EOF
	cat >"$tmp/$dir/supabase/migrations/20260101000000_route.sql" <<EOF
create table $table (id int primary key);
EOF
	run_cli "$dir" link --project-ref "$ref" >"$tmp/link-$dir.out" 2>"$tmp/link-$dir.err" </dev/null
}

make_project proj-a "$ref_a" spike_route_mig_a
status_link_a=$?
make_project proj-b "$ref_b" spike_route_mig_b
status_link_b=$?
if [ "$status_link_a" -ne 0 ] || [ "$status_link_b" -ne 0 ]; then
	fail "setup" "link exited non-zero for one project: $(cat "$tmp/link-proj-a.err" "$tmp/link-proj-b.err")"
	show_stub_log
	exit 1
fi

# A. db push with each project's own password, then check the tables are not
# swapped between containers.
CLI_DB_PASSWORD="SUPABASE_DB_PASSWORD=$password_a" \
	run_cli proj-a db push --remote --yes >"$tmp/push-a.out" 2>"$tmp/push-a.err"
status_a=$?
CLI_DB_PASSWORD="SUPABASE_DB_PASSWORD=$password_b" \
	run_cli proj-b db push --remote --yes >"$tmp/push-b.out" 2>"$tmp/push-b.err"
status_b=$?

table_count() {
	local container="$1" table="$2"
	docker exec "$container" psql -U postgres -d postgres -tAc \
		"select count(*) from pg_tables where tablename = '$table'" 2>/dev/null | tr -d '[:space:]'
}

if [ "$status_a" -ne 0 ] || [ "$status_b" -ne 0 ]; then
	fail "A" "db push exited $status_a (A) and $status_b (B): $(cat "$tmp/push-a.err" "$tmp/push-b.err")"
	show_stub_log
	show_relay_log
else
	own_a=$(table_count "$container_a" spike_route_mig_a)
	own_b=$(table_count "$container_b" spike_route_mig_b)
	cross_ab=$(table_count "$container_a" spike_route_mig_b)
	cross_ba=$(table_count "$container_b" spike_route_mig_a)
	if [ "$own_a" != "1" ] || [ "$own_b" != "1" ]; then
		fail "A" "push exited 0 but a migration table is missing (A in A: $own_a, B in B: $own_b)"
	elif [ "$cross_ab" != "0" ] || [ "$cross_ba" != "0" ]; then
		fail "A" "a migration reached the wrong project (B in A: $cross_ab, A in B: $cross_ba)"
	else
		pass "A" "db push exited 0 for both projects and each migration table exists only in its own container"
	fi
fi

# B. Every routed connection is logged with its server name and its upstream,
# and none went to the wrong one.
routed=$(grep -c "first message: SSLRequest, ClientHello SNI: .*, upstream " "$tmp/relay.log" 2>/dev/null || printf 0)
wrong=$(awk -v a="$host_a" -v pa="127.0.0.1:$port_a" -v b="$host_b" -v pb="127.0.0.1:$port_b" '
	/ClientHello SNI: / {
		sni = ""; up = ""
		for (i = 1; i <= NF; i++) {
			if ($i == "SNI:") sni = $(i + 1)
			if ($i == "upstream") up = $(i + 1)
		}
		gsub(/,/, "", sni); gsub(/,/, "", up)
		if (sni == a && up != pa) bad++
		if (sni == b && up != pb) bad++
	}
	END { print bad + 0 }
' "$tmp/relay.log")
if [ "$routed" -eq 0 ]; then
	fail "B" "the router logged no routed connection"
	show_relay_log
elif [ "$wrong" -ne 0 ]; then
	fail "B" "$wrong connection(s) went to the wrong upstream"
	show_relay_log
else
	pass "B" "the router logged $routed routed connection(s) with the SNI and the upstream it chose, none to the wrong one"
fi

# C. The project with no route: link works, db push fails fast and the router
# logs the unknown name.
make_project proj-c "$ref_c" spike_route_mig_c
status_link_c=$?
start_c=$(date +%s)
CLI_DB_PASSWORD="SUPABASE_DB_PASSWORD=$password_a" \
	run_cli proj-c db push --remote --yes >"$tmp/push-c.out" 2>"$tmp/push-c.err"
status_c=$?
elapsed_c=$(( $(date +%s) - start_c ))
if [ "$status_link_c" -ne 0 ]; then
	fail "C" "link for the unrouted project exited $status_link_c: $(cat "$tmp/link-proj-c.err")"
elif [ "$status_c" -eq 0 ]; then
	fail "C" "db push for the unrouted project exited 0"
elif [ "$elapsed_c" -ge 30 ]; then
	fail "C" "db push for the unrouted project took ${elapsed_c}s, over the 30s limit"
elif ! grep -q "SNI: $host_c, no route for this server name" "$tmp/relay.log"; then
	fail "C" "db push failed but the router never logged the unknown name $host_c"
	show_relay_log
else
	cli_error=$(grep -v '^$' "$tmp/push-c.err" "$tmp/push-c.out" 2>/dev/null | tail -3 | tr '\n' ' ')
	pass "C" "db push for the unrouted project exited $status_c in ${elapsed_c}s, router logged $host_c as unknown; CLI said: $cli_error"
fi

# D. Plaintext is refused with an ErrorResponse, not a hang.
start_d=$(date +%s)
out_d=$(run_psql "$password_a" "host=$host_a hostaddr=127.0.0.1 port=5432 user=postgres dbname=postgres sslmode=disable" -tAc 'select 1')
status_d=$?
elapsed_d=$(( $(date +%s) - start_d ))
if [ "$status_d" -eq 0 ]; then
	fail "D" "psql with sslmode=disable exited 0"
elif [ "$status_d" -eq 124 ]; then
	fail "D" "psql with sslmode=disable hung for ${elapsed_d}s"
elif [ "$elapsed_d" -ge 10 ]; then
	fail "D" "psql with sslmode=disable took ${elapsed_d}s, over the 10s limit"
elif ! grep -q "this port needs TLS and the server name of a known project" <<<"$out_d"; then
	fail "D" "psql exited $status_d but did not print the router's ErrorResponse: $out_d"
else
	pass "D" "psql with sslmode=disable got the ErrorResponse in ${elapsed_d}s and exited $status_d: $(tr '\n' ' ' <<<"$out_d")"
fi

# E. psql with default settings reaches each project through the router and
# reads the value only that project has.
out_e_a=$(run_psql "$password_a" "host=$host_a hostaddr=127.0.0.1 port=5432 user=postgres dbname=postgres" -tAc 'select v from spike_route_a')
status_e_a=$?
out_e_b=$(run_psql "$password_b" "host=$host_b hostaddr=127.0.0.1 port=5432 user=postgres dbname=postgres" -tAc 'select v from spike_route_b')
status_e_b=$?
if [ "$status_e_a" -ne 0 ] || [ "$status_e_b" -ne 0 ]; then
	fail "E" "psql exited $status_e_a (A) and $status_e_b (B): $out_e_a $out_e_b"
	show_relay_log
elif [ "$(tr -d '[:space:]' <<<"$out_e_a")" != "value-a" ] || [ "$(tr -d '[:space:]' <<<"$out_e_b")" != "value-b" ]; then
	fail "E" "psql read the wrong values: A got '$out_e_a', B got '$out_e_b'"
else
	pass "E" "psql with default settings read value-a through $host_a and value-b through $host_b"
fi

# F. Formatting, vet and unit tests.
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
if (cd "$here/relay" && go vet ./... && go test -race ./... >"$tmp/go-test.log" 2>&1); then
	pass "H" "go vet and go test -race pass in relay/"
else
	fail "H" "go vet or go test -race failed in relay/: $(tail -20 "$tmp/go-test.log")"
fi

# No unexpected Management API route.
if grep -q UNHANDLED "$tmp/stub.log"; then
	fail "I" "stub logged unhandled routes: $(grep UNHANDLED "$tmp/stub.log" | tr '\n' ';')"
	show_stub_log
else
	pass "I" "stub logged no UNHANDLED route"
fi

echo
echo "router first messages: $(grep -o 'first message: [^,]*' "$tmp/relay.log" | sort -u | tr '\n' ' ')"
echo "router SNIs: $(grep -o 'ClientHello SNI: [^,]*' "$tmp/relay.log" | sort -u | tr '\n' ' ')"

echo
if [ "$failures" -ne 0 ]; then
	echo "$failures criterion(s) failed"
	exit 1
fi
echo "all criteria passed"

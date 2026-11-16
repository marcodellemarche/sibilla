#!/usr/bin/env bash
# Verifies `db push` against a stock Postgres container reached as
# db.<ref>.sibilla.localhost:5432, through the stub Management API and the
# relay. One PASS/FAIL/SKIP line per criterion; non-zero exit on any failure.
set -u -o pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
cli_version="3.2.0"
# 18321 rather than the upstream local stack's 54321, which collides with `supabase start`.
stub_port=18321
# The CLI's linked path always dials db.<ref>.<project_host> on 5432, so the
# relay owns 5432 and forwards to the container published on a high port.
db_port_published=45432
token="sbp_$(printf 'a%.0s' $(seq 40))"
profile="$here/profile.yaml"
pg_image="supabase/postgres:17.12.0.000"
pg_password="postgres-password"
login_role="cli_login_sibilla"
login_password="cli-login-password"
container=""

tmp=$(mktemp -d)
if [ -n "${SIBILLA_SPIKE_KEEP:-}" ]; then echo "workdir: $tmp"; fi
stub_pid=
relay_pid=
failures=0

cleanup() {
	if [ -n "$stub_pid" ] && kill -0 "$stub_pid" 2>/dev/null; then
		kill "$stub_pid" 2>/dev/null
		wait "$stub_pid" 2>/dev/null
	fi
	if [ -n "$relay_pid" ] && kill -0 "$relay_pid" 2>/dev/null; then
		kill "$relay_pid" 2>/dev/null
		wait "$relay_pid" 2>/dev/null
	fi
	if [ -n "$container" ] && docker ps -a --format '{{.Names}}' | grep -qx "$container"; then
		docker rm -f "$container" >/dev/null 2>&1
	fi
	if [ -n "${SIBILLA_SPIKE_KEEP:-}" ]; then
		echo "kept workdir: $tmp"
	else
		rm -rf "$tmp"
	fi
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

show_log() {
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
				SUPABASE_ACCESS_TOKEN="${CLI_TOKEN:-$token}" \
				SUPABASE_TELEMETRY_DISABLED=1 \
				DO_NOT_TRACK=1 \
				SUPABASE_NO_UPDATE_NOTIFIER=1 \
				${CLI_PROXY_ENV:-} \
				${CLI_DB_PASSWORD:-} \
				node "$tmp/cli/node_modules/supabase/dist/supabase.js" --profile "$profile" "$@"
	)
}

# Build the stub and the relay.
if ! (cd "$here/stub" && go build -o "$tmp/stub" .); then
	fail "setup" "stub does not build"
	exit 1
fi
if ! (cd "$here/relay" && go build -o "$tmp/relay" .); then
	fail "setup" "relay does not build"
	exit 1
fi

mkdir -p "$tmp/home" "$tmp/cli"
# Keeping the npm cache makes reruns take seconds instead of re-downloading the CLI.
npm_cache="${SIBILLA_CLI_NPM_CACHE:-$here/.npm-cache}"
mkdir -p "$npm_cache"

# Install the pinned CLI once; see verify.sh for why not `npx -y`.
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

# Start the Postgres container, unmodified, through its own entrypoint. The
# upstream compose file mounts no init scripts for the DB beyond what the image
# runs itself (self-hosted release v0.8.4 mounts only its own volume/*.sql).
container="sibilla-spike-db-$$"
if ! docker run -d --name "$container" \
	-e "POSTGRES_PASSWORD=$pg_password" \
	-p "127.0.0.1:$db_port_published:5432" \
	"$pg_image" >"$tmp/docker-run.log" 2>&1; then
	fail "setup" "docker could not start $pg_image: $(cat "$tmp/docker-run.log")"
	exit 1
fi

# Wait for the container to accept connections.
pg_ready=
for _ in $(seq 60); do
	if docker exec "$container" psql -U postgres -d postgres -qc 'select 1' >/dev/null 2>&1; then
		pg_ready=1
		break
	fi
	sleep 1
done
if [ -z "$pg_ready" ]; then
	fail "setup" "Postgres never became ready: $(docker logs "$container" 2>&1 | tail -5)"
	exit 1
fi

# Create the role the stub's login-role response names, so criterion D can
# actually authenticate with what the Management API hands out. The image
# gives supabase_admin SUPERUSER; postgres is not superuser here.
if ! docker exec "$container" psql -U supabase_admin -d postgres -qc \
	"create role $login_role login password '$login_password' superuser" \
	>"$tmp/create-role.log" 2>&1; then
	fail "setup" "could not create $login_role: $(cat "$tmp/create-role.log")"
	exit 1
fi
# The CLI steps any cli_login_* role down to postgres on connect.
if ! docker exec "$container" psql -U supabase_admin -d postgres -qc \
	"grant postgres to $login_role" >>"$tmp/create-role.log" 2>&1; then
	fail "setup" "could not grant postgres to $login_role: $(cat "$tmp/create-role.log")"
	exit 1
fi

# Start the stub and the relay.
"$tmp/stub" -addr "127.0.0.1:$stub_port" -token "$token" >"$tmp/stub.log" 2>"$tmp/stub.err" &
stub_pid=$!
sleep_for_stub=
for _ in $(seq 50); do
	grep -q "listening on" "$tmp/stub.err" 2>/dev/null && break
	sleep 0.1
done
if ! grep -q "listening on" "$tmp/stub.err" 2>/dev/null; then
	fail "setup" "stub never listened on 127.0.0.1:$stub_port ($(cat "$tmp/stub.err"))"
	exit 1
fi

"$tmp/relay" -addr 127.0.0.1:5432 -upstream "127.0.0.1:$db_port_published" \
	>"$tmp/relay.log" 2>"$tmp/relay.err" &
relay_pid=$!
for _ in $(seq 50); do
	grep -q "relay listening on" "$tmp/relay.err" 2>/dev/null && break
	sleep 0.1
done
if ! grep -q "relay listening on" "$tmp/relay.err" 2>/dev/null; then
	fail "setup" "relay never listened on 127.0.0.1:5432 ($(cat "$tmp/relay.err"))"
	exit 1
fi

# A shared project directory: link once, migrations below. The ref matches
# the stub's first fake project, so the CLI builds db.<ref>.sibilla.localhost.
work="proj-a"
ref="sibillafirstprojecta"
mkdir -p "$tmp/$work/supabase/migrations"
cat >"$tmp/$work/supabase/config.toml" <<'EOF'
[db.migrations]
schema_paths = []
EOF
cat >"$tmp/$work/supabase/migrations/20260101000000_a.sql" <<'EOF'
create table spike_part2 (id int primary key);
EOF

# The tenant host must not be probed by `link`; -idlstyle avoids Studio/etc.
link_out=$(run_cli "$work" link --project-ref "$ref" 2>"$tmp/link.err")
if [ $? -ne 0 ]; then
	fail "setup" "link exited non-zero: $(cat "$tmp/link.err")"
	show_log
	exit 1
fi

# A. db push with SUPABASE_DB_PASSWORD and one migration.
CLI_DB_PASSWORD="SUPABASE_DB_PASSWORD=$pg_password" \
	run_cli "$work" db push --remote --yes >"$tmp/push-a.out" 2>"$tmp/push-a.err"
status_a=$?
if [ "$status_a" -ne 0 ]; then
	fail "A" "db push with SUPABASE_DB_PASSWORD exited $status_a: $(cat "$tmp/push-a.err")"
	show_log
	show_relay_log
else
	table_a=$(docker exec "$container" psql -U supabase_admin -d postgres -tAc \
		"select count(*) from pg_tables where tablename = 'spike_part2'" 2>/dev/null)
	if [ "$(printf '%s' "$table_a" | tr -d '[:space:]')" != "1" ]; then
		fail "A" "push exited 0 but spike_part2 does not exist"
	else
		pass "A" "db push with SUPABASE_DB_PASSWORD exited 0 and spike_part2 exists"
	fi
fi

versions() {
	docker exec "$container" psql -U postgres -d postgres -tAc \
		"select count(*) from supabase_migrations.schema_migrations" 2>/dev/null | tr -d '[:space:]'
}

# B. A second push with no new file applies nothing.
versions_before=$(versions)
run_cli "$work" db push --remote --yes >"$tmp/push-b.out" 2>"$tmp/push-b.err"
status_b=$?
versions_after=$(versions)
if [ "$status_b" -ne 0 ]; then
	fail "B" "second db push exited $status_b: $(cat "$tmp/push-b.err")"
	show_log
elif [ "$versions_before" != "$versions_after" ]; then
	fail "B" "second push changed the migration table ($versions_before -> $versions_after)"
elif ! grep -qi "up to date" "$tmp/push-b.out" "$tmp/push-b.err"; then
	fail "B" "second push did not report the database as up to date"
else
	pass "B" "second db push exited 0 and applied nothing"
fi

# C. The relay must have logged the CLI's connections; print what it saw.
first_msgs=$(grep -c "first message:" "$tmp/relay.log" 2>/dev/null || printf 0)
if [ "$first_msgs" -eq 0 ]; then
	fail "C" "the relay logged no connection"
	show_relay_log
else
	kind=$(grep -o "first message: [^,]*" "$tmp/relay.log" | head -1)
	sni=$(grep -o "SNI: [^ ]*" "$tmp/relay.log" | head -1)
	printf 'PASS C: relay saw %s connection(s); %s; %s\n' "$first_msgs" "$kind" "${sni:-no SNI}"
fi

# D. Without a password, db push must go through POST /cli/login-role.
cat >"$tmp/$work/supabase/migrations/20260102000000_b.sql" <<'EOF'
create table spike_part2_second (id int primary key);
EOF
before_login=$(grep -c "POST /v1/projects/$ref/cli/login-role 201" "$tmp/stub.log")
run_cli "$work" db push --remote --yes >"$tmp/push-d.out" 2>"$tmp/push-d.err"
status_d=$?
after_login=$(grep -c "POST /v1/projects/$ref/cli/login-role 201" "$tmp/stub.log")
if [ "$status_d" -ne 0 ]; then
	fail "D" "db push without a password exited $status_d: $(cat "$tmp/push-d.err")"
	show_log
	show_relay_log
elif [ "$after_login" -le "$before_login" ]; then
	fail "D" "db push exited 0 but the stub saw no new cli/login-role call"
	show_log
else
	second_table=$(docker exec "$container" psql -U postgres -d postgres -tAc \
		"select count(*) from pg_tables where tablename = 'spike_part2_second'" 2>/dev/null | tr -d '[:space:]')
	if [ "$second_table" != "1" ]; then
		fail "D" "second migration applied through login-role but table missing"
	else
		pass "D" "db push without a password exited 0 through cli/login-role"
	fi
fi

# E. No unexpected Management API route.
if grep -q UNHANDLED "$tmp/stub.log"; then
	fail "E" "stub logged unhandled routes: $(grep UNHANDLED "$tmp/stub.log" | tr '\n' ';')"
	show_log
else
	pass "E" "stub logged no UNHANDLED route"
fi

# F. A behaves the same with the proxy at a closed port.
proxy_env="HTTPS_PROXY=http://127.0.0.1:9 HTTP_PROXY=http://127.0.0.1:9 NO_PROXY=localhost,127.0.0.1,.sibilla.localhost"
mkdir -p "$tmp/proxy-work/supabase/migrations"
cp "$tmp/$work/supabase/config.toml" "$tmp/proxy-work/supabase/"
# The proxy run targets the same database, so it needs the already-applied
# migrations on disk too, plus one new version it alone contributes.
cp "$tmp/$work"/supabase/migrations/*.sql "$tmp/proxy-work/supabase/migrations/"
cat >"$tmp/proxy-work/supabase/migrations/20260103000000_c.sql" <<'EOF'
create table spike_proxy (id int primary key);
EOF
CLI_PROXY_ENV="$proxy_env" run_cli proxy-work link --project-ref "$ref" >/dev/null 2>"$tmp/proxy-link.err"
if [ $? -ne 0 ] && ! grep -qE "db\.|connect|probe|dial tcp|ECONNREFUSED" "$tmp/proxy-link.err"; then
	fail "F" "link with the proxy closed failed for an unexpected reason: $(cat "$tmp/proxy-link.err")"
fi
CLI_PROXY_ENV="$proxy_env" CLI_DB_PASSWORD="SUPABASE_DB_PASSWORD=$pg_password" \
	run_cli proxy-work db push --remote --yes >"$tmp/push-f.out" 2>"$tmp/push-f.err"
status_f=$?
proxy_table=$(docker exec "$container" psql -U postgres -d postgres -tAc \
	"select count(*) from pg_tables where tablename = 'spike_proxy'" 2>/dev/null | tr -d '[:space:]')
if [ "$status_f" -ne 0 ]; then
	fail "F" "db push with the proxy at a closed port exited $status_f: $(cat "$tmp/push-f.err")"
elif [ "$proxy_table" != "1" ]; then
	fail "F" "db push with the proxy closed did not create spike_proxy"
else
	pass "F" "db push behaves the same with HTTPS_PROXY/HTTP_PROXY at a closed port"
fi

# G. Formatting and vet.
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
if (cd "$here/relay" && go vet ./...); then
	pass "I" "go vet passes in relay/"
else
	fail "I" "go vet failed in relay/"
fi

# What the relay saw, for the report.
echo
first_messages=$(grep -o "first message: [^,]*" "$tmp/relay.log" | sort -u | tr '\n' ' ')
snis=$(grep -o "SNI: .*" "$tmp/relay.log" | sort -u | tr '\n' ' ')
echo "relay first messages: ${first_messages:-none}"
echo "relay SNIs: ${snis:-none}"

echo
if [ "$failures" -ne 0 ]; then
	echo "$failures criterion(s) failed"
	exit 1
fi
echo "all criteria passed"

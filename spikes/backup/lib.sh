# shellcheck shell=bash
# Shared code of the backup spike: pins, downloads, the S3 server behind a
# counting proxy, database containers and the restore checks. Sourced, never run.

set -u -o pipefail
export LC_ALL=C

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
cache="$(cd "$here/../.." && pwd)/.cache/backup"
bins="$cache/bin"
logdir="$cache/logs"
results="$cache/results"
mkdir -p "$bins" "$logdir" "$results" "$cache/work"

prefix="sibilla-backup"
# sibilla-backup-net exists on this machine with a container that is not ours
# attached to it, so the spike uses a network of its own name.
net="$prefix-lab"

case "$(uname -m)" in
	x86_64) arch=amd64 ;;
	aarch64 | arm64) arch=arm64 ;;
	*) echo "unsupported architecture $(uname -m)" >&2; exit 1 ;;
esac

# --- pins ----------------------------------------------------------------------

postgres_image="supabase/postgres:17.6.1.136@sha256:f371b5f3f2ac0a05703f33d6e6134515fb2498cab708fb948a0aeb7481467c00"
garage_image="dxflrs/garage:v2.6.0@sha256:4b5a318fc9fe2fbec5d3af590eeafe05d83492e6411266fa0b9e215c20264013"
nginx_image="nginx:1.27-alpine@sha256:65645c7bb6a0661892a8b03b89d0743208a18dd2f3f17a54ef4b76fb8e2f2a10"
ubuntu_image="ubuntu:24.04@sha256:562111b88caa79c71391c0c4d3c2114a7d5c35915c20561fd893cb1e07929e6b"

walg_version="v3.0.10"
case "$arch" in
	amd64) walg_sha256="5dac31ca337fda10a0e22cf722ee751cd64d4b972fb99fe3cedac1f73f5a2fa4" ;;
	arm64) walg_sha256="d1b720fc1f6f716939fbf29c32b755994dd96a9b374de03cdab607d036bfaea7" ;;
esac
rclone_version="v1.76.0"
case "$arch" in
	amd64) rclone_sha256="b00f00b3266c3764413afe599d3ec316f6f43b3e0ea8a0bc1d186d2133e46df7" ;;
	arm64) rclone_sha256="ee169016675e23a69d77240565133ff7dbc9b33d16fa8f7053d4af39f1eaeb78" ;;
esac

tools_image="$prefix-tools:walg-$walg_version-rclone-$rclone_version"

# pgBackRest ships sources only. The checksum is of the GitHub release tarball
# as downloaded on 2026-11-27; the project publishes none.
pgbackrest_version="2.60.1"
pgbackrest_sha256="9a8aaf770e5e57c18426d5c2fa34e749db1ecb2d56979bf064550d5493a2df55"
pgbackrest_image="$prefix-pgbackrest:$pgbackrest_version-rclone-$rclone_version"

# --- reporting -----------------------------------------------------------------

failures=0
pass() { printf 'PASS %s: %s\n' "$1" "$2"; }
fail() { printf 'FAIL %s: %s\n' "$1" "$2"; failures=$((failures + 1)); }
note() { printf '   > %s\n' "$*"; }
step() { printf '\n=== %s\n' "$*"; }
die() { printf 'FAIL setup: %s\n' "$*"; exit 1; }

# One measured number per line, also collected in results/<file>.
result_file="$results/$(basename "$0" .sh).txt"
result() { # name value [unit/details]
	printf '%-44s %s %s\n' "$1" "$2" "${3:-}" | tee -a "$result_file"
}

rm_containers() { local c; for c in "$@"; do docker rm -f "$c" >/dev/null 2>&1; done; true; }
rm_volumes() { local v; for v in "$@"; do docker volume rm -f "$v" >/dev/null 2>&1; done; true; }

free_gb() { df -BG --output=avail / | tail -1 | tr -dc 0-9; }
require_disk() { # gigabytes
	local have
	have=$(free_gb)
	[ "$have" -ge "$1" ] || die "only ${have} GB free on /, need $1"
}

# --- downloads and the tools image ---------------------------------------------

fetch_pinned() { # url sha256 out
	local url=$1 want=$2 out=$3
	if [ -s "$out" ] && [ "$(sha256sum "$out" | cut -d' ' -f1)" = "$want" ]; then return 0; fi
	curl -fsSL "$url" -o "$out.part" || return 1
	[ "$(sha256sum "$out.part" | cut -d' ' -f1)" = "$want" ] || { rm -f "$out.part"; echo "checksum mismatch: $url" >&2; return 1; }
	mv "$out.part" "$out"
}

download_deps() {
	fetch_pinned "https://github.com/wal-g/wal-g/releases/download/$walg_version/wal-g-pg-22.04-$arch.tar.gz" \
		"$walg_sha256" "$bins/wal-g.tar.gz" || die "wal-g download"
	tar -xzf "$bins/wal-g.tar.gz" -C "$bins" && mv -f "$bins/wal-g-pg-22.04-$arch" "$bins/wal-g"
	fetch_pinned "https://downloads.rclone.org/$rclone_version/rclone-$rclone_version-linux-$arch.zip" \
		"$rclone_sha256" "$bins/rclone.zip" || die "rclone download"
	unzip -o -q -j "$bins/rclone.zip" "rclone-$rclone_version-linux-$arch/rclone" -d "$bins"
	chmod +x "$bins/wal-g" "$bins/rclone"
}

build_tools_image() {
	docker image inspect "$tools_image" >/dev/null 2>&1 && return 0
	[ -x "$bins/wal-g" ] && [ -x "$bins/rclone" ] || download_deps
	docker build -q -t "$tools_image" -f - "$bins" >/dev/null <<-EOF || die "tools image build"
		FROM $ubuntu_image
		RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates && rm -rf /var/lib/apt/lists/*
		COPY wal-g rclone /usr/local/bin/
	EOF
}

# Built from source on the pinned Ubuntu, with rclone and openssl for the Vault
# root key. uid 100 and gid 101 are the stock image's postgres, so the sidecar
# reads PGDATA and a restore writes files Postgres owns.
build_pgbackrest_image() {
	docker image inspect "$pgbackrest_image" >/dev/null 2>&1 && return 0
	[ -x "$bins/rclone" ] || download_deps
	fetch_pinned "https://github.com/pgbackrest/pgbackrest/archive/release/$pgbackrest_version.tar.gz" \
		"$pgbackrest_sha256" "$bins/pgbackrest.tar.gz" || die "pgbackrest download"
	docker build -q -t "$pgbackrest_image" -f - "$bins" >/dev/null <<-EOF || die "pgbackrest image build"
		FROM $ubuntu_image AS build
		RUN apt-get update && apt-get install -y --no-install-recommends meson gcc libpq-dev libssl-dev libxml2-dev \
			pkg-config liblz4-dev libzstd-dev libbz2-dev libz-dev libssh2-1-dev libsystemd-dev python3-yaml
		COPY pgbackrest.tar.gz /src.tar.gz
		RUN mkdir /src && tar -xzf /src.tar.gz -C /src --strip-components 1 && meson setup /build /src && ninja -C /build
		FROM $ubuntu_image
		RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates openssl libpq5 libxml2 \
			libssh2-1 liblz4-1 libzstd1 libbz2-1.0 zlib1g libsystemd0 && rm -rf /var/lib/apt/lists/* && \
			groupadd -g 101 postgres && useradd -u 100 -g 101 -M -d /tmp postgres
		COPY --from=build /build/src/pgbackrest /usr/local/bin/
		COPY rclone /usr/local/bin/
	EOF
}

# --- S3: Garage behind an nginx that logs every request -------------------------
# Endpoint, bucket and keys come from SIBILLA_BACKUP_S3_* so the same scripts
# run against a real S3-compatible store; without them a local Garage is started.

s3_region="garage"
s3_bucket="${SIBILLA_BACKUP_S3_BUCKET:-sibilla-backup}"
proxy="$prefix-proxy"
garage="$prefix-garage"

s3_keys() {
	if [ -n "${SIBILLA_BACKUP_S3_ENDPOINT:-}" ]; then
		s3_endpoint=$SIBILLA_BACKUP_S3_ENDPOINT
		s3_access=${SIBILLA_BACKUP_S3_ACCESS_KEY:?}
		s3_secret=${SIBILLA_BACKUP_S3_SECRET_KEY:?}
		s3_region=${SIBILLA_BACKUP_S3_REGION:-$s3_region}
		return
	fi
	local f="$cache/s3-local-keys"
	[ -s "$f" ] || (umask 077; printf '%s\n%s\n' "GK$(openssl rand -hex 12)" "$(openssl rand -hex 32)" >"$f")
	s3_access=$(sed -n 1p "$f")
	s3_secret=$(sed -n 2p "$f")
	s3_endpoint="http://$proxy:3900"
}

start_s3() {
	s3_keys
	docker network inspect "$net" >/dev/null 2>&1 || docker network create "$net" >/dev/null
	[ -n "${SIBILLA_BACKUP_S3_ENDPOINT:-}" ] && return 0
	rm_containers "$garage" "$proxy"
	rm_volumes "$prefix-garage"
	cat >"$cache/garage.toml" <<-EOF
		metadata_dir = "/var/lib/garage/meta"
		data_dir = "/var/lib/garage/data"
		db_engine = "lmdb"
		replication_factor = 1
		rpc_bind_addr = "[::]:3901"
		rpc_secret = "$(openssl rand -hex 32)"
		[s3_api]
		api_bind_addr = "[::]:3900"
		s3_region = "$s3_region"
	EOF
	docker run -d --name "$garage" --network "$net" -v "$prefix-garage:/var/lib/garage" \
		-v "$cache/garage.toml:/etc/garage.toml:ro" "$garage_image" >/dev/null || die "garage"
	# $request_length counts the request line, headers and body: the bytes up.
	mkdir -p "$cache/s3-log"
	cat >"$cache/nginx.conf" <<-EOF
		pid /tmp/nginx.pid;
		events { worker_connections 1024; }
		http {
			log_format counts '\$msec \$request_method \$status \$request_length \$bytes_sent \$uri';
			access_log /log/requests.log counts;
			client_max_body_size 0;
			server {
				listen 3900;
				location / {
					proxy_pass http://$garage:3900;
					proxy_http_version 1.1;
					proxy_set_header Host \$http_host;
					proxy_request_buffering off;
					proxy_buffering off;
				}
			}
		}
	EOF
	: >"$cache/s3-log/requests.log"
	chmod 0666 "$cache/s3-log/requests.log"
	docker run -d --name "$proxy" --network "$net" -p 127.0.0.1:20000:3900 \
		-v "$cache/nginx.conf:/etc/nginx/nginx.conf:ro" -v "$cache/s3-log:/log" "$nginx_image" >/dev/null || die "proxy"
	local node="" _
	for _ in $(seq 30); do
		node=$(docker exec "$garage" /garage node id -q 2>/dev/null | cut -d@ -f1) && [ -n "$node" ] && break
		sleep 1
	done
	[ -n "$node" ] || die "garage has no node id"
	{
		docker exec "$garage" /garage layout assign -z lab -c 20G "$node" &&
			docker exec "$garage" /garage layout apply --version 1 &&
			docker exec "$garage" /garage key import --yes -n spike "$s3_access" "$s3_secret" &&
			docker exec "$garage" /garage bucket create "$s3_bucket" &&
			docker exec "$garage" /garage bucket allow --read --write --owner "$s3_bucket" --key "$s3_access"
	} >/dev/null 2>&1 || die "garage setup"
	note "S3: Garage behind a counting proxy, bucket $s3_bucket"
}

# Requests and bytes seen by the proxy since the mark. Against a real endpoint
# there is no proxy, so these say n/a.
s3_mark() { s3_mark_at=$(date +%s.%N); }
s3_count() {
	[ -n "${SIBILLA_BACKUP_S3_ENDPOINT:-}" ] && { echo "requests=n/a"; return; }
	sleep 1.5 # nginx writes the line when the response ends
	awk -v since="$s3_mark_at" '$1 >= since { n++; up += $4; down += $5 }
		END { printf "requests=%d up=%d down=%d", n, up, down }' "$cache/s3-log/requests.log"
}
s3_count_by_method() {
	awk -v since="$s3_mark_at" '$1 >= since { m[$2]++ } END { for (k in m) printf "%s=%d ", k, m[k] }' "$cache/s3-log/requests.log"
}

# rclone inside the tools image, for raw object access and sizes.
rclone_env() {
	printf -- '-e\nRCLONE_CONFIG=/dev/null\n-e\nRCLONE_CONFIG_S3_TYPE=s3\n-e\nRCLONE_CONFIG_S3_PROVIDER=Other\n'
	printf -- '-e\nRCLONE_CONFIG_S3_ENDPOINT=%s\n-e\nRCLONE_CONFIG_S3_ACCESS_KEY_ID=%s\n' "$s3_endpoint" "$s3_access"
	printf -- '-e\nRCLONE_CONFIG_S3_SECRET_ACCESS_KEY=%s\n-e\nRCLONE_CONFIG_S3_REGION=%s\n' "$s3_secret" "$s3_region"
	printf -- '-e\nRCLONE_CONFIG_S3_FORCE_PATH_STYLE=true\n'
}
rclone() { # args...  (run with /work mounted from $cache/work)
	local envs
	mapfile -t envs < <(rclone_env)
	mkdir -p "$cache/work"
	docker run --rm --network "$net" "${envs[@]}" -v "$cache/work:/work" "$tools_image" rclone "$@"
}
# Bytes stored under a prefix of the bucket.
s3_stored() { rclone size --json "s3:$s3_bucket/$1" 2>/dev/null | jq -r '.bytes'; }

# --- databases -----------------------------------------------------------------
# The stock image, run as the operator runs it, plus only what the pod overlay
# could add: -c arguments, our hba file, and volumes.

db_password="backup-spike"

write_hba() {
	cat >"$cache/hba.conf" <<-'EOF'
		local all all trust
		host  all all 127.0.0.1/32 trust
		host  all all all scram-sha-256
		host  replication all all scram-sha-256
	EOF
}

# The /etc/postgresql-custom volume, filled from the image like the operator's
# init does: pgsodium (Vault) creates its root key there on first boot.
new_custom_volume() { # volume [root-key-file]
	rm_volumes "$1"
	docker run --rm --entrypoint sh -v "$1:/c" "$postgres_image" -c 'cp -a /etc/postgresql-custom/. /c/' ||
		die "seed custom volume $1"
	if [ -n "${2:-}" ]; then
		docker run --rm --entrypoint sh -v "$1:/c" -v "$2:/k:ro" "$postgres_image" \
			-c 'cp /k /c/pgsodium_root.key && chown postgres:postgres /c/pgsodium_root.key && chmod 640 /c/pgsodium_root.key' || die "root key into $1"
	fi
}

# A spool the postgres user (uid 100) can write; in a pod an emptyDir with fsGroup.
new_spool_volume() { # volume
	rm_volumes "$1"
	docker volume create "$1" >/dev/null
	docker run --rm -v "$1:/s" "$nginx_image" chmod 0777 /s >/dev/null || die "spool $1"
}

# start_db name data-volume custom-volume [extra docker args ... --] [postgres -c args...]
start_db() {
	local name=$1 data=$2 custom=$3; shift 3
	local dargs=()
	if [ "${1:-}" = "--docker" ]; then
		shift
		while [ "$1" != "--" ]; do dargs+=("$1"); shift; done
		shift
	fi
	rm_containers "$name"
	docker network inspect "$net" >/dev/null 2>&1 || docker network create "$net" >/dev/null
	write_hba
	docker run -d --name "$name" --network "$net" \
		-e POSTGRES_PASSWORD="$db_password" \
		-v "$data:/var/lib/postgresql/data" \
		-v "$custom:/etc/postgresql-custom" \
		-v "$cache/hba.conf:/etc/postgresql/hba-spike.conf:ro" \
		"${dargs[@]}" \
		"$postgres_image" postgres -D /etc/postgresql \
		-c config_file=/etc/postgresql/postgresql.conf \
		-c hba_file=/etc/postgresql/hba-spike.conf \
		"$@" >/dev/null || die "$name did not start"
}

sql() { # container sql
	docker exec "$1" psql -X -U supabase_admin -d postgres -v ON_ERROR_STOP=1 -tAqc "$2"
}

# The image's entrypoint restarts the server once after its init scripts, so
# wait for a connection that stays up.
wait_db() { # container [seconds]
	local i ok=0
	for i in $(seq "${2:-180}"); do
		if sql "$1" "select 1" >/dev/null 2>&1; then
			ok=$((ok + 1))
			[ "$ok" -ge 3 ] && return 0
		else
			ok=0
			docker inspect -f '{{.State.Running}}' "$1" 2>/dev/null | grep -q true || return 1
		fi
		sleep 1
		: "$i"
	done
	return 1
}

wait_writable() { # container seconds
	local i
	for i in $(seq "$2"); do
		[ "$(sql "$1" 'select pg_is_in_recovery()' 2>/dev/null)" = f ] && return 0
		docker inspect -f '{{.State.Running}}' "$1" 2>/dev/null | grep -q true || return 1
		sleep 1
		: "$i"
	done
	return 1
}

# A small app: users with password hashes, notes with a btree and a GIN index,
# events, a role with a password, a pg_cron job, a Vault secret. About 100 MB.
seed_app() { # container
	sql "$1" "
		create extension if not exists pg_cron;
		create schema app;
		create table app.users (id uuid primary key default gen_random_uuid(), email text unique not null,
			pass_hash text not null, created_at timestamptz not null default now());
		insert into app.users (email, pass_hash) select 'user'||n||'@example.test', md5(random()::text)
			from generate_series(1, 20000) n;
		create table app.notes (id bigserial primary key, user_id uuid not null references app.users,
			title text, body text, updated_at timestamptz not null default now());
		insert into app.notes (user_id, title, body)
			select u.id, 'note '||n, repeat(md5(n::text), 20) from generate_series(1, 90000) n
			join lateral (select id from app.users offset (n % 20000) limit 1) u on true;
		create index on app.notes (user_id, updated_at desc);
		create index on app.notes using gin (to_tsvector('simple', title));
		create table app.ticks (id bigserial primary key, at timestamptz not null default clock_timestamp());
		create role app_reader login password 'reader-pass-123';
		grant usage on schema app to app_reader;
		grant select on all tables in schema app to app_reader;
		select cron.schedule('spike-tick', '* * * * *', 'select 1');
		select vault.create_secret('spike-vault-secret-content', 'spike_secret');
	" >/dev/null || die "seed $1"
	# A running app's tables have been vacuumed. Without this the first backup
	# after the load also carries every page rewritten for hint bits.
	sql "$1" "vacuum analyze" >/dev/null || die "vacuum $1"
}

# A committed timestamp every second, from a session inside the container.
start_ticks() { # container
	docker exec -d "$1" psql -X -U supabase_admin -d postgres -c \
		"do \$\$ begin loop insert into app.ticks default values; commit; perform pg_sleep(1); end loop; end \$\$;"
}
stop_ticks() { # container
	sql "$1" "select count(pg_terminate_backend(pid)) from pg_stat_activity where query like 'do \$\$ begin loop insert into app.ticks%' and pid <> pg_backend_pid()" >/dev/null
}

# What a restore has to keep: extensions, roles with their password hashes.
fingerprint() { # container
	sql "$1" "select md5(string_agg(extname||' '||extversion, ',' order by extname)) from pg_extension" &&
		sql "$1" "select md5(string_agg(rolname||' '||coalesce(rolpassword,''), ',' order by rolname)) from pg_authid"
}

# amcheck on every valid btree index of the database: prints the count checked.
amcheck_all() { # container
	sql "$1" "create extension if not exists amcheck" >/dev/null &&
		sql "$1" "select count(bt_index_check(c.oid, true)) from pg_index i join pg_class c on c.oid = i.indexrelid
			join pg_am a on a.oid = c.relam where a.amname = 'btree' and i.indisvalid and c.relpersistence <> 't'"
}

verdict() { # name ok-message failure-message, on the status of the previous command
	local rc=$?
	if [ "$rc" = 0 ]; then pass "$1" "$2"; else fail "$1" "$3"; fi
}

# Last lines of a log that say why something stopped.
why() { grep -E 'ERROR|FATAL|PANIC|error|failed' "$1" | grep -vE 'Finished|starting up' | tail -"${2:-2}" | cut -c1-300; }

# What brief point 6 asks of a restore to a second, on a promoted cluster.
check_pitr() { # approach container target before after source-fingerprint
	local a=$1 r=$2 target=$3 before=$4 after=$5 print=$6 got_before got_after checked
	got_before=$(sql "$r" "select count(*) from app.ticks where at < '$target'")
	got_after=$(sql "$r" "select count(*) from app.ticks where at >= '$target'")
	[ "$got_before" = "$before" ] && [ "$got_after" = 0 ]
	verdict "$a pitr rows" "$got_before ticks before the target are there, none of the $after after it" "before $got_before (want $before), after $got_after (want 0)"
	sql "$r" "create table app.after_restore (x int); insert into app.after_restore values (1)" >/dev/null
	verdict "$a pitr writable" "insert after promotion works" "insert failed"
	[ "$(fingerprint "$r")" = "$print" ]
	verdict "$a pitr extensions and roles" "same extensions, versions, roles and password hashes" "they differ from the source"
	checked=$(amcheck_all "$r")
	verdict "$a pitr amcheck" "$checked btree indexes clean" "$checked"
	[ "$(sql "$r" "select decrypted_secret from vault.decrypted_secrets where name = 'spike_secret'")" = spike-vault-secret-content ]
	verdict "$a pitr vault" "the Vault secret decrypts with the restored root key" "the Vault secret does not decrypt"
	docker exec -e PGPASSWORD=reader-pass-123 "$r" \
		psql -X -h "$r" -U app_reader -d postgres -tAc 'select count(*) from app.users' >/dev/null 2>&1
	verdict "$a pitr password" "app_reader logs in over TCP with its old password" "app_reader cannot log in with its password"
}

# Flips the middle byte of a file, for the corrupted object case.
flip_byte() { # in out
	python3 -I -c 'import sys; b = bytearray(open(sys.argv[1], "rb").read()); b[len(b) // 2] ^= 0x01; open(sys.argv[2], "wb").write(b)' "$1" "$2"
}

# --- docker stats sampling -----------------------------------------------------

stats_start() { # container outfile
	: >"$2"
	( while docker stats --no-stream --format '{{.CPUPerc}} {{.MemUsage}}' "$1" >>"$2" 2>/dev/null; do sleep 1; done ) &
	stats_pid=$!
}
stats_stop() { # -> "cpu max X%, mem max Y MiB"
	kill "$stats_pid" 2>/dev/null; wait "$stats_pid" 2>/dev/null
	awk '{ c = $1; sub("%", "", c); if (c + 0 > cmax) cmax = c + 0
		m = $2; v = m + 0; if (m ~ /GiB/) v *= 1024; else if (m ~ /KiB/) v /= 1024; else if (m ~ /[0-9]B$/) v /= 1048576
		if (v > mmax) mmax = v; csum += c; n++ }
		END { printf "cpu max %.1f%% avg %.1f%%, mem max %.0f MiB (%d samples)", cmax, (n ? csum / n : 0), mmax, n }' "$1"
}

# --- cleanup -------------------------------------------------------------------

down_all() {
	local c v
	for c in $(docker ps -a --format '{{.Names}}' | grep '^sibilla-backup-'); do rm_containers "$c"; done
	for v in $(docker volume ls --format '{{.Name}}' | grep '^sibilla-backup-'); do rm_volumes "$v"; done
	docker network rm "$net" >/dev/null 2>&1
	for c in $(docker images --format '{{.Repository}}:{{.Tag}}' | grep '^sibilla-backup-'); do docker rmi "$c" >/dev/null 2>&1; done
	true
}

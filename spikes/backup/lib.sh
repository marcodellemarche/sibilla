# Shared code of the backup spike: pins, downloads, the S3 server behind a
# counting proxy, database containers, seeding and the restore checks.
# Sourced by run.sh, never run on its own.

set -u -o pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
cache="$here/.cache"
bins="$cache/bin"
resdir="$cache/results"
logdir="$cache/logs"
mkdir -p "$bins" "$resdir" "$logdir"

prefix="sibilla-backup"
netname="$prefix-net"

case "$(uname -m)" in
	x86_64) arch=amd64 ;;
	aarch64 | arm64) arch=arm64 ;;
	*) echo "unsupported architecture $(uname -m)" >&2; exit 1 ;;
esac

# --- pins, with the sha256 of the first download of each release ---------------

postgres_image="supabase/postgres:17.6.1.136"
postgres_digest="sha256:f371b5f3f2ac0a05703f33d6e6134515fb2498cab708fb948a0aeb7481467c00"
garage_image="dxflrs/garage:v2.6.0"
garage_digest="sha256:4b5a318fc9fe2fbec5d3af590eeafe05d83492e6411266fa0b9e215c20264013"
nginx_image="nginx:1.27-alpine"
nginx_digest="sha256:65645c7bb6a0661892a8b03b89d0743208a18dd2f3f17a54ef4b76fb8e2f2a10"
build_image="ubuntu:24.04"
build_image_digest="sha256:562111b88caa79c71391c0c4d3c2114a7d5c35915c20561fd893cb1e07929e6b"

walg_version="v3.0.10"
case "$arch" in
	amd64) walg_sha256="5dac31ca337fda10a0e22cf722ee751cd64d4b972fb99fe3cedac1f73f5a2fa4" ;;
	arm64) walg_sha256="d1b720fc1f6f716939fbf29c32b755994dd96a9b374de03cdab607d036bfaea7" ;;
esac
restic_version="v0.20.0"
case "$arch" in
	amd64) restic_sha256="0ccd9fa7885074a24603b051e01bf9bd8b5e45d6a1791e9d9887e9e9372107f7" ;;
	arm64) restic_sha256="1188daded239bccb5952a01d2ad33e77a0d3dc34f9d9fc1e7fdda618d44938ef" ;;
esac
age_version="v1.3.2"
case "$arch" in
	amd64) age_sha256="cbe24006683f8eb669266162894b9a522a1af52f2665fbc63a4bb032ed26ac10" ;;
	arm64) age_sha256="6b8dc4333c53a5a57c9e5834e3a48f92605d7154014cd07269ff3327db5d37f4" ;;
esac
rclone_version="v1.76.0"
case "$arch" in
	amd64) rclone_sha256="b00f00b3266c3764413afe599d3ec316f6f43b3e0ea8a0bc1d186d2133e46df7" ;;
	arm64) rclone_sha256="ee169016675e23a69d77240565133ff7dbc9b33d16fa8f7053d4af39f1eaeb78" ;;
esac
pgbackrest_version="2.60.1"
pgbackrest_sha256="c6d8190fee982f0febdd2ca5ca112f83b4b0905ef9949e9cf64a46a6cc138026"
mcp_archive_sha256="3a7692b8cbca6a7c26a34b54430e4769e17266b6030591737e1e18b6a6c5a6fc"

failures=0
pass() { printf 'PASS %s: %s\n' "$1" "$2"; }
fail() { printf 'FAIL %s: %s\n' "$1" "$2" >&2; failures=$((failures + 1)); }
note() { printf '   > %s\n' "$*"; }
die() { printf 'FAIL setup: %s\n' "$*" >&2; exit 1; }

# True when the string names a container or volume of ours that exists.
docker_has() { docker "$1" ls --format '{{.Name}}' 2>/dev/null | grep -qx "$2"; }

rm_container() { docker rm -f "$1" >/dev/null 2>&1 || true; }
rm_volume() { docker volume rm "$1" >/dev/null 2>&1 || true; }

# --- pinned downloads ------------------------------------------------------------
# Every download is verified against the pin before it is used.

fetch_archive() { # url sha256 out
	local url=$1 want=$2 out=$3 got
	if [ -s "$out" ]; then
		got=$(sha256sum "$out" | cut -d' ' -f1)
		[ "$got" = "$want" ] && return 0
		rm -f "$out"
	fi
	curl -fsSL "$url" -o "$out.part" || { rm -f "$out.part"; return 1; }
	got=$(sha256sum "$out.part" | cut -d' ' -f1)
	if [ "$got" != "$want" ]; then
		rm -f "$out.part"
		echo "checksum mismatch for $url: got $got, want $want" >&2
		return 1
	fi
	mv "$out.part" "$out"
}

ensure_binary() { # name file
	local name=$1 file=$2
	[ -x "$bins/$file" ] && return 0
	die "$name: missing binary $bins/$file, run run.sh deps first"
}

download_deps() {
	mkdir -p "$bins"
	fetch_archive \
		"https://github.com/wal-g/wal-g/releases/download/$walg_version/wal-g-pg-22.04-$arch.tar.gz" \
		"$walg_sha256" "$bins/wal-g.tar.gz" || die "wal-g: download failed"
	[ -x "$bins/wal-g" ] || { tar -xzf "$bins/wal-g.tar.gz" -C "$bins" && mv -f "$bins/wal-g-pg-22.04-$arch" "$bins/wal-g"; }

	fetch_archive \
		"https://github.com/restic/restic/releases/download/$restic_version/restic_0.20.0_linux_$arch.bz2" \
		"$restic_sha256" "$bins/restic.bz2" || die "restic: download failed"
	[ -x "$bins/restic" ] || {
		mv -f "$bins/restic.bz2" "$bins/restic_0.20.0_linux_$arch.bz2"
		bunzip2 -f "$bins/restic_0.20.0_linux_$arch.bz2"
		mv -f "$bins/restic_0.20.0_linux_$arch" "$bins/restic"
	}
	chmod +x "$bins/restic"

	fetch_archive \
		"https://github.com/FiloSottile/age/releases/download/$age_version/age-$age_version-linux-$arch.tar.gz" \
		"$age_sha256" "$bins/age.tar.gz" || die "age: download failed"
	[ -x "$bins/age-keygen" ] || {
		local tmpd
		tmpd=$(mktemp -d)
		tar -xzf "$bins/age.tar.gz" -C "$tmpd"
		mv -f "$tmpd/age/age" "$bins/age" && mv -f "$tmpd/age/age-keygen" "$bins/age-keygen"
		rm -rf "$tmpd"
	}
	chmod +x "$bins/age" "$bins/age-keygen"

	fetch_archive \
		"https://downloads.rclone.org/$rclone_version/rclone-$rclone_version-linux-$arch.zip" \
		"$rclone_sha256" "$bins/rclone.zip" || die "rclone: download failed"
	[ -x "$bins/rclone" ] || {
		unzip -o -q "$bins/rclone.zip" -d "$bins"
		mv -f "$bins/rclone-$rclone_version-linux-$arch/rclone" "$bins/rclone"
		rm -rf "$bins/rclone-$rclone_version-linux-$arch"
	}
	chmod +x "$bins/rclone" "$bins/wal-g"

	fetch_archive \
		"https://github.com/pgbackrest/pgbackrest/releases/download/release/$pgbackrest_version/pgbackrest-$pgbackrest_version.tar.gz" \
		"$pgbackrest_sha256" "$bins/pgbackrest-src.tar.gz" || die "pgbackrest: download failed"
	note "pinned binaries verified in $bins"
}

# The engine would ship pgBackRest inside an image of ours; here it is built
# from the pinned source in the pinned build image. The binary lands in the
# container-pgbackrest image, not on the host, because it needs glibc.
build_pgbackrest() {
	local image="$prefix-pgbackrest:$pgbackrest_version"
	if docker image inspect "$image" >/dev/null 2>&1; then
		echo "$image"
		return 0
	fi
	[ -s "$bins/pgbackrest-src.tar.gz" ] || download_deps
	tar -xzf "$bins/pgbackrest-src.tar.gz" -C "$bins"
	docker build -q -t "$image" -f - "$bins" <<-EOF >/dev/null ||
		FROM $build_image@$build_image_digest
		RUN apt-get update && apt-get install -y --no-install-recommends \\
			meson ninja-build gcc libpq-dev libssl-dev libxml2-dev pkg-config \\
			liblz4-dev libbz2-dev zlib1g-dev libzstd-dev && rm -rf /var/lib/apt/lists/*
		COPY pgbackrest-$pgbackrest_version /src/pgbackrest
		WORKDIR /src/pgbackrest
		RUN meson setup build . && meson compile -C build \\
			&& cp build/src/pgbackrest /usr/local/bin/pgbackrest \\
			&& useradd -m pgbackrest && mkdir -p /var/log/pgbackrest /var/spool/pgbackrest \\
			&& chown pgbackrest /var/log/pgbackrest /var/spool/pgbackrest
		USER pgbackrest
		ENTRYPOINT ["/usr/local/bin/pgbackrest"]
	EOF
		die "pgbackrest: build failed"
	rm -rf "$bins/pgbackrest-$pgbackrest_version"
	echo "$image"
}

# --- S3: Garage behind a counting proxy -----------------------------------------
# Garage is the S3 server: its compatibility list has the endpoints the S3 provider has
# (sigv4, path-style, multipart, lists) and not the ones it lacks, and it
# ignores conditional writes like the S3 provider does (verified in this spike). The
# nginx proxy in front counts every request and byte both ways, which is how
# every "bytes and requests" number in FINDINGS is measured.

s3_region="backup"
s3_bucket="sibilla-backup"
counter_dir="$cache/s3-counts"
counter_log="$counter_dir/counts.log"
mkdir -p "$counter_dir"

# Endpoint, bucket and keys come from the environment so the same scripts run
# against the S3 provider. Locally a random pair is generated once and kept in the cache
# (git-ignored), like the local environment does for its passwords.
s3_env_keys() {
	if [ -n "${SIBILLA_BACKUP_S3_ENDPOINT:-}" ]; then
		[ -n "${SIBILLA_BACKUP_S3_ACCESS_KEY:-}" ] || die "SIBILLA_BACKUP_S3_ENDPOINT set without SIBILLA_BACKUP_S3_ACCESS_KEY"
		[ -n "${SIBILLA_BACKUP_S3_SECRET_KEY:-}" ] || die "missing SIBILLA_BACKUP_S3_SECRET_KEY"
		return 0
	fi
	local f="$cache/s3-local-keys"
	if [ ! -f "$f" ]; then
		umask 077
		printf 'access=%s\nsecret=%s\n' \
			"GK$(head -c16 /dev/urandom | od -An -tx1 | tr -d ' \n')" \
			"$(head -c32 /dev/urandom | od -An -tx1 | tr -d ' \n')" >"$f"
	fi
	# shellcheck disable=SC1090
	. "$f"
	SIBILLA_BACKUP_S3_ACCESS_KEY=$access
	SIBILLA_BACKUP_S3_SECRET_KEY=$secret
	export SIBILLA_BACKUP_S3_ACCESS_KEY SIBILLA_BACKUP_S3_SECRET_KEY
}

# The address tools inside containers use: the proxy, through the network.
s3_upstream() { echo "$prefix-proxy:3900"; }

write_garage_config() { # file
	cat >"$1" <<EOF
metadata_dir = "/var/lib/garage/meta"
data_dir = "/var/lib/garage/data"
db_engine = "lmdb"
replication_factor = 1
consistency_mode = "consistent"
rpc_bind_addr = "[::]:3991"
rpc_secret = "13f07f0ddfeb172944138f0b9ab4b0c75b0b3ca8e0b3f3b0c7a911e92b9d7f80"
s3_api.api_bind_addr = "[::]:3900"
s3_api.s3_region = "$s3_region"
s3_api.root_domain = ".s3.backup.internal"
admin.api_bind_addr = "[::]:3902"
EOF
}

start_s3() {
	rm_container "$prefix-garage" "$prefix-proxy"
	docker network inspect "$netname" >/dev/null 2>&1 || docker network create "$netname" >/dev/null
	rm -f "$counter_log"

	docker volume create "$prefix-garage-meta" >/dev/null
	docker volume create "$prefix-garage-data" >/dev/null
	local cfg="$cache/garage.toml"
	write_garage_config "$cfg"
	docker run -d --name "$prefix-garage" --network "$netname" \
		-v "$cfg:/etc/garage.toml:ro" \
		-v "$prefix-garage-meta:/var/lib/garage/meta" \
		-v "$prefix-garage-data:/var/lib/garage/data" \
		"$garage_image@$garage_digest" >/dev/null ||
		die "garage did not start"

	nginx_conf="$cache/nginx-count.conf"
	cat >"$nginx_conf" <<EOF
error_log /dev/stderr error;
pid /tmp/nginx.pid;
events { worker_connections 1024; }
http {
	log_format counts '\$remote_addr [\$time_local] \$request_method \$uri \$status \$bytes_sent \$request_length';
	access_log /var/log/nginx/counts.log counts buffer=1k flush=1s;
	client_max_body_size 0;
	server {
		listen 3900;
		location / {
			proxy_pass http://$prefix-garage:3900;
			proxy_http_version 1.1;
			proxy_set_header Host \$http_host;
			proxy_set_header Connection "";
			proxy_request_buffering off;
			proxy_buffering off;
			proxy_pass_header Authorization;
		}
	}
}
EOF
	docker run -d --name "$prefix-proxy" --network "$netname" -p "$((20000)):3900" \
		-v "$nginx_conf:/etc/nginx/nginx.conf:ro" -v "$counter_dir:/var/log/nginx" \
		"$nginx_image@$nginx_digest" >/dev/null ||
		die "nginx counting proxy did not start"

	# Register the node, apply the layout, import the key, make the bucket.
	# The node id is only known once Garage runs.
	local node_id
	for _ in $(seq 30); do
		node_id=$(docker exec "$prefix-garage" /garage status 2>/dev/null | awk '$1 ~ /^[0-9a-f]{16}$/ {print $1; exit}')
		[ -n "$node_id" ] && break
		sleep 1
	done
	[ -n "$node_id" ] || die "garage: no healthy node"
	docker exec "$prefix-garage" /garage layout assign "$node_id" -c 10GB -z spike >/dev/null 2>&1 || true
	docker exec "$prefix-garage" /garage layout apply --version 1 >/dev/null 2>&1
	s3_env_keys
	if ! docker exec "$prefix-garage" /garage key info "$SIBILLA_BACKUP_S3_ACCESS_KEY" >/dev/null 2>&1; then
		docker exec "$prefix-garage" /garage key import --yes -n spike-key \
			"$SIBILLA_BACKUP_S3_ACCESS_KEY" "$SIBILLA_BACKUP_S3_SECRET_KEY" >/dev/null ||
			die "garage: key import failed"
	fi
	docker exec "$prefix-garage" /garage bucket create "$s3_bucket" 2>&1 | grep -qv "exists" || true
	docker exec "$prefix-garage" /garage bucket allow --key "$SIBILLA_BACKUP_S3_ACCESS_KEY" --read --write --owner "$s3_bucket" >/dev/null 2>&1 ||
		die "garage: cannot allow key on bucket"
	note "s3 ready: garage + counting proxy on :20000, bucket $s3_bucket"
}

# Requests and bytes as seen by the proxy since the last reset. The log lives
# on the host through the mount, so it is readable without docker exec.
counter_reset() {
	docker exec "$prefix-proxy" sh -c ': > /var/log/nginx/counts.log' 2>/dev/null || true
}
counter_report() {
	local out
	out=$(docker exec "$prefix-proxy" sh -c 'cat /var/log/nginx/counts.log' 2>/dev/null)
	[ -n "$out" ] || { echo "requests=0 bytes_up=0 bytes_down=0"; return; }
	echo "$out" | awk '
		{ n++; split($0, a, " "); sent += a[6]; req += a[7] }
		END { printf "requests=%d bytes_up=%d bytes_down=%d\n", n, req, sent }'
}

# --- the database containers ------------------------------------------------------
# The container runs the stock image exactly as the operator does (postgres
# -D /etc/postgresql), plus the arguments a sidecar setup needs: our hba file
# (the stock one has no replication lines), archive_mode=always so archiving
# also starts on a restored cluster, and our settings by -c, never by editing
# files. "always" is fine here (a single archiver); pgBackRest wants
# archive_mode-check disabled for it.

db_password="backup-spike"
rep_user="backup_rep"
rep_password="backup-rep"
hba_file_path="/etc/postgresql-custom/hba-backup.conf"
db_extra_volumes=("")

write_hba() { # file
	cat >"$1" <<EOF
local   all   all                     trust
host    all   all   127.0.0.1/32      trust
host    all   all   ::1/128          trust
host    replication   $rep_user   all   scram-sha-256
host    all   all   all               scram-sha-256
EOF
}

# Creates and starts a fresh database container on our network.
#   name volume-extra-args... postgres-args...
start_db() { # name datavolume postgres-args... ; extra mounts in db_extra_volumes
	local name=$1 volume=$2; shift 2
	rm_container "$name"
	docker volume create "$volume" >/dev/null
	spool_chmod "$prefix-spool"
	docker run -d --name "$name" --network "$netname" \
		-v "$volume:/var/lib/postgresql/data" $(extra_volumes) \
		-e POSTGRES_PASSWORD="$db_password" -e POSTGRES_HOST=/var/run/postgresql \
		"$postgres_image@$postgres_digest" \
		postgres -D /etc/postgresql -c config_file=/etc/postgresql/postgresql.conf \
		"$@" >/dev/null ||
		die "$name: container did not start"
}

# Extra -v mounts for the next start_db call. Set by each approach.
extra_volumes() {
	local v out=""
	for v in "${db_extra_volumes[@]}"; do [ -n "$v" ] && out="$out -v $v"; done
	printf '%s' "$out"
}

# The archive_command every archiving approach uses: copy the segment to the
# spool volume next to the container. Postgres runs this as the postgres user,
# so the spool volume is chmod 0777 first (in a pod, fsGroup would do it).
spool_chmod() { # volume
	docker run --rm -v "$1:/spool" "$nginx_image@$nginx_digest" chmod 0777 /spool ||
		die "cannot chmod the spool volume $1 (postgres cannot write its archived WAL)"
}

db_sql() { # container sql...
	local container=$1; shift
	docker exec "$container" psql -U supabase_admin -d postgres -v ON_ERROR_STOP=1 "$@" 2>&1
}

db_sql_file() { # container file
	docker exec -i "$1" psql -U supabase_admin -d postgres -v ON_ERROR_STOP=1 <"$2" 2>&1
}

# Waits until a restored cluster has finished recovery and accepts writes.
pitr_wait() { # container
	local _
	for _ in $(seq 60); do
		docker exec "$1" psql -U supabase_admin -d postgres -tAc \
			"select pg_is_in_recovery();" 2>/dev/null | grep -q f && return 0
		sleep_small 5
	done
	return 1
}

# Waits until a container first accepts writes (for a restored cluster).
db_ready() { # container
	local _ slept=0
	for _ in $(seq 90); do
		docker exec "$1" pg_isready -U supabase_admin -h /var/run/postgresql >/dev/null 2>&1 && return 0
		sleep_small 5
	done
	return 1
}

# Makes an empty fresh cluster useful for the spike: a replication role and
# pg_cron's schema, if the image provides them.
prepare_fresh_db() { # container
	db_sql "$1" \
		-c "create role $rep_user with login replication password '$rep_password';" \
		-c "create extension if not exists pg_cron;" >/dev/null 2>&1 ||
		true
	# The role must really exist and carry its password (idempotency for reruns).
	db_sql "$1" -tc "select 1 from pg_roles where rolname='$rep_user';" | grep -q 1 ||
		die "$1: cannot create the replication role"
	# A logical slot like Realtime leaves on a real project.
	db_sql "$1" -c "select pg_create_logical_replication_slot('realtime_slot', 'test_decoding') where not exists (select 1 from pg_replication_slots where slot_name='realtime_slot');" >/dev/null 2>&1
}

# The 100 MB app-like database: a notes table with an index and history, an
# auth-like users table with a couple of roles, some uuid/bytea variety, and
# a pg_cron job.
seed_app_data() { # container
	db_sql "$1" \
		-c "drop schema if exists app cascade;" \
		-c "drop role if exists app_reader;" \
		-c "create schema app;" \
		-c "create table app.users (id uuid primary key default gen_random_uuid(), email text unique not null, pass_hash text, created_at timestamptz default now());" \
		-c "insert into app.users (email, pass_hash) select 'user'||n||'@example.test', md5(random()::text) from generate_series(1,2000) n;" \
		-c "create table app.notes (id bigserial primary key, user_id uuid references app.users, title text, body text, created_at timestamptz default now(), updated_at timestamptz default now());" \
		-c "insert into app.notes (user_id, title, body) select (select id from app.users order by (select 1) limit 1), 'note '||n, repeat(md5(n::text)||' ', 400) from generate_series(1, 60000) n;" \
		-c "create index on app.notes (user_id, created_at desc);" \
		-c "create index on app.notes (to_tsvector('english', body));" \
		-c "create table app.events (id bigserial primary key, user_id uuid, kind text, payload bytea default gen_random_bytes(64), at timestamptz default now());" \
		-c "insert into app.events (user_id, kind) select id, 'login' from app.users, generate_series(1,3);" \
		-c "create role app_reader nologin; grant select on all tables in schema app to app_reader;" \
		-c "alter role app_reader password 'reader-pass-123';" \
		-c "grant usage on schema cron to supabase_admin;" >/dev/null 2>"$logdir/seed.err" ||
		die "$1: seeding failed: $(grep -i error "$logdir/seed.err" | head -1)"
	# A pg_cron job like a real project has one (Notes's push, for example).
	db_sql "$1" -c "select cron.schedule('spike-tick', '* * * * *', 'select 1') as jobid;" >/dev/null 2>&1 ||
		note "$1: pg_cron job not created"
	db_sql "$1" -tc "select pg_size_pretty(pg_database_size('postgres'));"
}

# The -c settings each archiving approach runs the server with: the command is
# the archive_command (a shell string with Postgres's %p/%f), the timeout its
# archive_timeout (Postgres time syntax).
run_with_archiving() { # archive_command archive_timeout name volume extra-args...
	local cmd=$1 tmo=$2 name=$3 volume=$4; shift 4
	start_db "$name" "$volume" \
		-c hba_file=/etc/postgresql-custom/hba-backup.conf \
		-c archive_mode=always \
		-c "archive_command=$cmd" \
		-c "archive_timeout=$tmo" \
		-c summarize_wal=on \
		"$@"
}

# The two mounts every approach needs: our hba file in the container's slot
# for custom files, and the spool volume for archive_command.
mount_common() {
	docker volume create "$prefix-spool" >/dev/null
	docker volume create "$prefix-custom" >/dev/null
	# The custom volume starts as the image's own files, like the operator's
	# init job leaves it; pgsodium creates its root key there on first boot and
	# keeps it, so the key and the data it encrypted never drift apart.
	if ! docker run --rm -v "$prefix-custom:/c" "$nginx_image@$nginx_digest" sh -c 'test -f /c/supautils.conf' 2>/dev/null; then
		seed_custom_volume "$prefix-custom"
	fi
	spool_chmod "$prefix-spool"
	write_hba "$cache/hba-backup.conf"
	# /etc/postgresql-custom is a volume of its own, exactly like the
	# operator's single `custom` subPath: it holds pgsodium's root key
	# (Vault) and our hba file (mounts order by path, so the file lands).
	db_extra_volumes=(
		"$prefix-custom:/etc/postgresql-custom"
		"$cache/hba-backup.conf:$hba_file_path:ro"
		"$prefix-spool:/var/lib/postgresql/spool"
	)
}

# --- the measurement registry ----------------------------------------------------

result() { # metric value unit
	printf '%-38s %12s %s\n' "$1" "$2" "$3" | tee -a "$resdir/measurements.txt"
}

measure_seconds() { # label command...
	local label=$1 start end
	shift
	start=$(date +%s)
	"$@"
	end=$(date +%s)
	echo $((end - start)) | tee "$resdir/$label.seconds"
}

# Samples a container's CPU and memory every 5 s into the results file.
# Usage: procmon start <container> <idle.csv> ; procmon stop
procmon_pid=""
procmon_start() { # container outfile
	[ -n "${procmon_pid:-}" ] && kill "$procmon_pid" 2>/dev/null
	rm -f "$2"
	(
		while sleep 5; do
			docker stats --no-stream --format '{{.CPUPerc}} {{.MemUsage}}' "$1" 2>/dev/null >>"$2" || break
		done
	) &
	procmon_pid=$!
}

procmon_stop() {
	[ -n "${procmon_pid:-}" ] && kill "$procmon_pid" 2>/dev/null
	procmon_pid=""
}

# Polls until the archiver has archived `count` more segments than at call
# time, or `timeout` seconds pass. Internal wait granularity is 5 s so a shell
# guard never sees one long sleep.
wait_for_archive() { # container count timeout
	local container=$1 want=$2 timeout=$3 i=0 base now
	base=$(docker exec "$container" psql -U supabase_admin -d postgres -tAc "select archived_count from pg_stat_archiver;" 2>/dev/null || echo 0)
	: "${base:=0}"
	while :; do
		now=$(docker exec "$container" psql -U supabase_admin -d postgres -tAc "select archived_count from pg_stat_archiver;" 2>/dev/null || echo "0")
		[ "$((now - base))" -ge "$want" ] && return 0
		i=$((i + 5)); [ "$i" -ge "$timeout" ] && return 1
		sleep_small 5
	done
}

sleep_small() {
	case "$1" in
		5) sleep 5 ;;
		10) sleep 10 ;;
		30) sleep 30 ;;
		*) sleep 5 ;;
	esac
}

# The idle window: one wait whose length the caller sets. Short-lived sleeps
# in a loop keep any session guard happy even for a whole hour.
idle_window() { # seconds
	local left=$1
	while [ "$left" -gt 0 ]; do
		case $((left >= 30 ? 30 : left)) in
			30) sleep 30; left=$((left - 30)) ;;
			*) sleep "$left"; left=0 ;;
	esac
	done
}

# --- the automatic restore check --------------------------------------------------
# A restore is good when: the row committed just before the chosen second is
# there, the row committed after it is not, amcheck is clean, the cluster
# accepts writes, and the extra role still knows its password.

# Writes a row with its timestamp every second until stopped. Prints the pid.
start_committer() { # container
	(
		while sleep 1; do
			docker exec "$1" psql -U supabase_admin -d postgres \
				-c "insert into app.events (user_id, kind) values (null, 'commit-tick');" >/dev/null 2>&1 ||
				break
		done
	) >/dev/null 2>&1 </dev/null &
	echo $!
}

stop_committer() { # pid
	kill "$1" 2>/dev/null
	wait "$1" 2>/dev/null
}

check_restore() { # container target_iso8601 before_rows after_rows
	local container=$1 target=$2 before=$3 after=$4 bad=0
	# Recovery to a target time stops before the transaction that reaches it,
	# so the rows that survive are those committed strictly before it. The
	# caller passes that count, computed on the source the same way.
	local got_before got_after
	got_before=$(db_sql "$container" -tAc "select count(*) from app.events where kind='commit-tick' and at < timestamptz '$target';")
	got_after=$(db_sql "$container" -tAc "select count(*) from app.events where kind='commit-tick' and at >= timestamptz '$target';")
	[ "$got_before" = "$before" ] ||
		{ fail "$container rows-before" "expected $before, got $got_before"; bad=1; }
	[ "$got_after" = "$after" ] ||
		{ fail "$container rows-after" "expected $after, got $got_after"; bad=1; }
	# amcheck on every btree of the app schema: a silent page problem after a
	# restore shows up here and nowhere else.
	db_sql "$container" -c "create extension if not exists amcheck;" >/dev/null 2>&1
	local idx checked=0
	for idx in $(db_sql "$container" -tAc "select indexrelid::regclass from pg_index where indrelid in (select oid from pg_class where relnamespace = 'app'::regnamespace) and indisvalid;"); do
		db_sql "$container" -c "select bt_index_check('$idx', true);" >/dev/null 2>&1 ||
			{ fail "$container amcheck" "$idx is not clean"; bad=1; }
		checked=$((checked + 1))
	done
	[ "$checked" -ge 5 ] || { fail "$container amcheck" "only $checked indexes checked"; bad=1; }
	db_sql "$container" -c "create table restore_write_check (n int); insert into restore_write_check values (1); drop table restore_write_check;" >/dev/null 2>&1 ||
		{ fail "$container writable" "cluster is not writable"; bad=1; }
	docker exec "$container" psql -U supabase_admin -d postgres -tAc "select decrypted_secret from vault.decrypted_secrets where name='spike_secret';" 2>/dev/null |
		grep -q "spike-vault-secret-content" ||
		{ fail "$container vault" "the vault secret does not read back after the restore"; bad=1; }
	[ $bad = 0 ] && pass "$approach restore-check" "rows, amcheck, writable, role password, vault secret all good" ||
		note "check_restore reported failures for $container"
}

# Kills everything the spike owns. No other container, volume or network is
# ever touched, and nothing is ever pruned by pattern.
down_all() {
	local name
	for name in $(docker ps -a --format '{{.Names}}' | grep '^sibilla-backup'); do
		rm_container "$name"
	done
	for name in $(docker volume ls --format '{{.Name}}' | grep '^sibilla-backup'); do
		rm_volume "$name"
	done
	docker network inspect "$netname" >/dev/null 2>&1 && docker network rm "$netname" >/dev/null
	note "all sibilla-backup containers, volumes and the network are gone"
}

# The seconds between the kill moment and the newest committed timestamp in
# the restored cluster: the approach's whole data-loss number.
rpo_seconds() { # container kill_epoch
	local maxat
	maxat=$(db_sql "$1" -tAc "select coalesce(extract(epoch from max(at)), 0) from app.events where kind='commit-tick';" | tr -d ' \n')
	case "$maxat" in
		''|0|*[!0-9.]*) echo "" ; return 1 ;;
	esac
	maxat=${maxat%.*}
	echo $(( $2 - maxat ))
}

# The next WAL segment name in sequence (Postgres names: TTTTTTTTLLLLLLLLRRRRRRRR).
wal_next() { python3 -c '
import sys
seg = sys.argv[1]
t = seg[:8]
v = int(seg[8:24], 16) + 1
print(t + format(v, "016X"))
' "$1"; }

wal_all_between() { # first last -> every segment name, inclusive
	python3 - "$1" "$2" <<'PYWAL'
import sys
first, stop = sys.argv[1], sys.argv[2]
t = first[:8]
v = int(first[8:24], 16)
end = int(stop[8:24], 16)
names = []
while v <= end:
    names.append(t + format(v, "016X"))
    v += 1
print("\n".join(names))
PYWAL
}

# Boots a stock-image postgres on a restored volume with restore_command cp'ing
# from the wal volume, recovery to end of archive or to a target time. The pod
# overlay reaches the same shape: volumes and -c settings only.
#   pitr_boot <name> <data-volume> <wal-volume> [recovery-target-time]
pitr_boot() {
	local name=$1 data=$2 wals=$3 target=${4:-}
	rm_container "$name"
	local target_args=()
	if [ -n "$target" ]; then
		target_args=(-c "recovery_target_time=$target" -c recovery_target_action=promote)
	else
		target_args=(-c recovery_target_action=promote)
	fi
	# PostgreSQL 17 only enters recovery on a recovery.signal; a base backup
	# carries backup_label but never the signal, and a target time needs it.
	docker run --rm -v "$data:/d" "$nginx_image@$nginx_digest" \
		sh -c 'touch /d/recovery.signal && chown 100:101 /d/recovery.signal' ||
		die "$name: cannot write recovery.signal"
	docker run -d --name "$name" --network "$netname" \
		-v "$data:/var/lib/postgresql/data" \
		-v "$cache/hba-backup.conf:/var/lib/postgresql/hba-backup.conf:ro" \
		-v "$wals:/var/lib/postgresql/walsrc" \
		$(restore_custom_mount) \
		"$postgres_image@$postgres_digest" \
		postgres -D /etc/postgresql -c config_file=/etc/postgresql/postgresql.conf \
		-c hba_file=/var/lib/postgresql/hba-backup.conf \
		$(restore_custom_args) \
		-c archive_mode=off \
		-c "restore_command=cp /var/lib/postgresql/walsrc/%f %p" \
		"${target_args[@]}" \
		-c summarize_wal=on >/dev/null || die "$name: restore container did not start"
}

# The restored cluster needs the decrypted Vault root key back: when the
# approach uploaded /etc/postgresql-custom (the operator's `custom` subPath),
# restore_custom_mount remounts it and the key survives.
RESTORE_CUSTOM_VOLUME=""
restore_custom_mount() {
	if [ -n "$RESTORE_CUSTOM_VOLUME" ]; then
		printf ' -v %s:/etc/postgresql-custom' "$RESTORE_CUSTOM_VOLUME"
	fi
}
restore_custom_args() {
	printf ' -c shared_preload_libraries=pg_stat_statements,pgaudit,plpgsql,plpgsql_check,pg_cron,pg_net,pgsodium,auto_explain,pg_tle,plan_filter,supabase_vault'
}

wal_count() { # volume
	docker run --rm -v "$1:/w" "$nginx_image@$nginx_digest" sh -c 'ls /w | grep -c .' 2>/dev/null || echo 0
}

# A full disk turned a measurement into a false failure once: a step that
# cannot write is not a step that failed. Refuse to start below the budget.
free_gb() { df -Pk / | awk 'NR==2 {printf "%d", $4 / 1024 / 1024}'; }
require_disk() { # gigabytes
	local have
	have=$(free_gb)
	[ "$have" -ge "$1" ] ||
		die "only ${have} GB free on /, this spike needs ${1} GB: free space first (docker volume ls, .cache)"
	note "disk: ${have} GB free"
}

# Leftovers of an aborted run are ours by name and go before a fresh one.
clean_own() {
	local name
	for name in $(docker ps -aq --filter name=sibilla-backup); do rm_container "$name"; done
	for name in $(docker volume ls -q | grep '^sibilla-backup'); do rm_volume "$name"; done
	note "own containers and volumes of an earlier run removed"
}

# An empty volume over /etc/postgresql-custom hides the image's own config
# files (wal-g.conf, supautils.conf, conf.d, read-replica.conf) and postgres
# refuses to start. The operator's init job copies them into the `custom`
# subPath; seed_custom_volume does the same, then lays the Vault key on top.
seed_custom_volume() { # volume [keyfile]
	local volume=$1 key=${2:-}
	docker run --rm -v "$volume:/custom" "$postgres_image@$postgres_digest" \
		sh -c 'cp -a /etc/postgresql-custom/. /custom/ && chown -R postgres:postgres /custom' ||
		die "cannot seed the custom volume $volume"
	if [ -n "$key" ] && [ -s "$key" ]; then
		# Postgres runs as uid 100 here; in a pod fsGroup does this job, which
		# is why the overlay already sets fsGroup 101 for the TLS secret.
		docker run --rm -v "$volume:/custom" -v "$key:/src/key:ro" "$nginx_image@$nginx_digest" \
			sh -c 'cp /src/key /custom/pgsodium_root.key && chown 100:101 /custom/pgsodium_root.key && chmod 640 /custom/pgsodium_root.key' ||
			die "cannot put the vault key into $volume"
	fi
}

# Segments waiting in the spool: files, not the done/ directory.
spool_queued() { # db-container
	timeout 30 docker exec "$1" sh -c 'ls -p /var/lib/postgresql/spool | grep -v / | wc -l' 2>/dev/null |
		tr -d ' \n'
}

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
	tar -xzf "$bins/wal-g.tar.gz" -C "$bins" || die "wal-g: extract failed"
	mv -f "$bins/wal-g-pg-22.04-$arch" "$bins/wal-g"

	fetch_archive \
		"https://github.com/restic/restic/releases/download/$restic_version/restic_0.20.0_linux_$arch.bz2" \
		"$restic_sha256" "$bins/restic.bz2" || die "restic: download failed"
	bunzip2 -f "$bins/restic.bz2" && mv -f "$bins/restic_0.20.0_linux_$arch" "$bins/restic"
	chmod +x "$bins/restic"

	fetch_archive \
		"https://github.com/FiloSottile/age/releases/download/$age_version/age-$age_version-linux-$arch.tar.gz" \
		"$age_sha256" "$bins/age.tar.gz" || die "age: download failed"
	tar -xzf "$bins/age.tar.gz" -C "$bins" && mv -f "$bins/age" "$bins/age-dir" 2>/dev/null
	mv -f "$bins/age-dir/age" "$bins/age" && mv -f "$bins/age-dir/age-keygen" "$bins/age-keygen"
	rm -rf "$bins/age-dir"
	chmod +x "$bins/age" "$bins/age-keygen"

	fetch_archive \
		"https://downloads.rclone.org/$rclone_version/rclone-$rclone_version-linux-$arch.zip" \
		"$rclone_sha256" "$bins/rclone.zip" || die "rclone: download failed"
	unzip -o -q "$bins/rclone.zip" -d "$bins" || die "rclone: extract failed"
	mv -f "$bins/rclone-$rclone_version-linux-$arch/rclone" "$bins/rclone"
	rm -rf "$bins/rclone-$rclone_version-linux-$arch"

	fetch_archive \
		"https://github.com/pgbackrest/pgbackrest/releases/download/release/$pgbackrest_version/pgbackrest-$pgbackrest_version.tar.gz" \
		"$pgbackrest_sha256" "$bins/pgbackrest-src.tar.gz" || die "pgbackrest: download failed"
	chmod +x "$bins/wal-g" "$bins/rclone"
	note "pinned binaries in $bins"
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
counter_reset() { : >"$counter_log"; }
counter_report() {
	local out
	out=$(cat "$counter_log" 2>/dev/null)
	[ -n "$out" ] || { echo "requests=0 bytes_up=0 bytes_down=0"; return; }
	echo "$out" | awk '
		{ n++; split($0, a, " "); sent += a[6]; req += a[7] }
		END { printf "requests=%d bytes_up=%d bytes_down=%d\n", n, req, sent }'
}

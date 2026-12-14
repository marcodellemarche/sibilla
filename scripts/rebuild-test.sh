#!/usr/bin/env bash
# A box wiped and rebuilt from the bucket and the private key by docs/install.md's
# procedure: the project has to be back whole, on the same ref with the same keys,
# and the platform database at the newest second of its archive.
# shellcheck disable=SC2154 # the bucket's name and the pins come from the sourced files
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
# shellcheck disable=SC1091
# the domain, the ports and the certificate, shared with the box and the VM
source "$here/scripts/throwaway.sh"
# shellcheck disable=SC1091
# the pins: the S3 server's image
source "$here/deploy/versions.env"
# shellcheck disable=SC1091
# the backup key pair and the bucket's name
source "$here/scripts/dev-s3.sh"

work="$here/.cache/rebuild-test"
log="$work/rebuild.log"
backup_dir="$work/backup"
vm_dir="$here/.cache/vm"
vm_kept="$work/vm"
# The bucket's server: on a network of its own with a fixed address, which the
# box joins, so the box's pods reach it before and after the wipe.
s3_name=sibilla-rebuild-s3
s3_network=sibilla-rebuild-s3
s3_volume=sibilla-rebuild-s3-data
s3_subnet=${REBUILD_S3_SUBNET:-172.31.250.0/24}
s3_address=${REBUILD_S3_ADDRESS:-172.31.250.10}
s3_endpoint="http://$s3_address:3900"
room_wanted=${REBUILD_ROOM_GB:-25}

note() { printf '   > %s\n' "$*"; }
die() { printf 'rebuild-test: %s\n' "$*" >&2; exit 1; }

in_box() { docker exec -i sibilla-box "$@"; }
box_kubectl() { in_box k3s kubectl "$@"; }

cleanup() {
	local rc=$?
	# A failed run keeps the box and the bucket, so what went wrong can be
	# looked at; the next run removes both.
	if [ "$rc" -ne 0 ] && [ "${BOX_KEEP:-0}" = 0 ]; then
		printf 'rebuild-test: the box and the bucket are kept to look at them: make box-shell; make box-down and docker rm -f %s to remove them\n' "$s3_name" >&2
		BOX_KEEP=1
	fi
	if [ "${BOX_KEEP:-0}" = 1 ]; then
		note "BOX_KEEP=1: keeping the box and the bucket"
	else
		"$here/scripts/box.sh" down >/dev/null 2>&1 || true
		s3_down
	fi
	if [ "$rc" -ne 0 ]; then
		printf 'rebuild-test: failed, the log is in %s\n' "$log" >&2
		tail -40 "$log" >&2 || true
	fi
	exit "$rc"
}
trap cleanup EXIT

# --- the bucket -----------------------------------------------------------------

s3_down() {
	docker rm -f "$s3_name" >/dev/null 2>&1 || true
	docker volume rm "$s3_volume" >/dev/null 2>&1 || true
	docker network rm "$s3_network" >/dev/null 2>&1 || true
}

# s3_up starts Garage with a bucket and a key, as the owner's S3 provider.
s3_up() {
	local node _
	s3_down
	mkdir -p "$backup_dir"
	(umask 077 && printf 'GK%s\n' "$(openssl rand -hex 12)" >"$backup_dir/s3-access" &&
		openssl rand -hex 32 >"$backup_dir/s3-secret")
	cat >"$work/garage.toml" <<EOF
metadata_dir = "/var/lib/garage/meta"
data_dir = "/var/lib/garage/data"
db_engine = "lmdb"
replication_factor = 1
rpc_bind_addr = "[::]:3901"
rpc_secret = "$(openssl rand -hex 32)"
[s3_api]
api_bind_addr = "[::]:3900"
s3_region = "garage"
EOF
	docker network create --subnet "$s3_subnet" "$s3_network" >/dev/null ||
		die "cannot make the network $s3_network on $s3_subnet: set REBUILD_S3_SUBNET and REBUILD_S3_ADDRESS to a free one"
	docker run -d --name "$s3_name" --network "$s3_network" --ip "$s3_address" \
		-v "$work/garage.toml:/etc/garage.toml:ro" -v "$s3_volume:/var/lib/garage" \
		"$DEV_S3_IMAGE" >/dev/null || die "cannot start $DEV_S3_IMAGE"
	for _ in $(seq 60); do
		node=$(docker exec "$s3_name" /garage node id -q 2>/dev/null | cut -d@ -f1) && [ -n "$node" ] && break
		sleep 2
	done
	[ -n "$node" ] || die "Garage did not start: $(docker logs "$s3_name" 2>&1 | tail -5)"
	if ! { docker exec "$s3_name" /garage layout assign -z dev -c 5G "$node" &&
		docker exec "$s3_name" /garage layout apply --version 1 &&
		docker exec "$s3_name" /garage key import --yes -n sibilla "$(cat "$backup_dir/s3-access")" "$(cat "$backup_dir/s3-secret")" &&
		docker exec "$s3_name" /garage bucket create "$dev_s3_bucket" &&
		docker exec "$s3_name" /garage bucket allow --read --write --owner "$dev_s3_bucket" --key "$(cat "$backup_dir/s3-access")"; } >/dev/null; then
		die "cannot make the bucket"
	fi
}

# bucket_settings writes what an S3 client needs, in the files the backup image
# reads, for the owner's own copy of the bucket's objects.
bucket_settings() { # <prefix>
	local dir="$work/s3-client"
	rm -rf "$dir"
	mkdir -p "$dir"
	printf '%s\n' "$s3_endpoint" >"$dir/endpoint"
	printf '%s\n' "$dev_s3_bucket" >"$dir/bucket"
	printf 'garage\n' >"$dir/region"
	printf '%s\n' "$1" >"$dir/prefix"
	cp "$backup_dir/s3-access" "$dir/access-key-id"
	cp "$backup_dir/s3-secret" "$dir/secret-access-key"
	cp "$backup_dir/public-key.asc" "$dir/public-key.asc"
}

# bucket_cat <object under the platform path>: one object, as the owner's S3
# client reads it. The backup image's wal-g is that client here. It runs as this
# user, who owns the key files, and WAL-G looks its user up, so the image's
# passwd gets a line for it.
bucket_cat() {
	printf 'owner:x:%s:%s:owner:/tmp:/sbin/nologin\n' "$(id -u)" "$(id -g)" >"$work/s3-client-passwd"
	docker run --rm --network "$s3_network" --user "$(id -u):$(id -g)" \
		-v "$work/s3-client-passwd:/etc/passwd:ro" \
		-v "$work/s3-client:/etc/sibilla-backup:ro" "$backup_image" wal-g --platform st cat "$1"
}

# --- the box --------------------------------------------------------------------

join_bucket_network() {
	docker network connect "$s3_network" sibilla-box || die "cannot connect the box to $s3_network"
}

# backup_files_in_box writes the S3 credentials and the public key where the
# backup options point, as the owner copies them to a new server.
backup_files_in_box() {
	printf '%s\n%s\n' "$(cat "$backup_dir/s3-access")" "$(cat "$backup_dir/s3-secret")" |
		in_box sh -c 'umask 077 && cat >/root/backup-credentials' || die "cannot copy the S3 credentials into the box"
	in_box sh -c 'cat >/root/backup-public.asc' <"$backup_dir/public-key.asc" || die "cannot copy the public key into the box"
}

# install_with_backups <prefix> [install.sh option...]: the box's install, with
# the backup options a person gives it.
install_with_backups() {
	local prefix=$1
	shift
	backup_files_in_box
	"$here/scripts/box.sh" install "$bundle" \
		--backup-s3-endpoint "$s3_endpoint" --backup-s3-bucket "$dev_s3_bucket" --backup-s3-region garage \
		--backup-prefix "$prefix" --backup-s3-credentials-file /root/backup-credentials --backup-public-key /root/backup-public.asc "$@" \
		>>"$log" 2>&1 || die "the install failed: see $log"
	"$here/scripts/box.sh" kubeconfig >/dev/null || die "cannot read the box's kubeconfig"
}

rebuild_step() { (cd "$here/e2e" && SIBILLA_E2E_TARGET=vm node rebuild.ts "$1") | tee -a "$log"; }

# timed <what> <command...>: runs a step of the procedure and prints how long it
# took, which docs/install.md quotes.
timed() {
	local what=$1 started=$SECONDS
	shift
	"$@"
	printf '   > %s took %ss\n' "$what" "$((SECONDS - started))" | tee -a "$log"
}

record_value() { sed -n "s/^$1=//p" "$work/install.env" | tail -1; }

platform_sql() { box_kubectl exec -n sibilla-system sibilla-db-0 -c postgres -- psql -U sibilla -d sibilla -tAc "$1"; }

# platform_status is the platform database's sidecar's status, read through the
# API server.
platform_status() {
	box_kubectl get --raw "/api/v1/namespaces/sibilla-system/pods/sibilla-db-0:9187/proxy/status" 2>/dev/null
}

# platform_pushed is the newest segment that sidecar put in the bucket, once it
# has a base backup to start a restore from.
platform_pushed() {
	local status
	status=$(platform_status)
	printf '%s' "$status" | grep -q '"base_backups":{"count":[1-9]' || return 0
	printf '%s' "$status" | sed -n 's/.*"last_pushed":"\([0-9A-F]*\)".*/\1/p'
}

# wait_platform_archived closes the platform database's segment and waits for
# the sidecar to push it: everything written so far is then in the bucket.
wait_platform_archived() {
	local segment _
	segment=$(platform_sql "select pg_walfile_name(pg_switch_wal())") || die "cannot close the platform database's segment"
	for _ in $(seq 120); do
		[[ "$(platform_pushed)" < "$segment" ]] || return 0
		sleep 5
	done
	die "the platform database's sidecar did not push $segment in 10 minutes (it pushed '$(platform_pushed)')"
}

# --- the run --------------------------------------------------------------------

mkdir -p "$work"
: >"$log"
if docker ps --format '{{.Names}}' 2>/dev/null | grep -q '^k3d-sibilla-dev-server'; then
	die "the local environment is up and the box needs its port 5432: make env-down first"
fi
free=$(df -BG --output=avail "$here" | tail -1 | tr -dc '0-9')
[ "$free" -ge "$room_wanted" ] || die "the rebuild test needs ${room_wanted} GB free and this machine has ${free} GB"

note "this tree's bundle"
make -C "$here" --no-print-directory dist >"$work/dist.log" 2>&1 || die "cannot build the bundle: see $work/dist.log"
bundle=$(throwaway_bundle "$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')")
[ -n "$bundle" ] || die "no bundle in dist/"
backup_image="sibilla.local/sibilla-backup:$(tar -xzOf "$bundle" --wildcards '*bundle.env' | sed -n 's/^SIBILLA_BUNDLE_BACKUP_TAG=//p')"
docker image inspect "$backup_image" >/dev/null 2>&1 ||
	tar -xzOf "$bundle" --wildcards '*images.tar' | docker load >/dev/null || die "cannot load $backup_image"

note "the bucket, and the key pair the owner keeps on their computer"
dev_backup_keys "$backup_dir" || die "cannot make the backup key pair (gpg)"
docker image inspect "$DEV_S3_IMAGE" >/dev/null 2>&1 || docker pull -q "$DEV_S3_IMAGE" >/dev/null || die "cannot pull $DEV_S3_IMAGE"
s3_up

note "the first server: the box, installed with backups"
"$here/scripts/box.sh" down >/dev/null 2>&1 || true
make -C "$here" --no-print-directory box-up >>"$log" 2>&1 || die "cannot bring the box up: see $log"
join_bucket_network
timed "the first install" install_with_backups "$THROWAWAY_DOMAIN"

note "a project with everything a project has"
make -C "$here" --no-print-directory e2e-deps >/dev/null || die "cannot install the suite's dependencies"
make -C "$here" --no-print-directory cli >/dev/null || die "cannot build the sibilla CLI"
rebuild_step before
timed "the backups reaching the last write" rebuild_step backedUp
ref=$(cd "$here/e2e" && SIBILLA_E2E_TARGET=vm node rebuild.ts ref)
[ ${#ref} -eq 20 ] || die "the project's ref is '$ref'"

note "the platform database's archive, up to its last write"
old_database=$(platform_sql "select system_identifier from pg_control_system()")
[[ "$old_database" =~ ^[0-9]+$ ]] || die "the platform database's system identifier is '$old_database'"
timed "the platform archive reaching the last write" wait_platform_archived

note "a platform dump now, as the nightly one, which writes the install record"
job="rebuild-dump-$(date -u +%H%M%S)"
box_kubectl create job -n sibilla-system "$job" --from=cronjob/sibilla-platform-dump >/dev/null || die "cannot start the dump"
box_kubectl wait -n sibilla-system "job/$job" --for=condition=Complete --timeout=600s >/dev/null ||
	die "the dump did not finish: $(box_kubectl logs -n sibilla-system "job/$job" -c upload 2>&1 | tail -5)"
dumped=$(box_kubectl logs -n sibilla-system "job/$job" -c upload | sed -n 's/.*dumped to //p' | tail -1)
box_kubectl logs -n sibilla-system "job/$job" -c upload | grep -q 'install record written to' ||
	die "the dump did not put the install record next to it"
note "dumped to $dumped"

note "the first server is gone: the box, its disk and its cluster"
for file in ca.crt ca.key tls.crt tls.key platform-token platform-email platform-password; do
	[ -f "$vm_dir/$file" ] || continue
	mkdir -p "$vm_kept"
	cp "$vm_dir/$file" "$vm_kept/$file"
done
"$here/scripts/box.sh" down >>"$log" 2>&1 || die "cannot wipe the box"

note "the second server, from the bucket and the private key alone"
make -C "$here" --no-print-directory box-up >>"$log" 2>&1 || die "cannot bring a new box up: see $log"
join_bucket_network
# The wildcard certificate is the one the first server had: an owner who brings
# one brings the same one, which is what spares the certificate burst.
cp "$vm_kept"/* "$vm_dir/"

note "step 1: the install's settings, read from the bucket"
bucket_settings "$THROWAWAY_DOMAIN"
bucket_cat dumps/install.env >"$work/install.env" || die "cannot read dumps/install.env from the bucket"
[ "$(record_value DOMAIN)" = "$THROWAWAY_DOMAIN" ] || die "the bucket's install.env says DOMAIN=$(record_value DOMAIN)"
[ "$(record_value BACKUP_S3_ENDPOINT)" = "$s3_endpoint" ] || die "the bucket's install.env says BACKUP_S3_ENDPOINT=$(record_value BACKUP_S3_ENDPOINT)"
prefix=$(record_value BACKUP_PREFIX)
[ -n "$prefix" ] || die "the bucket's install.env has no BACKUP_PREFIX"

note "step 2: the install, with the same domain and backup options"
# The prefix holds the first server's backups: an install refuses it unless told
# to take it over, which is what the procedure does.
backup_files_in_box
if "$here/scripts/box.sh" install "$bundle" \
	--backup-s3-endpoint "$s3_endpoint" --backup-s3-bucket "$dev_s3_bucket" --backup-s3-region garage \
	--backup-prefix "$prefix" --backup-s3-credentials-file /root/backup-credentials --backup-public-key /root/backup-public.asc \
	>"$work/refused.log" 2>&1; then
	die "the second install wrote under the first server's prefix without --backup-take-over"
fi
grep -q 'holds the backups of another install' "$work/refused.log" ||
	die "the second install failed, but not on the prefix check: see $work/refused.log"
timed "the second install" install_with_backups "$prefix" --backup-take-over
new_database=$(platform_sql "select system_identifier from pg_control_system()")
[ "$new_database" != "$old_database" ] || die "the second server's platform database has the first one's identifier"

note "step 3: the platform database, to the newest second of the first server's archive"
restore_platform() {
	# shellcheck disable=SC2016 # expanded in the box
	in_box bash -c 'install=$(find /root/sibilla -maxdepth 2 -name install.sh | head -1); "$install" --restore-platform latest --restore-from '"$old_database" \
		<"$backup_dir/private-key.asc" 2>&1 | tee -a "$log" || die "the platform database's restore failed"
	[ "$(platform_sql "select system_identifier from pg_control_system()")" = "$old_database" ] ||
		die "the platform database is not the first server's after the restore"
	box_kubectl get secret -n sibilla-system sibilla-db-restore >/dev/null 2>&1 &&
		die "the private key is still in the cluster after the restore"
	box_kubectl rollout status -n sibilla-system deployment/sibilla-api --timeout=300s >/dev/null || die "the API did not come back"
}
timed "the platform database's restore" restore_platform
rebuild_step awaiting

note "step 4: the project, restored into its own ref"
restore_into() {
	in_box k3s kubectl exec -i -n sibilla-system deploy/sibilla-api -- \
		/sibilla-api admin restore --into "$ref" --to latest --key - <"$backup_dir/private-key.asc" 2>&1 | tee -a "$log" ||
		die "the restore into $ref failed"
}
timed "the restore into $ref" restore_into

note "everything the project had on the first server"
rebuild_step after

printf '\nrebuild-test: all of it passed\n'
grep ' took ' "$log"

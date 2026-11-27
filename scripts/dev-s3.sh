# shellcheck shell=bash
# The local S3 server and the backup key pair of a test platform, shared by the
# local environment and the throwaway server's upgrade test. Sourced, never run.

dev_s3_bucket=sibilla-backups
dev_s3_endpoint=http://s3.sibilla-dev-s3.svc:3900

# dev_backup_keys <dir>: an OpenPGP key pair in <dir>, made once. The private
# key stays on this machine, as it would on the owner's computer.
dev_backup_keys() {
	local dir=$1 home
	[ -s "$dir/public-key.asc" ] && [ -s "$dir/private-key.asc" ] && return 0
	mkdir -p "$dir"
	chmod 700 "$dir"
	home=$(mktemp -d)
	GNUPGHOME=$home gpg --batch --quiet --passphrase '' --quick-gen-key "Sibilla test backups" default default never >/dev/null 2>&1 &&
		GNUPGHOME=$home gpg --batch --quiet --armor --export >"$dir/public-key.asc" &&
		(umask 077 && GNUPGHOME=$home gpg --batch --quiet --armor --export-secret-keys >"$dir/private-key.asc")
	local rc=$?
	GNUPGHOME=$home gpgconf --kill gpg-agent >/dev/null 2>&1 || true
	rm -rf "$home"
	return "$rc"
}

# dev_s3_up <repo> <dir> <kubectl...>: Garage in the cluster with a bucket and a
# key, whose two halves land in <dir>/s3-access and <dir>/s3-secret.
dev_s3_up() {
	local repo=$1 dir=$2
	shift 2
	local manifest node _
	mkdir -p "$dir"
	if [ ! -s "$dir/s3-access" ]; then
		(umask 077 && printf 'GK%s\n' "$(openssl rand -hex 12)" >"$dir/s3-access" &&
			openssl rand -hex 32 >"$dir/s3-secret" && openssl rand -hex 32 >"$dir/s3-rpc")
	fi
	manifest=$(mktemp)
	render_manifest "$repo/deploy/dev/s3.yaml" "$manifest" "DEV_S3_IMAGE=$DEV_S3_IMAGE" "RPC_SECRET=$(cat "$dir/s3-rpc")" || return 1
	"$@" apply -f "$manifest" >/dev/null || { rm -f "$manifest"; return 1; }
	rm -f "$manifest"
	"$@" rollout status -n sibilla-dev-s3 deployment/garage --timeout=300s >/dev/null || return 1
	for _ in $(seq 60); do
		node=$("$@" exec -n sibilla-dev-s3 deploy/garage -- /garage node id -q 2>/dev/null | cut -d@ -f1) && [ -n "$node" ] && break
		sleep 2
	done
	[ -n "$node" ] || return 1
	# Each step is skipped when it was done already, so a second run is harmless.
	if ! "$@" exec -n sibilla-dev-s3 deploy/garage -- /garage bucket info "$dev_s3_bucket" >/dev/null 2>&1; then
		"$@" exec -n sibilla-dev-s3 deploy/garage -- /garage layout assign -z dev -c 5G "$node" >/dev/null 2>&1 &&
			"$@" exec -n sibilla-dev-s3 deploy/garage -- /garage layout apply --version 1 >/dev/null 2>&1 &&
			"$@" exec -n sibilla-dev-s3 deploy/garage -- /garage key import --yes -n sibilla "$(cat "$dir/s3-access")" "$(cat "$dir/s3-secret")" >/dev/null 2>&1 &&
			"$@" exec -n sibilla-dev-s3 deploy/garage -- /garage bucket create "$dev_s3_bucket" >/dev/null 2>&1 &&
			"$@" exec -n sibilla-dev-s3 deploy/garage -- /garage bucket allow --read --write --owner "$dev_s3_bucket" --key "$(cat "$dir/s3-access")" >/dev/null 2>&1 ||
			return 1
	fi
}

# dev_backup_secret <dir> <prefix> <kubectl...>: the platform's backup Secret,
# pointed at the local Garage.
dev_backup_secret() {
	local dir=$1 prefix=$2
	shift 2
	"$@" create secret generic -n sibilla-system sibilla-backup \
		--from-literal=endpoint="$dev_s3_endpoint" \
		--from-literal=bucket="$dev_s3_bucket" \
		--from-literal=region=garage \
		--from-literal=prefix="$prefix" \
		--from-file=access-key-id="$dir/s3-access" \
		--from-file=secret-access-key="$dir/s3-secret" \
		--from-file=public-key.asc="$dir/public-key.asc" \
		--dry-run=client -o yaml | "$@" apply -f - >/dev/null
}

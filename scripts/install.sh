#!/usr/bin/env bash
# Installs the whole platform on a fresh Ubuntu server from the bundle this
# script sits in. Running it twice with the same arguments changes nothing.
set -euo pipefail

bundle=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
# the versions file ships in the bundle
source "$bundle/versions.env"
# shellcheck disable=SC1091
# the manifest renderer, shared with the local environment
source "$bundle/manifests.sh"
# shellcheck disable=SC1091
# what the bundle was built from, so the image tags are the ones it carries
source "$bundle/bundle.env"

state_dir=/var/lib/sibilla
config_dir=/etc/sibilla
state_file="$state_dir/install.env"
# owned_marker is written before k3s is installed, so a failed install can be
# retried and a k3s this install did not make is still refused.
owned_marker="$state_dir/owned-by-sibilla-install"
password_file="$state_dir/admin-password"
kubeconfig=/etc/rancher/k3s/k3s.yaml
resolv_conf="$config_dir/resolv.conf"
host_resolv_conf=/etc/resolv.conf
namespace=sibilla-system
operator_namespace=supabase-operator

domain=""
admin_email=""
smtp_host=""
smtp_port="25"
smtp_sender="Sibilla"
smtp_user=""
smtp_password_file=""
smtp_password=""
smtp_from=""
with_test_mail=false
acme_email=""
tls_cert=""
tls_key=""
fix_firewall=false
# The most memory one app may ask for, in MiB (decision 0027).
max_app_memory=2048
# The proxies in front of the server, such as a CDN, as --trusted-proxies gave
# them: cloudflare and address ranges, comma separated. An upgrade keeps the
# record's unless it is given the option.
trusted_proxies=""
trusted_proxies_given=false
# Cloudflare's ranges as https://www.cloudflare.com/ips-v4 and ips-v6 publish
# them, fetched on the date below; docs/install.md says how to refresh them.
cloudflare_ranges_fetched=2026-12-01
cloudflare_ranges=173.245.48.0/20,103.21.244.0/22,103.22.200.0/22,103.31.4.0/22,141.101.64.0/18,108.162.192.0/18,190.93.240.0/20,188.114.96.0/20,197.234.240.0/22,198.41.128.0/17,162.158.0.0/15,104.16.0.0/13,104.24.0.0/14,172.64.0.0/13,131.0.72.0/22,2400:cb00::/32,2606:4700::/32,2803:f800::/32,2405:b500::/32,2405:8100::/32,2a06:98c0::/29,2c0f:f248::/32
# Backups to S3 (decision 0024): all four of endpoint, bucket, credentials and
# public key, or none. The prefix keeps two installs apart in one bucket.
backup_endpoint=""
backup_bucket=""
backup_region=""
backup_credentials_file=""
backup_public_key_file=""
backup_prefix=""
backup_access_key=""
backup_secret_key=""
# A prefix holding another install's backups is refused unless this is set: a
# rebuilt server takes its old one's over.
backup_take_over=false
# A restore of the platform database from its archive: the target, latest or a
# time, and the system identifier of the database whose archive it reads.
restore_platform=""
restore_from=""

# The architecture the bundle was built for, from bundle.env. A bundle built
# before the architecture was recorded held amd64 binaries only.
# shellcheck disable=SC2154 # SIBILLA_BUNDLE_ARCH comes from bundle.env
bundle_arch=${SIBILLA_BUNDLE_ARCH:-amd64}
# The kubelet configuration a cgroup v1 host needs, written only there.
kubelet_cgroup_v1_file=/etc/rancher/k3s/kubelet-cgroup-v1.yaml
# The pod and service networks k3s uses, which the host firewall has to let
# through, and where the rules that let them through are kept.
pod_network=10.42.0.0/16
service_network=10.43.0.0/16
systemd_dir=/etc/systemd/system

# The image tags the bundle carries, from bundle.env, and the URLs the summary
# prints; main sets them.
# shellcheck disable=SC2154 # SIBILLA_BUNDLE_VERSION comes from bundle.env
api_image="sibilla.local/sibilla-api:$SIBILLA_BUNDLE_VERSION"
router_image="sibilla.local/sibilla-router:$SIBILLA_BUNDLE_VERSION"
console_image="sibilla.local/sibilla-console:$SIBILLA_BUNDLE_VERSION"
# What a project's pods run is tagged by its content, so an upgrade that did
# not change it does not restart them.
# shellcheck disable=SC2154 # both tags come from bundle.env
functions_sync_image="sibilla.local/sibilla-api:$SIBILLA_BUNDLE_API_CONTENT_TAG"
backup_image="sibilla.local/sibilla-backup:$SIBILLA_BUNDLE_BACKUP_TAG"
# The commit's own date, from bundle.env. A bundle or an install record without
# one is from before the date was kept, and either side without one takes the
# other.
# shellcheck disable=SC2154 # SIBILLA_BUNDLE_BUILT comes from bundle.env
bundle_built=${SIBILLA_BUNDLE_BUILT:-}
mailpit_image=""
api_url=""
console_url=""

# What an upgrade keeps and where: the manifests the server runs, and a dump of
# the platform database for the case where a migration did not leave the version
# before it working (decision 0022). They are built from state_dir when they are
# used, not here, so a test that moves state_dir moves them too.
manifests_dir() { printf '%s/manifests' "$state_dir"; }
manifests_kept() { printf '%s/manifests.previous' "$state_dir"; }
backups_dir() { printf '%s/backups' "$state_dir"; }
backups_kept=5
# The install's id, which the bucket keeps under the prefix it writes to.
install_id_file() { printf '%s/install-id' "$state_dir"; }
# How long an upgrade waits for the projects to settle, and for the new platform
# to come up, before it gives up.
settle_timeout=600
platform_timeout=600
# How long a backup key change waits for every project's full base backup.
rekey_timeout=1800
# How long a restore of the platform database may take, the base backup's
# fetch and the recovery together.
platform_restore_timeout=25200
upgrade=false
# Set by the upgrade: where the dump is, and the projects it moved and left.
dump_file=""
projects_moved=""
projects_left=""

note() { printf '   > %s\n' "$*"; }
die() { printf 'install: %s\n' "$*" >&2; exit 1; }
step() { printf '\n==> %s\n' "$*"; }

usage() {
	cat <<'EOF'
usage: sudo ./install.sh --domain <domain> --admin-email <email> [options]
       sudo ./install.sh --upgrade [backup options] [--trusted-proxies <list>]
       sudo ./install.sh --restore-platform <latest|time> [--restore-from <id>] < private-key.asc

  --domain <d>          the domain projects live under: a project is
                        <ref>.<d>, the API api.<d>, the console console.<d>
  --admin-email <e>     the first user, and the address the admin password
                        belongs to
  --upgrade             move the install on this server to the bundle this
                        script is in, and its projects with it. It takes no
                        other option but the backup ones, which turn backups
                        on (or change them) on a running install, and
                        --trusted-proxies: everything else is in the install
                        record and in the cluster
  --with-test-mail      install Mailpit at mail.<domain> and send every
                        project's mail there (test installs only)
  --smtp-host <h>       the SMTP server a project's auth sends mail through
  --smtp-port <p>       its port, 25 by default
  --smtp-sender <name>  the sender name that mail carries
  --smtp-from <address> the sender address mail carries, admin@<domain> by
                        default
  --smtp-user <u>       the user the mail server asks for
  --smtp-password-file <file>
                        the file holding its password, read once; it must not
                        be readable by anybody but you

  --acme-email <e>      get every certificate from Let's Encrypt, which
                        writes to this address about the account
  --tls-cert <file>     a certificate (PEM, with its chain) for *.<d>,
  --tls-key <file>      *.studio.<d> and *.site.<d>, and its key, instead of
                        Let's Encrypt
  --fix-firewall        let the pod and service networks through this host's
                        firewall, and keep the rules across a reboot
  --max-app-memory <MiB>
                        the most memory one project's app may ask for, 2048
                        by default
  --trusted-proxies <list>
                        the proxies in front of this server, whose
                        X-Forwarded-For names the visitor: cloudflare and
                        address ranges such as 203.0.113.0/24, comma
                        separated; none removes them

  --backup-s3-endpoint <url>
                        back every project up to this S3 endpoint, such as
                        https://s3.example.com; the four backup options go together
  --backup-s3-bucket <b> the bucket
  --backup-s3-credentials-file <file>
                        a file with the access key id on its first line and
                        the secret access key on its second; mode 600
  --backup-public-key <file>
                        the armored OpenPGP public key everything is encrypted
                        with. The private key never goes on the server
  --backup-s3-region <r> the bucket's region, us-east-1 by default
  --backup-prefix <p>   where this install's backups go in the bucket, the
                        domain by default
  --backup-take-over    write under a prefix that holds another install's
                        backups, as a server rebuilt from them does

  --restore-platform <latest|time>
                        restore the platform database from its archive, to
                        the newest second there or to an RFC 3339 time; the
                        private key comes on stdin and leaves with the restore
  --restore-from <id>   the system identifier of the database whose archive
                        to read, when the bucket has more than one
  -h, --help            this text

Every host answers on HTTPS (443); port 80 only redirects. Pass --acme-email,
or --tls-cert and --tls-key. To renew a certificate you brought, run the
install again with the new files. The admin password is written to
/var/lib/sibilla/admin-password (mode 600) and printed once.
EOF
}

parse_args() {
	while [ $# -gt 0 ]; do
		case "$1" in
		--domain) domain=${2:-}; shift 2 || die "--domain needs a value" ;;
		--admin-email) admin_email=${2:-}; shift 2 || die "--admin-email needs a value" ;;
		--with-test-mail) with_test_mail=true; shift ;;
		--smtp-host) smtp_host=${2:-}; shift 2 || die "--smtp-host needs a value" ;;
		--smtp-port) smtp_port=${2:-}; shift 2 || die "--smtp-port needs a value" ;;
		--smtp-sender) smtp_sender=${2:-}; shift 2 || die "--smtp-sender needs a value" ;;
		--smtp-from) smtp_from=${2:-}; shift 2 || die "--smtp-from needs a value" ;;
		--smtp-user) smtp_user=${2:-}; shift 2 || die "--smtp-user needs a value" ;;
		--smtp-password-file) smtp_password_file=${2:-}; shift 2 || die "--smtp-password-file needs a value" ;;
		--acme-email) acme_email=${2:-}; shift 2 || die "--acme-email needs a value" ;;
		--tls-cert) tls_cert=${2:-}; shift 2 || die "--tls-cert needs a value" ;;
		--tls-key) tls_key=${2:-}; shift 2 || die "--tls-key needs a value" ;;
		--fix-firewall) fix_firewall=true; shift ;;
		--max-app-memory) max_app_memory=${2:-}; shift 2 || die "--max-app-memory needs a value" ;;
		--trusted-proxies) trusted_proxies=${2:-}; trusted_proxies_given=true; shift 2 || die "--trusted-proxies needs a value" ;;
		--backup-s3-endpoint) backup_endpoint=${2:-}; shift 2 || die "--backup-s3-endpoint needs a value" ;;
		--backup-s3-bucket) backup_bucket=${2:-}; shift 2 || die "--backup-s3-bucket needs a value" ;;
		--backup-s3-region) backup_region=${2:-}; shift 2 || die "--backup-s3-region needs a value" ;;
		--backup-s3-credentials-file) backup_credentials_file=${2:-}; shift 2 || die "--backup-s3-credentials-file needs a value" ;;
		--backup-public-key) backup_public_key_file=${2:-}; shift 2 || die "--backup-public-key needs a value" ;;
		--backup-prefix) backup_prefix=${2:-}; shift 2 || die "--backup-prefix needs a value" ;;
		--backup-take-over) backup_take_over=true; shift ;;
		--restore-platform) restore_platform=${2:-}; shift 2 || die "--restore-platform needs a value" ;;
		--restore-from) restore_from=${2:-}; shift 2 || die "--restore-from needs a value" ;;
		--upgrade) upgrade=true; shift ;;
		-h | --help) usage; exit 0 ;;
		*) usage >&2; die "unknown argument: $1" ;;
		esac
	done
	check_backup_args
	check_trusted_proxies
	if [ -n "$restore_platform" ]; then
		check_restore_args
		return 0
	fi
	[ -z "$restore_from" ] || die "--restore-from goes with --restore-platform"
	if [ "$backup_take_over" = true ] && [ "$upgrade" = false ] && ! backups_wanted; then
		die "--backup-take-over goes with the backup options"
	fi
	if [ "$upgrade" = true ]; then
		[ $# -eq 0 ] || die "--upgrade takes no other option but the backup ones and --trusted-proxies"
		[ -z "$domain" ] && [ -z "$admin_email" ] && [ -z "$smtp_host" ] && [ -z "$tls_cert" ] &&
			[ -z "$acme_email" ] && [ -z "$smtp_user" ] && [ "$with_test_mail" = false ] &&
			[ "$fix_firewall" = false ] && [ "$max_app_memory" = 2048 ] ||
			die "--upgrade takes no other option but the backup ones and --trusted-proxies"
		return 0
	fi
	[ -n "$domain" ] || { usage >&2; die "--domain is required"; }
	[ -n "$admin_email" ] || { usage >&2; die "--admin-email is required"; }
	[[ "$domain" =~ ^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$ ]] ||
		die "--domain must be a DNS name, not '$domain'"
	[[ "$admin_email" == *@*.* ]] || die "--admin-email must be an email address, not '$admin_email'"
	if [ "$with_test_mail" = true ] && [ -n "$smtp_host" ]; then
		die "--with-test-mail and --smtp-host are two ways to choose mail: pick one"
	fi
	[ "$with_test_mail" = true ] || [ -n "$smtp_host" ] ||
		die "a project's auth sends mail: pass --smtp-host, or --with-test-mail for a test install"
	if [ "$with_test_mail" = true ]; then
		smtp_host="mailpit.$namespace.svc"
		smtp_port=25
		smtp_sender="Sibilla test mail"
	fi
	[[ "$smtp_port" =~ ^[0-9]+$ ]] || die "--smtp-port must be a port number, not '$smtp_port'"
	[[ "$max_app_memory" =~ ^[0-9]+$ ]] && [ "$max_app_memory" -ge 64 ] ||
		die "--max-app-memory must be a number of MiB, at least 64, not '$max_app_memory'"
	if [ -z "$smtp_from" ]; then
		smtp_from="admin@$domain"
	fi
	[[ "$smtp_from" == *@*.* ]] || die "--smtp-from must be an email address, not '$smtp_from'"
	# The test catcher takes no credentials, and the install refuses them
	# rather than writing a Secret Mailpit would ignore.
	if [ "$with_test_mail" = true ] && { [ -n "$smtp_user" ] || [ -n "$smtp_password_file" ]; }; then
		die "--with-test-mail takes no --smtp-user and no --smtp-password-file: the test catcher asks for neither"
	fi
	if [ -n "$smtp_user" ] && [ -z "$smtp_password_file" ]; then
		die "--smtp-user and --smtp-password-file go together: pass both, or neither"
	fi
	if [ -n "$smtp_password_file" ] && [ -z "$smtp_user" ]; then
		die "--smtp-user and --smtp-password-file go together: pass both, or neither"
	fi
	if [ -n "$acme_email" ] && { [ -n "$tls_cert" ] || [ -n "$tls_key" ]; }; then
		die "--acme-email and --tls-cert are two ways to get certificates: pick one"
	fi
	if [ -n "$acme_email" ]; then
		[[ "$acme_email" == *@*.* ]] || die "--acme-email must be an email address, not '$acme_email'"
	else
		[ -n "$tls_cert" ] && [ -n "$tls_key" ] ||
			die "every host is served on HTTPS: pass --acme-email for Let's Encrypt, or --tls-cert and --tls-key"
	fi
}

# check_restore_args takes --restore-platform alone, with --restore-from, and a
# target the restore can read.
check_restore_args() {
	[ "$upgrade" = false ] && [ -z "$domain" ] && [ -z "$admin_email" ] && [ -z "$smtp_host" ] && [ -z "$tls_cert" ] &&
		[ -z "$acme_email" ] && [ -z "$smtp_user" ] && [ "$with_test_mail" = false ] &&
		[ "$fix_firewall" = false ] && [ "$max_app_memory" = 2048 ] && ! backups_wanted && [ "$backup_take_over" = false ] &&
		[ "$trusted_proxies_given" = false ] ||
		die "--restore-platform takes no other option but --restore-from"
	[ "$restore_platform" = latest ] ||
		[[ "$restore_platform" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]+)?(Z|[+-][0-9]{2}:[0-9]{2})$ ]] ||
		die "--restore-platform takes latest or an RFC 3339 time such as 2026-11-27T10:00:05Z, not '$restore_platform'"
	[ -z "$restore_from" ] || [[ "$restore_from" =~ ^[0-9]+$ ]] ||
		die "--restore-from takes a database's system identifier, a number, not '$restore_from'"
}

# check_trusted_proxies takes cloudflare and address ranges, comma separated, or
# none for no proxy, and refuses anything else before the install changes a thing.
check_trusted_proxies() {
	[ "$trusted_proxies_given" = true ] || return 0
	local item
	local -a items
	trusted_proxies=${trusted_proxies// /}
	if [ "$trusted_proxies" = none ]; then
		trusted_proxies=""
		return 0
	fi
	IFS=, read -ra items <<<"$trusted_proxies"
	[ "${#items[@]}" -gt 0 ] || die "--trusted-proxies takes cloudflare, address ranges such as 203.0.113.0/24, or none"
	for item in "${items[@]}"; do
		[ "$item" = cloudflare ] || valid_range "$item" ||
			die "--trusted-proxies takes cloudflare and address ranges such as 203.0.113.0/24, comma separated, or none, not '$item'"
	done
	trusted_proxies=$(IFS=,; printf '%s' "${items[*]}")
}

# valid_range says whether the text is an IPv4 or an IPv6 range the platform
# reads (Go's netip.ParsePrefix): no zero before an IPv4 number, no zone.
valid_range() {
	local address=${1%/*} bits=${1##*/} octet
	[[ "$1" == */* ]] && [[ "$bits" =~ ^(0|[1-9][0-9]{0,2})$ ]] || return 1
	if [[ "$address" =~ ^(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})$ ]]; then
		for octet in "${BASH_REMATCH[@]:1}"; do
			[ "$octet" -le 255 ] || return 1
		done
		[ "$bits" -le 32 ]
		return
	fi
	valid_ipv6 "$address" && [ "$bits" -le 128 ]
}

# valid_ipv6 says whether the text is an IPv6 address: eight groups of up to
# four hex digits, or fewer with one :: standing for the rest.
valid_ipv6() {
	local address=$1 group groups=0
	local -a parts
	[[ "$address" =~ ^[0-9a-fA-F:]+$ ]] && [[ "$address" == *:*:* ]] || return 1
	[[ "$address" != *:::* ]] && [[ "${address#*::}" != *::* ]] || return 1
	if [[ "$address" == :[!:]* ]] || [[ "$address" == *[!:]: ]]; then
		return 1
	fi
	IFS=: read -ra parts <<<"${address//::/:}"
	for group in "${parts[@]}"; do
		[ -n "$group" ] || continue
		[ "${#group}" -le 4 ] || return 1
		groups=$((groups + 1))
	done
	if [[ "$address" == *::* ]]; then
		[ "$groups" -le 7 ]
	else
		[ "$groups" -eq 8 ]
	fi
}

# trusted_ranges is what Traefik and the platform get of --trusted-proxies: the
# ranges, with cloudflare spelled out as the ones this bundle pins.
trusted_ranges() {
	local item ranges=""
	local -a items
	IFS=, read -ra items <<<"$trusted_proxies"
	for item in "${items[@]}"; do
		[ "$item" != cloudflare ] || item=$cloudflare_ranges
		ranges="${ranges:+$ranges,}$item"
	done
	printf '%s' "$ranges"
}

# trusted_proxies_change says whether this run gives --trusted-proxies other
# than the record's.
trusted_proxies_change() {
	[ "$trusted_proxies_given" = true ] && [ "$trusted_proxies" != "$(state_value TRUSTED_PROXIES)" ]
}

# backups_wanted says whether this run was given backup settings.
backups_wanted() { [ -n "$backup_endpoint" ]; }

# check_backup_args takes the four backup options together or not at all.
check_backup_args() {
	local given=0
	[ -n "$backup_endpoint" ] && given=$((given + 1))
	[ -n "$backup_bucket" ] && given=$((given + 1))
	[ -n "$backup_credentials_file" ] && given=$((given + 1))
	[ -n "$backup_public_key_file" ] && given=$((given + 1))
	if [ "$given" -eq 0 ]; then
		[ -z "$backup_region" ] && [ -z "$backup_prefix" ] ||
			die "--backup-s3-region and --backup-prefix go with --backup-s3-endpoint, --backup-s3-bucket, --backup-s3-credentials-file and --backup-public-key"
		return 0
	fi
	[ "$given" -eq 4 ] ||
		die "backups need all four of --backup-s3-endpoint, --backup-s3-bucket, --backup-s3-credentials-file and --backup-public-key"
	[[ "$backup_endpoint" =~ ^https?://[^/]+/?$ ]] ||
		die "--backup-s3-endpoint must be a URL such as https://s3.example.com, not '$backup_endpoint'"
	[[ "$backup_bucket" =~ ^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$ ]] || die "--backup-s3-bucket must be a bucket name, not '$backup_bucket'"
	[ -n "$backup_region" ] || backup_region=us-east-1
	[ -z "$backup_prefix" ] || [[ "$backup_prefix" =~ ^[a-zA-Z0-9][a-zA-Z0-9._/-]*$ ]] ||
		die "--backup-prefix must be letters, digits, dots, dashes and slashes, not '$backup_prefix'"
}

# read_backup_files reads the credentials and the public key, and refuses a
# readable credentials file and a private key: neither belongs on the server.
read_backup_files() {
	backups_wanted || return 0
	[ -r "$backup_credentials_file" ] || die "cannot read --backup-s3-credentials-file $backup_credentials_file"
	local mode
	mode=$(stat -c '%a' "$backup_credentials_file") || die "cannot read the mode of $backup_credentials_file"
	[ "${mode: -2}" = "00" ] || die "$backup_credentials_file is readable by others (mode $mode): chmod 600 it first"
	backup_access_key=$(sed -n 1p "$backup_credentials_file" | tr -d '[:space:]')
	backup_secret_key=$(sed -n 2p "$backup_credentials_file" | tr -d '[:space:]')
	[ -n "$backup_access_key" ] && [ -n "$backup_secret_key" ] ||
		die "$backup_credentials_file must hold the access key id on its first line and the secret access key on its second"
	[ -r "$backup_public_key_file" ] || die "cannot read --backup-public-key $backup_public_key_file"
	if grep -q 'PRIVATE KEY' "$backup_public_key_file"; then
		die "$backup_public_key_file is a private key: give the server the public key alone, and keep the private one off it"
	fi
	grep -q -- '-----BEGIN PGP PUBLIC KEY BLOCK-----' "$backup_public_key_file" ||
		die "$backup_public_key_file is not an armored OpenPGP public key (gpg --armor --export)"
}

# ensure_backup_secret writes the backup settings the API and every project's
# sidecar read, and says (by its exit) whether they changed.
ensure_backup_secret() {
	backups_wanted || return 1
	local prefix=${backup_prefix:-$domain} wanted current
	wanted=$(printf '%s\n' "$backup_endpoint" "$backup_bucket" "$backup_region" "$prefix" "$backup_access_key" "$backup_secret_key" | sha256sum | cut -d' ' -f1)
	wanted="$wanted $(sha256sum "$backup_public_key_file" | cut -d' ' -f1)"
	current=$(k3s kubectl get secret -n "$namespace" sibilla-backup -o jsonpath='{.metadata.annotations.sibilla\.dev/settings}' 2>/dev/null || true)
	[ "$current" != "$wanted" ] || return 1
	backup_secret sibilla-backup |
		k3s kubectl annotate --local -f - "sibilla.dev/settings=$wanted" -o yaml |
		k3s kubectl apply -f - >/dev/null || die "cannot write the backup settings into the cluster"
	note "backups go to $backup_endpoint, bucket $backup_bucket, under $prefix/"
}

# backup_secret <name> prints this run's backup settings as a Secret.
backup_secret() {
	# On stdin, not the command line: a command line is visible in ps.
	printf '%s' "$backup_secret_key" | k3s kubectl create secret generic -n "$namespace" "$1" \
		--from-literal=endpoint="$backup_endpoint" \
		--from-literal=bucket="$backup_bucket" \
		--from-literal=region="$backup_region" \
		--from-literal=prefix="${backup_prefix:-$domain}" \
		--from-literal=access-key-id="$backup_access_key" \
		--from-file=secret-access-key=/dev/stdin \
		--from-file=public-key.asc="$backup_public_key_file" \
		--dry-run=client -o yaml
}

# install_id is this install's id, made the first time it is asked for.
install_id() {
	if [ ! -s "$(install_id_file)" ]; then
		mkdir -p "$state_dir"
		(umask 077 && od -An -N16 -tx1 /dev/urandom | tr -d ' \n' >"$(install_id_file)") ||
			die "cannot write $(install_id_file)"
	fi
	cat "$(install_id_file)"
}

# claim_backup_prefix <fresh|running> <settings Secret>: the prefix check. The
# bucket keeps the id of the install that writes under the prefix, and another
# install's id there is a refusal, unless --backup-take-over.
claim_backup_prefix() {
	local output claimed
	local -a args=(claim-prefix --id "$(install_id)")
	[ "$1" = fresh ] && args+=(--fresh)
	[ "$backup_take_over" = true ] && args+=(--take-over)
	if ! output=$(run_backup_pod sibilla-backup-claim "$2" "${args[@]}"); then
		printf '%s\n' "$output" | sed -n 's/.*FAILED: /install: /p' >&2
		return 1
	fi
	claimed=$(printf '%s\n' "$output" | sed -n 's/.*CLAIMED //p' | tail -1)
	note "backup prefix: ${claimed:-checked}"
}

# claim_prefix_on_upgrade checks the prefix an upgrade writes to: the one its
# backup options give, read from a Secret of their own until the check passes,
# or the one the cluster has.
claim_prefix_on_upgrade() {
	local rc=0
	if backups_wanted; then
		backup_secret sibilla-backup-claim | k3s kubectl apply -f - >/dev/null ||
			die "cannot write the backup settings to check"
		claim_backup_prefix running sibilla-backup-claim || rc=1
		k3s kubectl delete secret -n "$namespace" sibilla-backup-claim --ignore-not-found >/dev/null 2>&1 || true
	elif backups_installed; then
		claim_backup_prefix running sibilla-backup || rc=1
	fi
	return "$rc"
}

# run_backup_pod <name> <settings Secret> <args...>: runs one command of the
# backup image with those settings, prints its log, and says whether it worked.
run_backup_pod() {
	local name=$1 secret=$2 arg quoted="" manifest phase
	shift 2
	for arg in "$@"; do quoted="${quoted:+$quoted, }\"$arg\""; done
	manifest=$(mktemp)
	render_manifest "$bundle/deploy/backup-pod.yaml" "$manifest" \
		"NAME=$name" "BACKUP_IMAGE=$backup_image" "SETTINGS_SECRET=$secret" "ARGS=$quoted" || {
		rm -f "$manifest"
		printf 'cannot render the pod %s\n' "$name"
		return 1
	}
	k3s kubectl delete pod -n "$namespace" "$name" --ignore-not-found >/dev/null 2>&1 || true
	if ! k3s kubectl apply -f "$manifest" >/dev/null; then
		rm -f "$manifest"
		printf 'cannot start the pod %s\n' "$name"
		return 1
	fi
	rm -f "$manifest"
	phase=$(wait_pod_done "$name" 900)
	k3s kubectl logs -n "$namespace" "$name" 2>&1 || true
	k3s kubectl delete pod -n "$namespace" "$name" --ignore-not-found >/dev/null 2>&1 || true
	[ "$phase" = Succeeded ]
}

# wait_pod_done <pod> <seconds>: waits for a pod to end, and prints its phase.
wait_pod_done() {
	local pod=$1 deadline=$((SECONDS + $2)) phase=""
	while [ "$SECONDS" -lt "$deadline" ]; do
		phase=$(k3s kubectl get pod -n "$namespace" "$pod" -o jsonpath='{.status.phase}' 2>/dev/null || true)
		case "$phase" in
		Succeeded | Failed) break ;;
		esac
		sleep 3
	done
	printf '%s' "$phase"
}

# backups_state is on or off, as the platform's manifest is rendered with.
backups_state() {
	if backups_installed; then printf on; else printf off; fi
}

# platform_database_restarts says whether applying this bundle restarts the
# platform database: its backup sidecar is new, or runs another image.
platform_database_restarts() {
	local running
	backups_installed || return 1
	running=$(k3s kubectl get statefulset -n "$namespace" sibilla-db \
		-o jsonpath='{.spec.template.spec.containers[?(@.name=="backup")].image}' 2>/dev/null || true)
	[ "$running" != "$backup_image" ]
}

# warn_if_backups_off is the last line of every install and upgrade without
# backups.
warn_if_backups_off() {
	backups_installed && return 0
	printf 'install: warning: backups are off, so a lost disk loses every project and the platform: turn them on with --upgrade and the backup options (Backups in docs/install.md)\n' >&2
}

# keep_previous_backup_key copies the public key the cluster backs up with now,
# before this run writes its own, so the run can tell whether the key changes.
keep_previous_backup_key() {
	previous_backup_key=""
	backups_wanted && backups_installed || return 0
	previous_backup_key=$(mktemp)
	k3s kubectl get secret -n "$namespace" sibilla-backup -o jsonpath='{.data.public-key\.asc}' |
		base64 -d >"$previous_backup_key" 2>/dev/null || previous_backup_key=""
}

# api_admin runs a sibilla-api admin command in the API, stdin passed through.
api_admin() { k3s kubectl exec -i -n "$namespace" deploy/sibilla-api -- /sibilla-api admin "$@"; }

# rekey_backups runs when the backup key changed: every project takes a full
# base backup and uploads its keys with the new key, and the platform database
# is dumped with it, so nothing a restore needs is encrypted with the old key
# only. It waits for them (bounded) and leaves what did not finish for the
# summary.
rekey_backups() {
	backup_key_change="" backup_key_failed=""
	[ -s "${previous_backup_key:-}" ] || return 0
	if cmp -s "$previous_backup_key" "$backup_public_key_file"; then
		rm -f "$previous_backup_key"
		return 0
	fi
	local old new job dumped
	old=$(api_admin backup-key fingerprint <"$previous_backup_key" 2>/dev/null) || old="an unreadable key"
	rm -f "$previous_backup_key"
	if ! new=$(api_admin backup-key fingerprint <"$backup_public_key_file"); then
		backup_key_change="unknown" backup_key_failed="the API cannot read the fingerprint of $backup_public_key_file"
		return 0
	fi
	[ "$old" != "$new" ] || return 0
	step "the backup key changed from ${old: -16} to ${new: -16}: new backups with it"
	backup_key_change=${new: -16}
	job="sibilla-platform-dump-key-$(date -u +%Y%m%d%H%M%S)"
	k3s kubectl create job -n "$namespace" "$job" --from=cronjob/sibilla-platform-dump >/dev/null || job=""
	if ! wait_rekeyed "$new"; then
		backup_key_failed="some projects are not on the new key yet (above)"
	fi
	if [ -z "$job" ]; then
		printf '  platform database: the dump did not start\n'
		backup_key_failed="${backup_key_failed:+$backup_key_failed; }the platform dump did not start"
	elif k3s kubectl wait -n "$namespace" "job/$job" --for=condition=Complete --timeout=600s >/dev/null 2>&1; then
		dumped=$(k3s kubectl logs -n "$namespace" "job/$job" -c upload 2>/dev/null | sed -n 's/.*dumped to //p' | tail -1)
		printf '  platform database: %s\n' "${dumped:-dumped}"
	else
		printf '  platform database: the dump did not finish: k3s kubectl logs -n %s job/%s -c upload\n' "$namespace" "$job"
		backup_key_failed="${backup_key_failed:+$backup_key_failed; }the platform dump did not finish"
	fi
}

# wait_rekeyed runs the API's wait for every project to be on the key. Exit 3 is
# a pod of the API from before the change, which is on its way out.
wait_rekeyed() {
	local attempt rc
	for attempt in 1 2 3 4 5 6; do
		rc=0
		api_admin backup-key wait --key "$1" --timeout "$((rekey_timeout / 60))m" || rc=$?
		[ "$rc" -eq 3 ] || return "$rc"
		[ "$attempt" -eq 6 ] || sleep 10
	done
	return 1
}

# backups_installed says whether the cluster has backup settings, which is what
# an upgrade without backup options keeps.
backups_installed() { k3s kubectl get secret -n "$namespace" sibilla-backup >/dev/null 2>&1; }

# apply_backup_manifest applies the platform database's dump schedule when
# backups are on.
apply_backup_manifest() {
	backups_installed || return 0
	render_manifest "$bundle/deploy/backup.yaml" "$(manifests_dir)/backup.yaml" \
		"PLATFORM_POSTGRES_IMAGE=$PLATFORM_POSTGRES_IMAGE" "BACKUP_IMAGE=$backup_image" "IMAGE_PULL_POLICY=IfNotPresent" ||
		die "cannot render the backup manifest"
	k3s kubectl apply -f "$(manifests_dir)/backup.yaml" >/dev/null || die "cannot apply the backup manifest"
}

# check_certificate refuses a certificate that would leave a host unverifiable:
# it must cover the platform hosts and any project and Studio host, and the key
# must be its own.
check_certificate() {
	local host
	command -v openssl >/dev/null || die "checking --tls-cert needs openssl (apt-get install openssl)"
	[ -r "$tls_cert" ] || die "cannot read --tls-cert $tls_cert"
	[ -r "$tls_key" ] || die "cannot read --tls-key $tls_key"
	openssl x509 -in "$tls_cert" -noout -checkend 86400 >/dev/null ||
		die "$tls_cert is not a certificate, or it expires within a day"
	for host in "console.$domain" "api.$domain" "any-project.$domain" "any-project.studio.$domain" "any-project.site.$domain"; do
		openssl x509 -in "$tls_cert" -noout -checkhost "$host" | grep -q ' does match ' ||
			die "$tls_cert does not cover $host: it needs *.$domain, *.studio.$domain and *.site.$domain"
	done
	[ "$(openssl x509 -in "$tls_cert" -noout -pubkey)" = "$(openssl pkey -in "$tls_key" -pubout 2>/dev/null)" ] ||
		die "$tls_key is not the key of $tls_cert"
}

# --- preflight ------------------------------------------------------------------

require_root() {
	[ "$(id -u)" -eq 0 ] || die "run this as root: sudo ./install.sh ..."
}

require_arch() {
	local host
	host=$(uname -m)
	case "$bundle_arch" in
	amd64) [ "$host" = x86_64 ] || die "this is the amd64 bundle, and this machine is $host" ;;
	arm64) [ "$host" = aarch64 ] || die "this is the arm64 bundle, and this machine is $host" ;;
	*) die "the bundle names the architecture '$bundle_arch', which is neither amd64 nor arm64" ;;
	esac
	command -v systemctl >/dev/null || die "this install needs systemd"
	command -v curl >/dev/null || die "this install needs curl (apt-get install curl)"
}

# verify_bundle refuses a bundle whose files are not the pinned ones, so a
# truncated copy or a swapped binary is caught before anything runs as root.
verify_bundle() {
	local file want
	step "checking the bundle"
	for file in k3s helm images.tar "charts/$OPERATOR_CHART.tgz" charts/cert-manager.tgz; do
		[ -f "$bundle/$file" ] || die "the bundle has no $file"
	done
	[ -f "$bundle/SHA256SUMS" ] || die "the bundle has no SHA256SUMS"
	(cd "$bundle" && sha256sum -c --quiet SHA256SUMS) ||
		die "the bundle does not match its SHA256SUMS: copy it again"
	case "$bundle_arch" in
	amd64)
		want=$K3S_SHA256_AMD64
		[ "$(sha256sum "$bundle/k3s" | cut -d' ' -f1)" = "$want" ] ||
			die "$bundle/k3s is not the pinned k3s $K3S_VERSION for amd64 (sha256 $want)"
		want=$HELM_SHA256_AMD64
		[ "$(sha256sum "$bundle/helm" | cut -d' ' -f1)" = "$want" ] ||
			die "$bundle/helm is not the pinned helm $HELM_VERSION for amd64 (sha256 $want)"
		;;
	arm64)
		want=$K3S_SHA256_ARM64
		[ "$(sha256sum "$bundle/k3s" | cut -d' ' -f1)" = "$want" ] ||
			die "$bundle/k3s is not the pinned k3s $K3S_VERSION for arm64 (sha256 $want)"
		want=$HELM_SHA256_ARM64
		[ "$(sha256sum "$bundle/helm" | cut -d' ' -f1)" = "$want" ] ||
			die "$bundle/helm is not the pinned helm $HELM_VERSION for arm64 (sha256 $want)"
		;;
	esac
	note "k3s $K3S_VERSION, helm $HELM_VERSION and the chart are the pinned $bundle_arch ones"
}

# state_value <key>: one value out of the install record, empty when there is none.
state_value() {
	[ -f "$state_file" ] || return 0
	sed -n "s/^$1=//p" "$state_file" | tail -1
}

# already_installed says whether this exact install has been done: the record
# exists and every argument matches it.
already_installed() {
	[ -f "$state_file" ] || return 1
	[ "$(state_value DOMAIN)" = "$domain" ] &&
		[ "$(state_value ADMIN_EMAIL)" = "$admin_email" ] &&
		[ "$(state_value SMTP_HOST)" = "$smtp_host" ] &&
		[ "$(state_value SMTP_PORT)" = "$smtp_port" ] &&
		[ "$(state_value SMTP_SENDER)" = "$smtp_sender" ] &&
		[ "$(state_value SMTP_FROM)" = "$smtp_from" ] &&
		[ "$(state_value SMTP_USER)" = "$smtp_user" ] &&
		[ "$(state_value TEST_MAIL)" = "$with_test_mail" ] &&
		[ "$(state_value TLS)" = "$(tls_source)" ] &&
		[ "$(recorded_max_app_memory)" = "$max_app_memory" ] &&
		[ "$(state_value TRUSTED_PROXIES)" = "$trusted_proxies" ]
}

# recorded_max_app_memory is the record's app memory limit; a record from before
# apps has none, which is the default.
recorded_max_app_memory() {
	local recorded
	recorded=$(state_value MAX_APP_MEMORY)
	printf '%s' "${recorded:-2048}"
}

# tls_source is what the install record keeps of the certificate choice: the
# ACME address, or "own" for a certificate the operator brings, whose files may
# change on every run.
tls_source() {
	if [ -n "$acme_email" ]; then printf 'acme:%s' "$acme_email"; else printf own; fi
}

# smtp_credentials_changed says whether this run's credentials differ from the
# ones the cluster has. Without a password file it is never a change: the
# record and the arguments already matched.
smtp_credentials_changed() {
	smtp_credentials_wanted || return 1
	! smtp_secret_matches
}

# restart_api makes the API read the Secret again, which is where it takes the
# mail credentials from at start. The reconciler then brings every project to
# the new generation.
restart_api() {
	k3s kubectl rollout restart deployment/sibilla-api -n "$namespace" >/dev/null ||
		die "cannot restart the API with the new mail credentials"
	k3s kubectl rollout status deployment/sibilla-api -n "$namespace" --timeout=600s >/dev/null ||
		die "the API did not come back after the new mail credentials"
}

# refuse_foreign_k3s refuses a machine whose k3s this install did not make.
# Anything else may own port 80, 5432 or the kubeconfig, and rewriting it would
# take somebody else's cluster away.
refuse_foreign_k3s() {
	if [ ! -f "$owned_marker" ] &&
		{ [ -e /etc/systemd/system/k3s.service ] || [ -d /var/lib/rancher/k3s ]; }; then
		die "this machine already runs k3s that this install did not make. Remove it first, or install on a fresh server."
	fi
}

# host_listeners <port>: the sockets that would fight the platform for a port. One
# bound to another interface, as Tailscale's are, keeps its port there.
host_listeners() {
	ss -Hltnp "sport = :$1" 2>/dev/null | awk -v main="$(main_device)" '
		match($4, /%[^:]+/) {
			device = substr($4, RSTART + 1, RLENGTH - 1)
			if (device != main && device != "lo") next
		}
		{ print }'
}

# device_listeners <port>: the other interfaces something listens on.
device_listeners() {
	ss -Hltn "sport = :$1" 2>/dev/null | awk -v main="$(main_device)" '
		match($4, /%[^:]+/) {
			device = substr($4, RSTART + 1, RLENGTH - 1)
			if (device != main && device != "lo" && !seen[device]++) print device
		}'
}

main_device() {
	ip route show default 2>/dev/null | awk '{ for (i = 1; i < NF; i++) if ($i == "dev") { print $(i + 1); exit } }'
}

port_free() { # port
	[ -z "$(host_listeners "$1")" ]
}

port_listener() { # port
	host_listeners "$1" | tail -1
}

# our_k3s_running says whether the k3s holding the ports is the one this
# install made: a retry after a failed install finds its own k3s on 80.
our_k3s_running() {
	[ -f "$owned_marker" ] && systemctl is-active --quiet k3s.service
}

# refuse_taken_ports refuses before k3s starts, because the ingress binds 80
# and the 5432 router is a LoadBalancer the node answers on directly.
refuse_taken_ports() {
	if our_k3s_running; then
		return 0
	fi
	local port
	for port in 80 443 5432; do
		port_free "$port" ||
			die "port $port is taken, and the platform needs it. What listens: $(port_listener "$port")"
	done
}

# --- the host's cgroup version --------------------------------------------------

# host_on_cgroup_v1 says whether the host mounts cgroup v1, as Ubuntu 20.04 does.
# k3s 1.37's kubelet refuses such a host unless its configuration file says
# failCgroupV1: false, and there is no flag for it.
host_on_cgroup_v1() {
	[ "$(stat -fc %T /sys/fs/cgroup/)" != cgroup2fs ]
}

write_kubelet_cgroup_v1_config() {
	mkdir -p "$(dirname "$kubelet_cgroup_v1_file")"
	cat >"$kubelet_cgroup_v1_file" <<-'EOF'
		apiVersion: kubelet.config.k8s.io/v1beta1
		kind: KubeletConfiguration
		failCgroupV1: false
	EOF
}

# --- the firewall ---------------------------------------------------------------

# firewall_blockers prints the lines of `iptables -S` that would drop what the
# pods and the host send each other, before anything lets them through.
firewall_blockers() {
	awk -v nets="$pod_network $service_network" '
		BEGIN {
			count = split(nets, net, " ")
			for (i = 1; i <= count; i++) {
				net_first[i] = address_of(net[i])
				net_size[i] = size_of(net[i])
			}
			chains = 0
			rules = 0
		}

		function address_of(cidr,   octet) {
			split(cidr, octet, /[.\/]/)
			return octet[1] * 16777216 + octet[2] * 65536 + octet[3] * 256 + octet[4]
		}

		function size_of(cidr,   octet) {
			split(cidr, octet, /[.\/]/)
			if (octet[5] == "")
				return 1
			return 2 ^ (32 - octet[5])
		}

		function overlaps_our_networks(value,   i, first, size) {
			if (value == "" || value == "!")
				return 0
			for (i = 1; i <= count; i++) {
				if (value == net[i])
					return 1
				if (value !~ /^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+(\/[0-9]+)?$/)
					continue
				first = address_of(value)
				size = size_of(value)
				if (first <= net_first[i] && net_first[i] < first + size)
					return 1
				if (net_first[i] <= first && first < net_first[i] + net_size[i])
					return 1
			}
			return 0
		}

		function drops_everything(name, seen,   i) {
			if (seen[name])
				return 0
			seen[name] = 1
			for (i = 1; i <= rules; i++) {
				if (rule_chain[i] != name || rule_narrowed[i])
					continue
				if (rule_target[i] == "DROP" || rule_target[i] == "REJECT")
					return 1
				if (drops_everything(rule_target[i], seen))
					return 1
			}
			return 0
		}

		/^-P / {
			chains++
			chain_name[chains] = $2
			chain_policy[chains] = $3
			next
		}

		/^-A / {
			rules++
			rule_chain[rules] = $2
			rule_text[rules] = $0
			rule_target[rules] = ""
			rule_narrowed[rules] = 0
			rule_names_nets[rules] = 0
			for (i = 3; i <= NF; i++) {
				if ($i == "-j" || $i == "-g") {
					rule_target[rules] = $(i + 1)
					i++
					continue
				}
				if ($i == "--reject-with") {
					i++
					continue
				}
				if ($i == "-s" || $i == "-d") {
					if (overlaps_our_networks($(i + 1)))
						rule_names_nets[rules] = 1
					else
						rule_narrowed[rules] = 1
					i++
					continue
				}
				if ($i ~ /^-/ || $i == "!")
					rule_narrowed[rules] = 1
			}
		}

		END {
			for (i = 1; i <= rules; i++) {
				if (!rule_names_nets[i] || printed[i])
					continue
				# kube-proxy rejects a service with no endpoints yet in its own
				# chains: that is our k3s, still there when the install runs again.
				if (rule_chain[i] ~ /^KUBE-/)
					continue
				if (rule_target[i] == "DROP" || rule_target[i] == "REJECT" ||
					drops_everything(rule_target[i], seen)) {
					print rule_text[i]
					printed[i] = 1
				}
			}
			for (c = 1; c <= 2; c++) {
				name = (c == 1) ? "INPUT" : "FORWARD"
				reached = 1
				for (i = 1; i <= rules; i++) {
					if (rule_chain[i] != name || printed[i] || !reached)
						continue
					if (rule_names_nets[i] && rule_target[i] == "ACCEPT")
						reached = 0
					else if (!rule_narrowed[i] &&
						(rule_target[i] == "DROP" || rule_target[i] == "REJECT" ||
						 drops_everything(rule_target[i], seen)))
						print rule_text[i]
				}
				if (!reached)
					continue
				for (i = 1; i <= chains; i++)
					if (chain_name[i] == name && chain_policy[i] == "DROP")
						print "-P " name " DROP"
			}
		}
	'
}

# firewall_fix_commands is the script that lets the pod and service networks
# through, at the top of the chains: what they send, the replies to it, and what
# the ingress and the router hand them, which the kernel marks as DNAT. A port
# another service listens on, on an interface of its own, stays that service's:
# the ingress would otherwise take it on every address of the host.
firewall_fix_commands() {
	local net device port
	printf '#!/bin/sh\n# Written by the Sibilla install.\n'
	for net in "$pod_network" "$service_network"; do
		firewall_rule "" INPUT "-s $net"
		firewall_rule "" FORWARD "-s $net"
	done
	firewall_rule "" FORWARD "-d $pod_network -m conntrack --ctstate RELATED,ESTABLISHED,DNAT"
	for port in 80 443 5432; do
		device_listeners "$port" | while read -r device; do
			firewall_rule "-t nat " PREROUTING "-i $device -p tcp --dport $port"
		done
	done
}

firewall_rule() { # table chain match
	printf 'iptables %s-C %s %s -j ACCEPT 2>/dev/null || iptables %s-I %s 1 %s -j ACCEPT\n' \
		"$1" "$2" "$3" "$1" "$2" "$3"
}

# firewall_survives_reboot installs the rules script and the unit that runs it
# at boot, so the rules are back after the machine restarts.
firewall_survives_reboot() {
	local script="$config_dir/firewall.sh"
	local unit="$systemd_dir/sibilla-firewall.service"
	mkdir -p "$config_dir" "$(dirname "$unit")"
	firewall_fix_commands >"$script"
	chmod 0755 "$script"
	cat >"$unit" <<EOF
[Unit]
Description=Sibilla firewall rules
After=network-online.target netfilter-persistent.service
Wants=network-online.target
Before=k3s.service

[Install]
WantedBy=multi-user.target

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=$script
EOF
	systemctl daemon-reload
	systemctl enable sibilla-firewall.service >/dev/null 2>&1 || true
}

# check_firewall refuses a host whose firewall would drop what the pods and the
# host send each other. With --fix-firewall it adds the rules instead, and makes
# them survive a reboot.
check_firewall() {
	local text blockers
	command -v iptables >/dev/null || return 0
	text=$(iptables -S 2>/dev/null) || die "cannot read the firewall rules: iptables -S failed"
	blockers=$(printf '%s\n' "$text" | firewall_blockers)
	[ -n "$blockers" ] || return 0
	if [ "$fix_firewall" != true ]; then
		printf 'install: this firewall drops what the pods and the host send each other:\n' >&2
		printf '  %s\n' "$blockers" >&2
		printf 'install: run the install again with --fix-firewall, or run this as root and keep it across a reboot:\n' >&2
		firewall_fix_commands >&2
		die "the firewall is closed to the pod and service networks ($pod_network, $service_network)"
	fi
	note "opening the firewall to the pod and service networks, and keeping that across a reboot"
	firewall_survives_reboot
	bash "$config_dir/firewall.sh" || die "cannot add the firewall rules"
}

# --- the kubelet's resolv.conf --------------------------------------------------

# usable_resolvers drops what a pod cannot ask: the host's loopback, and
# Tailscale's MagicDNS, which answers SERVFAIL to a pod.
usable_resolvers() {
	awk '!/^127\./ && $0 != "100.100.100.100" && !seen[$0]++ && ++kept <= 3'
}

# write_resolv_conf gives the kubelet a resolv.conf without the host's search
# domains. With them, and ndots:5, every in-cluster lookup from Go also waits on
# the host's resolvers, seconds per query.
write_resolv_conf() {
	local servers server
	servers=$(awk '$1 == "nameserver" { print $2 }' "$host_resolv_conf" | usable_resolvers)
	if [ -z "$servers" ] && command -v resolvectl >/dev/null; then
		# systemd-resolved keeps the real resolvers per link; the stub
		# resolv.conf only ever names 127.0.0.53. Another link's may be a
		# tunnel's own, which a pod cannot use.
		servers=$(resolvectl dns "$(main_device)" 2>/dev/null |
			{ grep -oE '([0-9]{1,3}\.){3}[0-9]{1,3}' || true; } | usable_resolvers)
	fi
	[ -n "$servers" ] ||
		die "no nameserver to give the kubelet: /etc/resolv.conf has only loopback resolvers and resolvectl named none"
	mkdir -p "$config_dir"
	{
		echo "# Written by the Sibilla install. The kubelet hands this to every pod."
		echo "# The host's search domains are left out on purpose: with them every"
		echo "# in-cluster lookup from Go also waits on the host's resolvers."
		for server in $servers; do echo "nameserver $server"; done
	} >"$resolv_conf"
	note "kubelet resolv.conf: $(awk '$1 == "nameserver" { printf "%s ", $2 }' "$resolv_conf")"
}

# --- the host -------------------------------------------------------------------

# raise_inotify_limit lifts fs.inotify.max_user_instances, because Envoy aborts
# at the kernel default of 128. It is per user on the whole host, not namespaced.
raise_inotify_limit() {
	local current
	current=$(cat /proc/sys/fs/inotify/max_user_instances)
	if [ "$current" -ge "$INOTIFY_WANTED" ]; then
		return 0
	fi
	printf 'fs.inotify.max_user_instances = %s\n' "$INOTIFY_WANTED" >/etc/sysctl.d/90-sibilla.conf
	sysctl -q -p /etc/sysctl.d/90-sibilla.conf >/dev/null
	note "fs.inotify.max_user_instances raised from $current to $INOTIFY_WANTED (persisted in /etc/sysctl.d/90-sibilla.conf)"
}

# --- k3s ------------------------------------------------------------------------

install_k3s() {
	step "installing k3s $K3S_VERSION"
	install -m 0755 "$bundle/k3s" /usr/local/bin/k3s
	mkdir -p /etc/rancher/k3s
	cat >/etc/rancher/k3s/config.yaml <<EOF
# Written by the Sibilla install.
resolv-conf: $resolv_conf
EOF
	if host_on_cgroup_v1; then
		write_kubelet_cgroup_v1_config
		printf 'kubelet-arg:\n  - config=%s\n' "$kubelet_cgroup_v1_file" >>/etc/rancher/k3s/config.yaml
		note "this host mounts cgroup v1, which the kubelet refuses unless told to accept it: wrote $kubelet_cgroup_v1_file. A host on cgroup v2 (Ubuntu 22.04 and later) needs none of this"
	fi
	cat >/etc/systemd/system/k3s.service <<'EOF'
[Unit]
Description=Lightweight Kubernetes
Documentation=https://k3s.io
Wants=network-online.target
After=network-online.target

[Install]
WantedBy=multi-user.target

[Service]
Type=notify
EnvironmentFile=-/etc/default/%N
EnvironmentFile=-/etc/sysconfig/%N
KillMode=process
Delegate=yes
User=root
LimitNOFILE=1048576
LimitNPROC=infinity
LimitCORE=infinity
TasksMax=infinity
TimeoutStartSec=0
Restart=always
RestartSec=5s
ExecStartPre=-/sbin/modprobe br_netfilter
ExecStartPre=-/sbin/modprobe overlay
ExecStart=/usr/local/bin/k3s server
EOF
	systemctl daemon-reload
	systemctl enable k3s.service >/dev/null 2>&1
	systemctl restart k3s.service
	note "waiting for the node"
	local _
	for _ in $(seq 90); do
		[ -f "$kubeconfig" ] && k3s kubectl get nodes 2>/dev/null | grep -q ' Ready ' && break
		sleep 2
	done
	k3s kubectl wait --for=condition=Ready node --all --timeout=300s >/dev/null ||
		die "the node did not become ready: journalctl -u k3s"
	# The Helm CLI and everything after it talk to the same cluster as k3s
	# kubectl does; without this helm looks for a kubeconfig on localhost:8080.
	export KUBECONFIG="$kubeconfig"
	note "node ready"
}

# --- images ---------------------------------------------------------------------

import_images() {
	step "importing the platform images"
	k3s ctr images import "$bundle/images.tar" >/dev/null || die "cannot import $bundle/images.tar"
	local image present
	# Read whole first: grep -q closes the pipe at its match, and with pipefail
	# the list it cuts short counts as a failure.
	present=$(k3s ctr images ls -q) || die "cannot list the images of the cluster"
	for image in "$api_image" "$functions_sync_image" "$router_image" "$console_image" "$backup_image"; do
		grep -qx "$image" <<<"$present" || die "$image is not in the cluster after the import"
	done
	note "api, console, router and backup imported"
}

# --- the operator and the platform ----------------------------------------------

install_operator() {
	step "installing the $OPERATOR_CHART chart $CHART_VERSION"
	install -m 0755 "$bundle/helm" /usr/local/bin/helm
	timeout 600 helm upgrade --install "$OPERATOR_CHART" \
		"$bundle/charts/$OPERATOR_CHART.tgz" \
		--namespace "$operator_namespace" --create-namespace \
		--wait --timeout 10m >/dev/null ||
		die "the operator chart did not install and become ready"
	note "operator ready"
}

# --- HTTPS -----------------------------------------------------------------------

# install_https makes Traefik serve every host on 443 and redirect 80 (decision
# 0018): with the operator's certificate as the default one, or with cert-manager
# and Let's Encrypt.
install_https() {
	step "setting up HTTPS"
	mkdir -p "$state_dir/manifests"
	k3s kubectl create namespace "$namespace" >/dev/null 2>&1 || true
	# k3s installs Traefik's CRDs a little after the node is ready. kubectl wait
	# fails at once on a CRD with no status yet, so poll the condition instead.
	# The platform uses two of them: the TLSStore that holds the default
	# certificate and the compress middleware of every project's site.
	local crd established _
	for crd in tlsstores.traefik.io middlewares.traefik.io; do
		established=""
		for _ in $(seq 120); do
			established=$(k3s kubectl get crd "$crd" \
				-o jsonpath='{.status.conditions[?(@.type=="Established")].status}' 2>/dev/null || true)
			[ "$established" = True ] && break
			sleep 5
		done
		[ "$established" = True ] || die "Traefik's $crd CRD did not appear"
	done
	if [ -n "$acme_email" ]; then
		install_cert_manager
		render_manifest "$bundle/deploy/letsencrypt.yaml" "$state_dir/manifests/letsencrypt.yaml" \
			"ACME_EMAIL=$acme_email" || die "cannot render the Let's Encrypt issuer"
		k3s kubectl apply -f "$state_dir/manifests/letsencrypt.yaml" >/dev/null ||
			die "cannot apply the Let's Encrypt issuer"
		local hosts="api.$domain, console.$domain"
		[ "$with_test_mail" = true ] && hosts="$hosts, mail.$domain"
		render_https "$bundle" "$state_dir/manifests" "$domain" letsencrypt "$hosts" "$(trusted_ranges)" ||
			die "cannot render the HTTPS manifests"
		k3s kubectl apply -f "$state_dir/manifests/https.yaml" -f "$state_dir/manifests/https-certificate.yaml" >/dev/null ||
			die "cannot apply the HTTPS manifests"
		note "Let's Encrypt issues the platform certificate once api.$domain and console.$domain reach this server on port 80"
	else
		apply_own_certificate
		render_https "$bundle" "$state_dir/manifests" "$domain" "" "" "$(trusted_ranges)" ||
			die "cannot render the HTTPS manifests"
		k3s kubectl apply -f "$state_dir/manifests/https.yaml" >/dev/null ||
			die "cannot apply the HTTPS manifests"
		note "every host is served with $tls_cert"
	fi
}

install_cert_manager() {
	note "installing cert-manager $CERT_MANAGER_CHART_VERSION"
	timeout 600 helm upgrade --install cert-manager "$bundle/charts/cert-manager.tgz" \
		--namespace cert-manager --create-namespace --set crds.enabled=true \
		--wait --timeout 10m >/dev/null ||
		die "cert-manager did not install and become ready"
}

# apply_own_certificate writes the operator's certificate into the Secret the
# default TLSStore names; Traefik picks a changed Secret up on its own.
apply_own_certificate() {
	k3s kubectl create secret tls sibilla-tls -n "$namespace" --cert "$tls_cert" --key "$tls_key" \
		--dry-run=client -o yaml | k3s kubectl apply -f - >/dev/null ||
		die "cannot write the certificate into the cluster"
}

# wait_platform_certificate waits for Let's Encrypt, but a certificate that is
# not there yet is no reason to fail the install: DNS may still be on its way.
wait_platform_certificate() {
	[ -n "$acme_email" ] || return 0
	k3s kubectl wait -n "$namespace" --for=condition=Ready certificate/sibilla-platform --timeout=300s >/dev/null 2>&1 && return 0
	printf 'install: warning: Let'"'"'s Encrypt has not issued the platform certificate yet. Check that api.%s and console.%s resolve to this server and that port 80 is open, then: k3s kubectl describe certificate -n %s sibilla-platform\n' \
		"$domain" "$domain" "$namespace" >&2
}

# read_smtp_password reads --smtp-password-file once, into a variable no command
# line or log carries. A file others can read is refused.
read_smtp_password() {
	[ -n "$smtp_password_file" ] || return 0
	[ -r "$smtp_password_file" ] || die "cannot read --smtp-password-file $smtp_password_file"
	local mode
	mode=$(stat -c '%a' "$smtp_password_file") ||
		die "cannot read the mode of $smtp_password_file"
	if [ "${mode: -2}" != "00" ]; then
		die "$smtp_password_file is readable by others (mode $mode): chmod 600 it first"
	fi
	# A trailing newline from an editor or an echo is not part of the password.
	smtp_password=$(cat "$smtp_password_file") || die "cannot read $smtp_password_file"
	smtp_password=${smtp_password%$'\n'}
	[ -n "$smtp_password" ] || die "$smtp_password_file is empty"
}

# smtp_credentials_wanted says whether this install has credentials to write.
smtp_credentials_wanted() { [ -n "$smtp_user" ]; }

# smtp_credentials_dir is where the API reads the Secret from, empty when the
# platform sends mail with no credentials.
smtp_credentials_dir() {
	if smtp_credentials_wanted; then printf /etc/sibilla-smtp; fi
}

# smtp_secret_matches says whether the Secret already holds exactly these
# credentials. The password is compared with what the Secret holds, which is a
# place it may live: the install record never carries it, nor a hash of it.
smtp_secret_matches() {
	local user password
	user=$(k3s kubectl get secret -n "$namespace" sibilla-smtp -o jsonpath='{.data.user}' 2>/dev/null | base64 -d 2>/dev/null) || return 1
	password=$(k3s kubectl get secret -n "$namespace" sibilla-smtp -o jsonpath='{.data.password}' 2>/dev/null | base64 -d 2>/dev/null) || return 1
	[ "$user" = "$smtp_user" ] && [ "$password" = "$smtp_password" ]
}

# ensure_smtp_secret writes the mail credentials into the Secret the API reads,
# with a generation so every project follows. The password goes in on stdin: a
# command line is visible in ps.
ensure_smtp_secret() {
	if ! smtp_credentials_wanted; then
		# Credentials an earlier run with a password file wrote: this run has
		# none, so they go, or the platform would keep sending with them.
		k3s kubectl delete secret -n "$namespace" sibilla-smtp --ignore-not-found >/dev/null 2>&1 || true
		return 0
	fi
	if smtp_secret_matches; then
		return 0
	fi
	local generation
	generation=$(head -c 16 /dev/urandom | od -An -tx1 | tr -d ' \n')
	printf '%s' "$smtp_password" | k3s kubectl create secret generic -n "$namespace" sibilla-smtp \
		--from-literal=user="$smtp_user" \
		--from-literal=generation="$generation" \
		--from-file=password=/dev/stdin \
		--dry-run=client -o yaml | k3s kubectl apply -f - >/dev/null ||
		die "cannot write the mail credentials into the cluster"
	note "mail credentials written for $smtp_user"
}

# ensure_database_password generates the platform database's password once and
# keeps it in a Secret: it is in no manifest, so applying one cannot reset it.
ensure_database_password() {
	if k3s kubectl get secret -n "$namespace" sibilla-db >/dev/null 2>&1; then
		return 0
	fi
	local password
	password=$(head -c 32 /dev/urandom | base64 | tr -d '=+/' | head -c 40)
	# On stdin, not the command line: a command line is visible in ps.
	printf '%s' "$password" | k3s kubectl create secret generic -n "$namespace" sibilla-db --from-file=password=/dev/stdin >/dev/null ||
		die "cannot create the platform database password"
	unset password
}

install_platform() {
	step "installing the platform for $domain"
	k3s kubectl create namespace "$namespace" >/dev/null 2>&1 || true
	ensure_database_password
	ensure_smtp_secret
	ensure_backup_secret || true
	if backups_installed; then
		claim_backup_prefix fresh sibilla-backup || die "the backup prefix ${backup_prefix:-$domain}/ is not this install's"
	fi
	render_platform "$bundle" "$state_dir/manifests" \
		"DOMAIN=$domain" \
		"PUBLIC_URL_PORT=" \
		"TLS_ISSUER=$([ -n "$acme_email" ] && printf letsencrypt)" \
		"CONSOLE_URL=https://console.$domain" \
		"API_URL=http://sibilla-api.$namespace.svc" \
		"SMTP_HOST=$smtp_host" \
		"SMTP_PORT=$smtp_port" \
		"SMTP_SENDER=$smtp_sender" \
		"SMTP_FROM=$smtp_from" \
		"SMTP_CREDENTIALS_DIR=$(smtp_credentials_dir)" \
		"IMAGE_PULL_POLICY=IfNotPresent" \
		"PLATFORM_POSTGRES_IMAGE=$PLATFORM_POSTGRES_IMAGE" \
		"API_IMAGE=$api_image" \
		"FUNCTIONS_SYNC_IMAGE=$functions_sync_image" \
		"ROUTER_IMAGE=$router_image" \
		"CONSOLE_IMAGE=$console_image" \
		"BACKUP_IMAGE=$backup_image" \
		"PROJECT_POSTGRES_IMAGE=supabase/postgres:$PROJECT_POSTGRES_VERSION" \
		"MAX_APP_MEMORY=$max_app_memory" \
		"TRUSTED_PROXIES=$(trusted_ranges)" \
		"MAILPIT_IMAGE=$mailpit_image" \
		"BACKUPS=$(backups_state)" ||
		die "cannot render the platform manifests"
	k3s kubectl apply -f "$state_dir/manifests/platform.yaml" >/dev/null ||
		die "cannot apply the platform manifest"
	apply_backup_manifest
	if [ "$with_test_mail" = true ]; then
		k3s kubectl apply -f "$state_dir/manifests/mailpit.yaml" >/dev/null ||
			die "cannot apply the Mailpit manifest"
	fi
	note "waiting for the database, the API, the console, the sites server and the router"
	k3s kubectl wait -n "$namespace" --for=condition=Ready pod -l app=sibilla-db --timeout=600s >/dev/null ||
		die "the platform database did not become ready"
	k3s kubectl wait -n "$namespace" --for=condition=Available deployment/sibilla-api --timeout=600s >/dev/null ||
		die "the API did not become available"
	k3s kubectl wait -n "$namespace" --for=condition=Available deployment/sibilla-console --timeout=600s >/dev/null ||
		die "the console did not become available"
	k3s kubectl wait -n "$namespace" --for=condition=Available deployment/sibilla-router --timeout=600s >/dev/null ||
		die "the router did not become available"
	k3s kubectl wait -n "$namespace" --for=condition=Available deployment/sibilla-sites --timeout=600s >/dev/null ||
		die "the sites server did not become available"
	if [ "$with_test_mail" = true ]; then
		k3s kubectl wait -n "$namespace" --for=condition=Available deployment/mailpit --timeout=300s >/dev/null ||
			die "Mailpit did not become ready"
	fi
}

wait_api_ready() {
	local _ code
	for _ in $(seq 60); do
		# -k: this waits for the API, and Let's Encrypt may not have issued yet.
		code=$(curl -k -s -o /dev/null -m 5 -w '%{http_code}' "$api_url/healthz" 2>/dev/null || true)
		[ "$code" = 200 ] && return 0
		sleep 5
	done
	die "the API did not answer $api_url/healthz within 5 minutes"
}

# --- the first user -------------------------------------------------------------

# bootstrap_admin creates the first user and organization and issues its token.
# The password is generated once, kept root-only and printed once.
bootstrap_admin() {
	step "creating the first user $admin_email"
	local pod token password created=false
	if [ ! -s "$password_file" ]; then
		(umask 077 && head -c 24 /dev/urandom | base64 | tr -d '=+/' | head -c 24 >"$password_file")
		created=true
	fi
	password=$(cat "$password_file")
	pod=$(k3s kubectl get pod -n "$namespace" -l app=sibilla-api -o jsonpath='{.items[0].metadata.name}')
	[ -n "$pod" ] || die "no API pod to run the bootstrap in"
	# The password goes in on stdin: a command line is visible in ps.
	token=$(printf '%s\n' "$password" | k3s kubectl exec -i -n "$namespace" "$pod" -- \
		/sibilla-api admin bootstrap --email "$admin_email" --org-slug personal \
		--org-name Personal --max-projects 10 --token-name "install-$(date +%Y%m%d%H%M%S)" \
		--password-stdin) || die "the admin bootstrap failed in the API pod"
	[ -n "$token" ] || die "the admin bootstrap printed no token"
	(umask 077 && printf '%s\n' "$token" >"$state_dir/admin-token")
	if [ "$created" = true ]; then
		note "password written to $password_file (mode 600)"
	else
		note "the existing password in $password_file was set again"
	fi
}

# --- upgrading an install -------------------------------------------------------

# refuse_other_bundle refuses a bundle older than the one this install was made
# or last upgraded with. A bundle whose date is the same as the installed one is
# the same version, and the caller says so.
refuse_other_bundle() {
	local installed_version installed_built built_at installed_at
	installed_version=$(state_value VERSION)
	installed_built=$(state_value BUILT)
	# An install from before the version was kept takes any bundle, and so does
	# one whose record has no date; a bundle that names no date is taken as it
	# is.
	[ -n "$installed_built" ] && [ -n "$bundle_built" ] || return 0
	[ "$bundle_built" != "$installed_built" ] || return 0
	built_at=$(date -d "$bundle_built" +%s 2>/dev/null) || built_at=0
	installed_at=$(date -d "$installed_built" +%s 2>/dev/null) || installed_at=0
	[ "$built_at" -lt "$installed_at" ] || return 0
	die "this bundle is from $(date -d "$bundle_built" '+%Y-%m-%d %H:%M' 2>/dev/null || printf '%s' "$bundle_built"), older than the $installed_version this server runs (from $(date -d "$installed_built" '+%Y-%m-%d %H:%M' 2>/dev/null || printf '%s' "$installed_built")). An upgrade goes forward only: get a newer bundle."
}

# bundle_is_installed says whether this bundle is the one the server runs.
bundle_is_installed() {
	[ -n "$bundle_built" ] && [ "$(state_value BUILT)" = "$bundle_built" ]
}

# bundle_is_another_version says whether this bundle is a different one from the
# install's, which is what a plain run from it has to point at.
bundle_is_another_version() {
	[ -n "$bundle_built" ] && [ "$bundle_built" != "$(state_value BUILT)" ]
}

# say_upgrade prints the command that moves the install to this bundle.
say_upgrade() {
	printf 'Sibilla is installed for %s with these arguments, from %s. This bundle is %s: to move the install to it, run\n' \
		"$domain" "$(state_value VERSION)" "$SIBILLA_BUNDLE_VERSION"
	printf '  sudo ./install.sh --upgrade\n'
	printf 'It takes no other option: the arguments, the certificate and the mail credentials are in the install record and in the cluster.\n'
}

# An upgrade marks its start and its end, so a run cut half way (the connection,
# a reboot) is known and finished by running it again. The mark also names the
# dump taken before it, which a second run keeps pointing at.
upgrade_marker() { printf '%s/upgrade-in-progress' "$state_dir"; }

upgrade_unfinished() { [ -f "$(upgrade_marker)" ]; }

mark_upgrade_started() {
	mkdir -p "$state_dir"
	printf '%s %s\n' "${SIBILLA_BUNDLE_VERSION:-}" "$bundle_built" >"$(upgrade_marker)"
	chmod 600 "$(upgrade_marker)"
}

# mark_upgrade_dumped records the dump in the mark, once it is whole.
mark_upgrade_dumped() {
	printf 'DUMP=%s\n' "$dump_file" >>"$(upgrade_marker)"
}

# unfinished_dump prints the dump an upgrade that did not end took, if it got
# that far and the file is still there.
unfinished_dump() {
	local file
	upgrade_unfinished || return 1
	file=$(sed -n 's/^DUMP=//p' "$(upgrade_marker)" | tail -1)
	[ -n "$file" ] && [ -f "$file" ] || return 1
	printf '%s' "$file"
}

mark_upgrade_finished() { rm -f "$(upgrade_marker)"; }

# check_upgrade_space refuses a server without room for the images the bundle
# carries: containerd keeps the running ones while it unpacks the new ones.
check_upgrade_space() {
	local need free
	need=$(stat -c '%s' "$bundle/images.tar") || die "cannot read $bundle/images.tar"
	need=$((need * 3))
	free=$(df -B1 --output=avail "$state_dir" | tail -1 | tr -d ' ')
	if [ "$free" -lt "$need" ]; then
		die "the upgrade needs $((need / 1024 / 1024)) MiB free for the images and $state_dir has $((free / 1024 / 1024)) MiB"
	fi
	note "$((free / 1024 / 1024)) MiB free, and $((need / 1024 / 1024)) MiB needed for the images"
}

# check_upgrade_pins refuses a bundle whose k3s, operator chart or cert-manager
# differ from the installed ones: moving those restarts every project's
# services, which is another task (decision 0022).
check_upgrade_pins() {
	local installed_k3s installed_operator installed_cert_manager
	installed_k3s=$(k3s --version 2>/dev/null | awk 'NR == 1 { print $3 }') ||
		die "cannot read the version of the installed k3s"
	[ "$installed_k3s" = "$K3S_VERSION" ] ||
		die "this bundle carries k3s $K3S_VERSION and this server runs $installed_k3s. Upgrading k3s is not part of this: install a bundle of the same k3s."
	# The chart names its Deployment <release>-controller-manager and labels it
	# control-plane, so the label is what finds it whatever the release is called.
	installed_operator=$(k3s kubectl get deployment -n "$operator_namespace" \
		-l control-plane=controller-manager -o jsonpath='{.items[0].spec.template.spec.containers[0].image}' 2>/dev/null) ||
		die "cannot read the installed operator"
	[ -n "$installed_operator" ] ||
		die "there is no operator Deployment in $operator_namespace: the operator chart of this bundle is not installed here"
	case "$installed_operator" in
	*"$CHART_VERSION"*) ;;
	*) die "this bundle carries the operator chart $CHART_VERSION and this server runs $installed_operator. Upgrading the operator is not part of this." ;;
	esac
	# cert-manager is installed only by an install that gets its certificates
	# from Let's Encrypt.
	installed_cert_manager=$(k3s kubectl get deployment -n cert-manager cert-manager \
		-o jsonpath='{.spec.template.spec.containers[0].image}' 2>/dev/null || true)
	if [ -n "$installed_cert_manager" ]; then
		case "$installed_cert_manager" in
		*"$CERT_MANAGER_CHART_VERSION"*) ;;
		*) die "this bundle carries cert-manager $CERT_MANAGER_CHART_VERSION and this server runs $installed_cert_manager. Upgrading cert-manager is not part of this." ;;
		esac
	fi
	note "k3s $K3S_VERSION, the operator chart $CHART_VERSION and cert-manager are the installed ones"
}

# moving_projects prints the ref of every project a Helm run is on or is about to
# start. It reads the platform database, not the API: an upgrade of an install
# older than this script has to work too, and that API has no such command.
moving_projects() {
	k3s kubectl exec -n "$namespace" "$(db_pod)" -- psql -U sibilla -d sibilla -tAc "$(moving_query)" 2>/dev/null ||
		die "cannot read which projects are moving"
}

# db_pod is the name of the platform database's pod.
db_pod() {
	local pod
	pod=$(k3s kubectl get pod -n "$namespace" -l app=sibilla-db -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)
	[ -n "$pod" ] || die "there is no platform database pod in $namespace"
	printf '%s' "$pod"
}

# moving_query is the statement behind moving_projects. The platform's own
# generation is a column of a newer schema, so a database that does not have it
# yet is asked the older question: the projects a Helm run is on.
moving_query() {
	local has_platform
	has_platform=$(k3s kubectl exec -n "$namespace" "$(db_pod)" -- psql -U sibilla -d sibilla -tAc \
		"select count(*) from information_schema.columns where table_name = 'projects' and column_name = 'platform_applied_revision'" \
		2>/dev/null) || die "cannot read the schema of the platform database"
	if [ "${has_platform:-0}" != 0 ]; then
		printf "select ref from projects where status in ('creating', 'deleting', 'removing_backend', 'upgrading') or (status = 'healthy' and (auth_applied_revision < auth_revision or smtp_applied_revision < smtp_revision or platform_applied_revision < (select revision from platform_revision))) order by ref"
	else
		printf "select ref from projects where status in ('creating', 'deleting', 'removing_backend', 'upgrading') or (status = 'healthy' and (auth_applied_revision < auth_revision or smtp_applied_revision < smtp_revision)) order by ref"
	fi
}

# wait_projects_settled waits for no project to be in a Helm run: one coming up,
# going away, or behind on something the platform sets. Replacing the API under
# one of those leaves its release pending, which the next settings change then
# has to roll back.
wait_projects_settled() {
	local moving waited=0
	while :; do
		moving=$(moving_projects)
		[ -z "$moving" ] && return 0
		if [ "$waited" -ge "$settle_timeout" ]; then
			# shellcheck disable=SC2086 # the refs are split on purpose
			die "these projects were still moving after $((settle_timeout / 60)) minutes, so nothing was changed: $(printf '%s ' $moving)"
		fi
		# shellcheck disable=SC2086 # the refs are split on purpose
		[ "$waited" -eq 0 ] && note "waiting for the projects to settle: $(printf '%s ' $moving)"
		sleep 10
		waited=$((waited + 10))
	done
}

# dump_database writes the platform database to the backups directory, gzipped
# and readable by root alone, and checks it is whole before the upgrade goes on.
dump_database() {
	local pod dir file
	pod=$(db_pod)
	# A directory nobody else may enter, and a file nobody else may read: a dump
	# holds every key, every function's source and every site's bytes.
	mkdir -p "$(backups_dir)"
	chmod 0700 "$(backups_dir)"
	dir=$(mktemp -d "$(backups_dir)/upgrade-$(date -u +%Y%m%dT%H%M%SZ)-XXXXXX") ||
		die "cannot make a directory in $(backups_dir)"
	chmod 0700 "$dir"
	file="$dir/platform.sql.gz"
	(umask 077 && k3s kubectl exec -n "$namespace" "$pod" -- \
		pg_dump --username=sibilla --dbname=sibilla | gzip -6 >"$file") ||
		die "the dump of the platform database failed"
	chmod 0600 "$file"
	check_dump "$file" || die "the dump in $dir is not whole: nothing was changed"
	note "the platform database is dumped in $file ($(du -h "$file" | cut -f1))"
	dump_file=$file
	prune_dumps
}

# check_dump reads the whole gzipped dump and looks for the line pg_dump ends
# with. gzip's own checksum catches a copy that stopped half way; the line
# catches a dump that was cut before it was written. The line is not the last
# one: pg_dump 17.6 and later follow it with a \unrestrict line.
check_dump() {
	local file=$1
	gzip -t "$file" 2>/dev/null || return 1
	gzip -dc "$file" 2>/dev/null | grep '^-- PostgreSQL database dump complete$' >/dev/null
}

# prune_dumps keeps the last backups_kept dumps and removes the older ones.
prune_dumps() {
	local kept
	kept=$(find "$(backups_dir)" -mindepth 1 -maxdepth 1 -type d -name 'upgrade-*' -printf '%f\n' | sort | tail -n +$((backups_kept + 1)))
	[ -z "$kept" ] && return 0
	local name dir
	dir=$(backups_dir)
	for name in $kept; do rm -rf "${dir:?}/$name"; done
}

# keep_manifests copies the manifests the server is running, so going back is
# applying them again. It runs once per upgrade, before anything is applied: a
# run that finishes a cut one must not call it, since by then the manifests are
# those of a platform the server may never have run.
keep_manifests() {
	[ -d "$(manifests_dir)" ] || die "the manifests this install applied are not in $(manifests_dir)"
	rm -rf "$(manifests_kept)"
	cp -a "$(manifests_dir)" "$(manifests_kept)" || die "cannot keep the manifests in $(manifests_kept)"
	note "the manifests this server runs are kept in $(manifests_kept)"
}

# go_back applies the kept manifests again, after a platform that did not come
# up, and fails saying what was put back and where the dump is.
go_back() {
	printf 'install: the new platform did not come up: %s\n' "$1" >&2
	if [ ! -d "$(manifests_kept)" ]; then
		printf 'install: there are no kept manifests to put back. The dump of the platform database is in %s\n' "$dump_file" >&2
		exit 1
	fi
	printf 'install: putting back the manifests this server ran before the upgrade\n' >&2
	local file
	for file in platform.yaml mailpit.yaml; do
		[ -f "$(manifests_kept)/$file" ] || continue
		k3s kubectl apply -f "$(manifests_kept)/$file" >/dev/null ||
			printf 'install: cannot apply %s\n' "$(manifests_kept)/$file" >&2
	done
	k3s kubectl rollout status deployment/sibilla-api -n "$namespace" --timeout=300s >/dev/null 2>&1 ||
		printf 'install: the API did not come back either: k3s kubectl get pods -n %s\n' "$namespace" >&2
	printf 'install: the platform is back on the images and the manifests it ran before this upgrade\n' >&2
	printf 'install: its database schema is not back: a migration has to leave the version before it working\n' >&2
	printf 'install: the dump from before the upgrade is in %s\n' "$dump_file" >&2
	printf 'install: why the new one did not come up: k3s kubectl get pods -n %s; k3s kubectl logs -n %s deploy/sibilla-api\n' \
		"$namespace" "$namespace" >&2
	exit 1
}

# wait_projects_moved waits for the projects to reach the platform the upgrade
# applied, and records the ones still behind for the summary. The platform moves
# one at a time and each waits for the one before it to serve, so the wait runs
# for as long as the list keeps getting shorter.
wait_projects_moved() {
	local left count last waited=0 total
	left=$(moving_projects 2>/dev/null || true)
	total=$(printf '%s\n' "$left" | grep -c . || true)
	last=$total
	[ "$total" -eq 0 ] || note "waiting for $total project(s) to move to this platform, one at a time"
	while :; do
		if [ -z "$left" ]; then
			projects_moved=$total
			break
		fi
		count=$(printf '%s\n' "$left" | grep -c .)
		if [ "$count" -lt "$last" ]; then
			last=$count
			waited=0
		fi
		if [ "$waited" -ge "$platform_timeout" ]; then
			# shellcheck disable=SC2086 # the refs are split on purpose
			projects_left=$(printf '%s ' $left)
			projects_moved=$((total - count))
			break
		fi
		sleep 10
		waited=$((waited + 10))
		left=$(moving_projects 2>/dev/null || true)
	done
	projects_not_serving=$(not_serving_projects)
}

# not_serving_projects prints the refs of the healthy projects with a Deployment
# or a StatefulSet whose pods are not all ready.
not_serving_projects() {
	local ref refs counts
	refs=$(k3s kubectl exec -n "$namespace" "$(db_pod)" -- psql -U sibilla -d sibilla -tAc \
		"select ref from projects where status = 'healthy' order by ref" 2>/dev/null) || return 0
	for ref in $refs; do
		counts=$(k3s kubectl get deployments,statefulsets -n "$ref" \
			-o jsonpath='{range .items[*]}{.spec.replicas} {.status.readyReplicas}{"\n"}{end}' 2>/dev/null) ||
			{ printf '%s ' "$ref"; continue; }
		awk '$1 != ($2 == "" ? 0 : $2) { bad = 1 } END { exit bad }' <<<"$counts" || printf '%s ' "$ref"
	done
}

print_upgrade_summary() {
	printf '\nSibilla is upgraded.\n'
	printf '  from:     %s\n' "$installed_version"
	printf '  to:       %s\n' "$SIBILLA_BUNDLE_VERSION"
	if [ "${projects_moved:-0}" -gt 0 ]; then
		printf '  projects moved: %s\n' "$projects_moved"
	else
		printf '  projects moved: none\n'
	fi
	if [ -n "${projects_left:-}" ]; then
		printf '  still to move: %s (the platform tries them again every five minutes)\n' "$projects_left"
		printf '  why one is behind: k3s kubectl logs -n %s deploy/sibilla-api | grep <ref>\n' "$namespace"
	fi
	if [ -n "${projects_not_serving:-}" ]; then
		printf '  not serving: %s\n' "$projects_not_serving"
		printf '  why one is not: k3s kubectl get pods -n <ref>\n'
	fi
	if [ "${platform_database_restarted:-false}" = true ]; then
		printf '  platform database: restarted once for its backups\n'
	fi
	if [ -n "${backup_key_change:-}" ]; then
		if [ -n "${backup_key_failed:-}" ]; then
			printf '  backup key: %s, not finished: %s\n' "$backup_key_change" "$backup_key_failed"
		else
			printf '  backup key: %s, every project and the platform database have a backup with it\n' "$backup_key_change"
		fi
	fi
	printf '  the dump from before this upgrade: %s\n' "${dump_file:-none, the upgrade had nothing to do}"
	printf '  console: %s\n' "$console_url"
	warn_if_backups_off
}

# run_upgrade moves this server to the bundle this script is in. Everything it
# needs is in the install record and in the cluster: it takes no option.
run_upgrade() {
	local installed_version
	[ -f "$state_file" ] ||
		die "there is no Sibilla install on this machine: run the install with --domain and --admin-email"
	require_root
	require_arch
	verify_bundle
	# A k3s this install did not make is somebody else's, and so is a record
	# without the marker that says the k3s is ours.
	[ -f "$owned_marker" ] ||
		die "the k3s on this machine was not made by this install: there is nothing here to upgrade"
	refuse_other_bundle
	read_backup_files
	if [ "$(state_value BUILT)" = "$bundle_built" ] && [ -n "$bundle_built" ] && ! upgrade_unfinished && ! backups_wanted &&
		! trusted_proxies_change; then
		printf 'Sibilla on this server is already at %s: nothing to do.\n' "${SIBILLA_BUNDLE_VERSION}"
		warn_if_backups_off
		return 0
	fi

	read_install_record
	installed_version=$(state_value VERSION)
	[ -n "$installed_version" ] || installed_version="before versions were kept"

	check_upgrade_pins
	check_upgrade_space
	wait_projects_settled
	if dump_file=$(unfinished_dump); then
		note "finishing the upgrade that did not end, whose dump is $dump_file"
	else
		mark_upgrade_started
		keep_manifests
		dump_database
		mark_upgrade_dumped
	fi

	step "importing the images of $SIBILLA_BUNDLE_VERSION"
	import_images
	if ! claim_prefix_on_upgrade; then
		mark_upgrade_finished
		die "the backup prefix is not this install's: nothing was changed"
	fi
	apply_https_manifests
	local backups_changed=false
	keep_previous_backup_key
	if ensure_backup_secret; then backups_changed=true; fi
	step "moving the platform to $SIBILLA_BUNDLE_VERSION"
	platform_database_restarted=false
	if platform_database_restarts; then
		note "the platform database restarts once, to archive its WAL with this bundle's backup image"
		platform_database_restarted=true
	fi
	local api_generation
	api_generation=$(api_deployment_generation)
	apply_platform_manifests
	# The API reads the backup settings at start, and an unchanged Deployment
	# does not restart by itself. A changed one is rolling already, and a second
	# restart would kill the new API in the middle of moving a project.
	if [ "$backups_changed" = true ] && [ "$(api_deployment_generation)" = "$api_generation" ]; then
		k3s kubectl rollout restart deployment/sibilla-api -n "$namespace" >/dev/null ||
			go_back "cannot restart the API with the backup settings"
	fi
	# The API, the console and the sites server read the proxies at start; a new
	# bundle's images restart them anyway.
	if trusted_proxies_change && bundle_is_installed; then
		k3s kubectl rollout restart deployment/sibilla-api deployment/sibilla-console deployment/sibilla-sites \
			-n "$namespace" >/dev/null || go_back "cannot restart the platform with the trusted proxies"
	fi
	if ! wait_platform_available; then
		go_back "a Deployment did not become available within $((platform_timeout / 60)) minutes"
	fi
	record_upgraded
	publish_install_record
	install_upgrade_command
	mark_upgrade_finished
	wait_projects_moved
	rekey_backups
	print_upgrade_summary
}

# api_deployment_generation is the API Deployment's generation, which a change
# to its pod template moves on.
api_deployment_generation() {
	k3s kubectl get deployment -n "$namespace" sibilla-api -o jsonpath='{.metadata.generation}' 2>/dev/null || true
}

# read_install_record sets what a fresh install takes as arguments from the
# install record, so the upgrade renders the platform the install did.
read_install_record() {
	local tls
	domain=$(state_value DOMAIN)
	admin_email=$(state_value ADMIN_EMAIL)
	smtp_host=$(state_value SMTP_HOST)
	smtp_port=$(state_value SMTP_PORT)
	smtp_sender=$(state_value SMTP_SENDER)
	smtp_from=$(state_value SMTP_FROM)
	smtp_user=$(state_value SMTP_USER)
	with_test_mail=$(state_value TEST_MAIL)
	max_app_memory=$(recorded_max_app_memory)
	[ "$trusted_proxies_given" = true ] || trusted_proxies=$(state_value TRUSTED_PROXIES)
	tls=$(state_value TLS)
	case "$tls" in
	acme:*) acme_email=${tls#acme:} ;;
	*) acme_email="" ;;
	esac
	api_url="https://api.$domain"
	console_url="https://console.$domain"
	# shellcheck disable=SC2153 # MAILPIT_IMAGE is the pin, mailpit_image the value
	if [ "$with_test_mail" = true ]; then
		mailpit_image=$MAILPIT_IMAGE
	fi
	[ -n "$domain" ] || die "the install record in $state_file has no DOMAIN"
}

# apply_https_manifests applies the HTTPS manifests of this bundle again. The
# domain and the certificate choice are the record's and do not change, and the
# certificate itself is in the cluster already: an upgrade never asks for the
# operator's files, and never reinstalls cert-manager.
apply_https_manifests() {
	mkdir -p "$(manifests_dir)"
	if [ -n "$acme_email" ]; then
		render_manifest "$bundle/deploy/letsencrypt.yaml" "$(manifests_dir)/letsencrypt.yaml" \
			"ACME_EMAIL=$acme_email" || die "cannot render the Let's Encrypt issuer"
		render_https "$bundle" "$(manifests_dir)" "$domain" letsencrypt "$(platform_hosts)" "$(trusted_ranges)" ||
			die "cannot render the HTTPS manifests"
		k3s kubectl apply -f "$(manifests_dir)/letsencrypt.yaml" -f "$(manifests_dir)/https.yaml" \
			-f "$(manifests_dir)/https-certificate.yaml" >/dev/null ||
			die "cannot apply the HTTPS manifests"
	else
		render_https "$bundle" "$(manifests_dir)" "$domain" "" "" "$(trusted_ranges)" ||
			die "cannot render the HTTPS manifests"
		k3s kubectl apply -f "$(manifests_dir)/https.yaml" >/dev/null ||
			die "cannot apply the HTTPS manifests"
	fi
}

# platform_hosts is the hosts the platform's own certificate covers.
platform_hosts() {
	local hosts="api.$domain, console.$domain"
	[ "$with_test_mail" = true ] && hosts="$hosts, mail.$domain"
	printf '%s' "$hosts"
}

# apply_platform_manifests renders and applies the platform of this bundle with
# the settings the install record keeps, and the certificate the server already
# has. It is the same rendering a fresh install does, with the two differences a
# running platform has: the certificate is the cluster's, and the mail
# credentials are the Secret's.
apply_platform_manifests() {
	render_platform "$bundle" "$(manifests_dir)" \
		"DOMAIN=$domain" \
		"PUBLIC_URL_PORT=" \
		"TLS_ISSUER=$([ -n "$acme_email" ] && printf letsencrypt)" \
		"CONSOLE_URL=https://console.$domain" \
		"API_URL=http://sibilla-api.$namespace.svc" \
		"SMTP_HOST=$smtp_host" \
		"SMTP_PORT=$smtp_port" \
		"SMTP_SENDER=$smtp_sender" \
		"SMTP_FROM=$smtp_from" \
		"SMTP_CREDENTIALS_DIR=$(installed_smtp_credentials_dir)" \
		"IMAGE_PULL_POLICY=IfNotPresent" \
		"PLATFORM_POSTGRES_IMAGE=$PLATFORM_POSTGRES_IMAGE" \
		"API_IMAGE=$api_image" \
		"FUNCTIONS_SYNC_IMAGE=$functions_sync_image" \
		"ROUTER_IMAGE=$router_image" \
		"CONSOLE_IMAGE=$console_image" \
		"BACKUP_IMAGE=$backup_image" \
		"PROJECT_POSTGRES_IMAGE=supabase/postgres:$PROJECT_POSTGRES_VERSION" \
		"MAX_APP_MEMORY=$max_app_memory" \
		"TRUSTED_PROXIES=$(trusted_ranges)" \
		"MAILPIT_IMAGE=$mailpit_image" \
		"BACKUPS=$(backups_state)" ||
		die "cannot render the platform manifests"
	k3s kubectl apply -f "$(manifests_dir)/platform.yaml" >/dev/null ||
		die "cannot apply the platform manifest"
	apply_backup_manifest
	if [ "$with_test_mail" = true ] && [ -f "$(manifests_dir)/mailpit.yaml" ]; then
		k3s kubectl apply -f "$(manifests_dir)/mailpit.yaml" >/dev/null ||
			die "cannot apply the Mailpit manifest"
	fi
}

# installed_smtp_credentials_dir is where the API reads the mail credentials
# from, as the cluster has it: the Secret's mount when the Secret is there, and
# empty when the platform sends mail with none.
installed_smtp_credentials_dir() {
	if k3s kubectl get secret -n "$namespace" sibilla-smtp >/dev/null 2>&1; then
		printf /etc/sibilla-smtp
	fi
}

# wait_platform_available waits for every Deployment of the platform, and says
# whether they all became available.
wait_platform_available() {
	local name
	k3s kubectl rollout status statefulset/sibilla-db -n "$namespace" --timeout="${platform_timeout}s" >/dev/null ||
		return 1
	for name in sibilla-api sibilla-console sibilla-router sibilla-sites; do
		k3s kubectl rollout status "deployment/$name" -n "$namespace" --timeout="${platform_timeout}s" >/dev/null ||
			return 1
	done
	if [ "$with_test_mail" = true ]; then
		k3s kubectl rollout status deployment/mailpit -n "$namespace" --timeout="${platform_timeout}s" >/dev/null ||
			return 1
	fi
	wait_api_ready >/dev/null 2>&1 || return 1
	return 0
}

# --- restoring the platform database ---------------------------------------------

# platform_database_id is the system identifier of the platform database, which
# names its archive in the bucket.
platform_database_id() {
	k3s kubectl exec -n "$namespace" sibilla-db-0 -c postgres -- \
		psql -U sibilla -d sibilla -tAc "select system_identifier from pg_control_system()" 2>/dev/null
}

# reset_database_password gives the role the API signs in as the password of
# this install's Secret: a database restored from another server's archive has
# that server's. The password goes on stdin, since a command line is visible in ps.
reset_database_password() {
	k3s kubectl exec -n "$namespace" sibilla-db-0 -c postgres -- sh -c \
		"printf \"alter role sibilla password '%s';\\n\" \"\$POSTGRES_PASSWORD\" | psql -q -v ON_ERROR_STOP=1 -U sibilla -d sibilla" >/dev/null
}

# restore_cleanup takes the private key out of the cluster and off the disk,
# whatever the restore did.
restore_cleanup() {
	k3s kubectl delete pod -n "$namespace" sibilla-db-restore --ignore-not-found >/dev/null 2>&1 || true
	k3s kubectl delete secret -n "$namespace" sibilla-db-restore --ignore-not-found >/dev/null 2>&1 || true
	rm -f "${restore_key:-}" "${restore_manifest:-}"
}

# start_platform brings the platform database back, then the API.
start_platform() {
	k3s kubectl scale statefulset/sibilla-db -n "$namespace" --replicas=1 >/dev/null ||
		die "cannot start the platform database"
	k3s kubectl rollout status statefulset/sibilla-db -n "$namespace" --timeout="${platform_timeout}s" >/dev/null ||
		die "the platform database did not come back: k3s kubectl logs -n $namespace sibilla-db-0 -c postgres"
	if [ "${1:-}" = restored ]; then
		reset_database_password || die "cannot give the restored database this install's password"
	fi
	k3s kubectl scale deployment/sibilla-api -n "$namespace" --replicas=1 >/dev/null ||
		die "cannot start the API"
	k3s kubectl rollout status deployment/sibilla-api -n "$namespace" --timeout="${platform_timeout}s" >/dev/null ||
		die "the API did not come back: k3s kubectl logs -n $namespace deploy/sibilla-api"
}

# run_restore_platform restores the platform database from its archive, with the
# private key on stdin. A refused plan changes nothing.
run_restore_platform() {
	local current plan source storage backup_name target stamp log replayed phase
	[ -f "$state_file" ] || die "there is no Sibilla install on this machine"
	require_root
	[ -f "$owned_marker" ] || die "the k3s on this machine was not made by this install"
	bundle_is_installed ||
		die "this bundle is $SIBILLA_BUNDLE_VERSION and the server runs $(state_value VERSION): restore with the install.sh of the version the server runs"
	backups_installed || die "backups are off on this server: there is no archive to restore from"

	restore_key=$(mktemp)
	restore_manifest=$(mktemp)
	trap restore_cleanup EXIT
	cat >"$restore_key"
	grep -q -- '-----BEGIN PGP PRIVATE KEY BLOCK-----' "$restore_key" ||
		die "give the private key on stdin: sudo ./install.sh --restore-platform $restore_platform < sibilla-backups-private.asc"
	current=$(platform_database_id) || current=""

	step "planning the restore of the platform database to $restore_platform"
	local -a args=(platform-plan --target "$restore_platform" --current "$current")
	[ -z "$restore_from" ] || args+=(--from "$restore_from")
	if ! plan=$(run_backup_pod sibilla-db-restore-plan sibilla-backup "${args[@]}"); then
		printf '%s\n' "$plan" | sed -n 's/.*FAILED: /install: /p' >&2
		die "the restore is refused: nothing was changed"
	fi
	source=$(printf '%s\n' "$plan" | sed -n 's/^source=//p')
	storage=$(printf '%s\n' "$plan" | sed -n 's/^storage=//p')
	backup_name=$(printf '%s\n' "$plan" | sed -n 's/^backup=//p')
	[ -n "$storage" ] && [ -n "$backup_name" ] || die "the plan names no archive or no base backup: $plan"
	note "the archive of the database $source$([ "$source" = "$current" ] && printf ', the one running now')"
	note "base backup $backup_name, finished $(printf '%s\n' "$plan" | sed -n 's/^backup_finished_at=//p')"
	note "WAL through $(printf '%s\n' "$plan" | sed -n 's/^through=//p'), uploaded $(printf '%s\n' "$plan" | sed -n 's/^archive_to=//p')"
	if [ "$restore_platform" = latest ]; then
		target=recovery_target_timeline=latest
	else
		stamp=$(date -u -d "$restore_platform" '+%Y-%m-%d %H:%M:%S.%6N') || die "cannot read the time $restore_platform"
		target="recovery_target_time=$stamp+00"
	fi

	k3s kubectl delete secret -n "$namespace" sibilla-db-restore --ignore-not-found >/dev/null 2>&1 || true
	k3s kubectl create secret generic -n "$namespace" sibilla-db-restore --from-file=private-key.asc="$restore_key" >/dev/null ||
		die "cannot hand the private key to the restore"
	render_manifest "$bundle/deploy/platform-restore.yaml" "$restore_manifest" \
		"BACKUP_IMAGE=$backup_image" "PLATFORM_POSTGRES_IMAGE=$PLATFORM_POSTGRES_IMAGE" \
		"STORAGE=$storage" "BACKUP=$backup_name" "RECOVERY_TARGET=$target" \
		"FETCH_TIMEOUT=30m" "WAL_TIMEOUT=5m" || die "cannot render the restore"

	step "stopping the API and the platform database"
	k3s kubectl scale deployment/sibilla-api -n "$namespace" --replicas=0 >/dev/null || die "cannot stop the API"
	k3s kubectl wait -n "$namespace" --for=delete pod -l app=sibilla-api --timeout=300s >/dev/null 2>&1 || true
	k3s kubectl scale statefulset/sibilla-db -n "$namespace" --replicas=0 >/dev/null || {
		start_platform
		die "cannot stop the platform database"
	}
	k3s kubectl wait -n "$namespace" --for=delete pod/sibilla-db-0 --timeout=300s >/dev/null 2>&1 || true

	step "recovering the platform database"
	k3s kubectl delete pod -n "$namespace" sibilla-db-restore --ignore-not-found >/dev/null 2>&1 || true
	k3s kubectl apply -f "$restore_manifest" >/dev/null || {
		start_platform
		die "cannot start the restore"
	}
	phase=$(wait_pod_done sibilla-db-restore "$platform_restore_timeout")
	log=$(k3s kubectl logs -n "$namespace" sibilla-db-restore -c serve 2>&1 || true)
	if [ "$phase" != Succeeded ]; then
		printf '%s\n' "$log" | tail -20 >&2
		k3s kubectl logs -n "$namespace" sibilla-db-restore -c fetch 2>&1 | tail -5 >&2 || true
		restore_cleanup
		start_platform
		die "the restore failed (${phase:-no end within $((platform_restore_timeout / 3600)) hours}): the platform runs on the database it had"
	fi
	replayed=$(printf '%s\n' "$log" | sed -n 's/.*RECOVERED last replayed commit at //p' | tail -1)
	restore_cleanup

	step "starting the restored platform database"
	start_platform restored
	printf '\nThe platform database is restored.\n'
	printf '  from: the archive of the database %s, base backup %s\n' "$source" "$backup_name"
	printf '  last commit replayed: %s\n' "${replayed:-none}"
	printf '  the database it replaced is kept on its volume, in %s%s\n' data .before-restore
}

# --- the install ----------------------------------------------------------------

# install_upgrade_command puts sibilla-upgrade on the path and the release keys
# it checks signatures with where it reads them (decision 0025).
install_upgrade_command() {
	install -m 0755 "$bundle/sibilla-upgrade" /usr/local/bin/sibilla-upgrade
	install -m 0644 "$bundle/release-signers" "$state_dir/release-signers"
}

# record_install writes what a later run needs to know about this one: the
# arguments it was installed with, and the version and the date of the bundle it
# was installed from, which is what an upgrade compares against.
record_install() {
	mkdir -p "$state_dir"
	{
		printf 'DOMAIN=%s\n' "$domain"
		printf 'ADMIN_EMAIL=%s\n' "$admin_email"
		printf 'SMTP_HOST=%s\n' "$smtp_host"
		printf 'SMTP_PORT=%s\n' "$smtp_port"
		printf 'SMTP_SENDER=%s\n' "$smtp_sender"
		printf 'SMTP_FROM=%s\n' "$smtp_from"
		# The user, never the password and never a hash of it.
		printf 'SMTP_USER=%s\n' "$smtp_user"
		printf 'TEST_MAIL=%s\n' "$with_test_mail"
		printf 'TLS=%s\n' "$(tls_source)"
		printf 'MAX_APP_MEMORY=%s\n' "$max_app_memory"
		printf 'TRUSTED_PROXIES=%s\n' "$trusted_proxies"
		backup_record
		printf 'VERSION=%s\n' "${SIBILLA_BUNDLE_VERSION:-}"
		printf 'BUILT=%s\n' "$bundle_built"
	} >"$state_file"
	chmod 600 "$state_file"
}

# publish_install_record copies the install record into the cluster, where the
# platform's dump puts it next to the dumps in the bucket: it holds no secret,
# and a rebuild reads the settings from there.
publish_install_record() {
	k3s kubectl create configmap -n "$namespace" sibilla-install --from-file=install.env="$state_file" \
		--dry-run=client -o yaml | k3s kubectl apply -f - >/dev/null ||
		printf 'install: warning: cannot copy %s into the cluster, so the bucket will not have it\n' "$state_file" >&2
}

# backup_record is what the install record keeps of the backups: where they
# go, never the credentials.
backup_record() {
	backups_wanted || return 0
	printf 'BACKUP_S3_ENDPOINT=%s\n' "$backup_endpoint"
	printf 'BACKUP_S3_BUCKET=%s\n' "$backup_bucket"
	printf 'BACKUP_S3_REGION=%s\n' "$backup_region"
	printf 'BACKUP_PREFIX=%s\n' "${backup_prefix:-$domain}"
}

# record_upgraded rewrites the record with the version and the date of the
# bundle this upgrade came from, and leaves every other line as it was.
record_upgraded() {
	local kept replaced='VERSION|BUILT'
	backups_wanted && replaced="$replaced|BACKUP_[A-Z0-9_]+"
	[ "$trusted_proxies_given" = false ] || replaced="$replaced|TRUSTED_PROXIES"
	kept=$(grep -vE "^($replaced)=" "$state_file" || true)
	{
		printf '%s\n' "$kept"
		backup_record
		[ "$trusted_proxies_given" = false ] || printf 'TRUSTED_PROXIES=%s\n' "$trusted_proxies"
		printf 'VERSION=%s\n' "$SIBILLA_BUNDLE_VERSION"
		printf 'BUILT=%s\n' "$bundle_built"
	} >"$state_file.new"
	chmod 600 "$state_file.new"
	mv -f "$state_file.new" "$state_file"
}

print_summary() {
	printf '\nSibilla is installed.\n'
	printf '  console: %s\n' "$console_url"
	printf '  API:     %s\n' "$api_url"
	printf '  projects: https://<ref>.%s\n' "$domain"
	printf '  database: db.<ref>.%s:5432 (TLS, the server name picks the project)\n' "$domain"
	if [ "$with_test_mail" = true ]; then
		printf '  mail:    https://mail.%s\n' "$domain"
	fi
	if smtp_credentials_wanted; then
		printf '  mail goes through %s:%s as %s, from %s\n' "$smtp_host" "$smtp_port" "$smtp_user" "$smtp_from"
	else
		printf '  mail goes through %s:%s, from %s, with no credentials\n' "$smtp_host" "$smtp_port" "$smtp_from"
	fi
	printf '  send a test message: k3s kubectl exec -n %s deploy/sibilla-api -- /sibilla-api admin test-mail --to you@example.com\n' "$namespace"
	if [ -n "$trusted_proxies" ]; then
		printf '  proxies trusted in front: %s\n' "$trusted_proxies"
		[[ ",$trusted_proxies," != *,cloudflare,* ]] ||
			printf '  Cloudflare ranges as of: %s\n' "$cloudflare_ranges_fetched"
	fi
	printf '  first user: %s\n' "$admin_email"
	printf '  its password: %s (root only)\n' "$password_file"
	warn_if_backups_off
}

main() {
	parse_args "$@"
	if [ "$upgrade" = true ]; then
		run_upgrade
		return 0
	fi
	if [ -n "$restore_platform" ]; then
		run_restore_platform
		return 0
	fi
	require_root
	require_arch
	verify_bundle
	refuse_foreign_k3s
	if [ -z "$acme_email" ]; then
		check_certificate
	fi

	api_url="https://api.$domain"
	console_url="https://console.$domain"
	read_smtp_password
	read_backup_files
	# shellcheck disable=SC2153 # MAILPIT_IMAGE is the pin, mailpit_image the value
	if [ "$with_test_mail" = true ]; then
		mailpit_image=$MAILPIT_IMAGE
	fi

	if already_installed; then
		if [ -z "$acme_email" ]; then
			apply_own_certificate
			note "certificate $tls_cert applied"
		fi
		if smtp_credentials_changed; then
			# The record cannot tell: it never holds the password. The Secret
			# can, and it is where the new one has to go.
			ensure_smtp_secret
			restart_api
			note "mail credentials replaced: every project's auth restarts with them within a minute"
		elif bundle_is_another_version; then
			say_upgrade
		else
			printf 'Sibilla is already installed for %s with these arguments: nothing else to do.\n' "$domain"
		fi
		print_summary
		return 0
	fi

	if [ -f "$state_file" ]; then
		die "this machine already has Sibilla installed for $(state_value DOMAIN); uninstall it first, or run with the arguments it was installed with"
	fi
	refuse_taken_ports
	check_firewall
	mkdir -p "$state_dir"
	: >"$owned_marker"
	chmod 600 "$owned_marker"
	raise_inotify_limit
	write_resolv_conf
	install_k3s
	import_images
	install_operator
	install_https
	install_platform
	wait_api_ready
	wait_platform_certificate
	bootstrap_admin
	record_install
	publish_install_record
	install_upgrade_command
	print_summary
}

main "$@"

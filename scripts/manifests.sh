#!/usr/bin/env bash
# Renders the manifests in deploy/ for one installation: the local environment
# and a server install deploy the same files, with the placeholders filled in.

# escape_replacement makes a value safe on the right side of a sed s||| call.
escape_replacement() {
	printf '%s' "$1" | sed -e 's/[\\&|]/\\&/g'
}

# render_manifest <template> <output> <KEY=value>...: writes the template with
# every __KEY__ replaced, and fails when a placeholder is left over.
render_manifest() {
	local template=$1 output=$2
	shift 2
	local -a sedargs=()
	local pair key
	for pair in "$@"; do
		key=${pair%%=*}
		sedargs+=(-e "s|__${key}__|$(escape_replacement "${pair#*=}")|g")
	done
	sed "${sedargs[@]}" "$template" >"$output"
	# Comments are left out: a manifest may name a placeholder in prose.
	if grep -vE '^[[:space:]]*#' "$output" | grep -qE '__[A-Z0-9_]+__'; then
		printf '%s still holds a placeholder: %s\n' "$output" \
			"$(grep -vE '^[[:space:]]*#' "$output" | grep -oE '__[A-Z0-9_]+__' | sort -u | tr '\n' ' ')" >&2
		return 1
	fi
}

# render_platform <repo> <output directory> <KEY=value>...: writes platform.yaml
# and, when MAILPIT_IMAGE is set, mailpit.yaml next to it. SMTP_FROM and
# SMTP_CREDENTIALS_DIR are always written: an empty one is what "no credentials,
# admin@<domain>" means, so the manifest never carries a password.
render_platform() {
	local repo=$1 outdir=$2
	shift 2
	mkdir -p "$outdir"
	render_manifest "$repo/deploy/platform.yaml" "$outdir/platform.yaml" "$@" || return 1

	local pair domain="" mailpit=""
	for pair in "$@"; do
		case "${pair%%=*}" in
		DOMAIN) domain=$pair ;;
		MAILPIT_IMAGE) mailpit=$pair ;;
		esac
	done
	if [ -n "${mailpit#MAILPIT_IMAGE=}" ]; then
		render_manifest "$repo/deploy/mailpit.yaml" "$outdir/mailpit.yaml" \
			"$domain" "$mailpit" || return 1
	fi
}

# render_https <repo> <output directory> <domain> <issuer> <platform hosts>:
# writes https.yaml and, when an issuer is given, the platform certificate
# https-certificate.yaml next to it (decision 0018).
render_https() {
	local repo=$1 outdir=$2 domain=$3 issuer=$4 hosts=$5
	mkdir -p "$outdir"
	render_manifest "$repo/deploy/https.yaml" "$outdir/https.yaml" "DOMAIN=$domain" || return 1
	[ -n "$issuer" ] || return 0
	render_manifest "$repo/deploy/https-certificate.yaml" "$outdir/https-certificate.yaml" \
		"TLS_ISSUER=$issuer" "PLATFORM_HOSTS=$hosts"
}

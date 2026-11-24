#!/usr/bin/env bash
# Renders the manifests in deploy/ for one installation: the local environment
# and a server install deploy the same files, with the placeholders filled in.

# What makes Mailpit require STARTTLS and a password: the local environment's
# SIBILLA_E2E_SMTP_AUTH=1 path, the same one a real provider takes. The
# password is in the Secret alone, never in the pod's args.
MAILPIT_SMTP_USER=${MAILPIT_SMTP_USER:-sibilla}
MAILPIT_SMTP_PASSWORD=${MAILPIT_SMTP_PASSWORD:-sibilla-test-mail-password}
MAILPIT_TLS_DIR=${MAILPIT_TLS_DIR:-/etc/smtp-tls}
MAILPIT_TLS_SECRET=${MAILPIT_TLS_SECRET:-mailpit-tls}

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

	local pair domain="" mailpit="" auth=""
	for pair in "$@"; do
		case "${pair%%=*}" in
		DOMAIN) domain=$pair ;;
		MAILPIT_IMAGE) mailpit=$pair ;;
		MAILPIT_AUTH) auth=$pair ;;
		esac
	done
	if [ -n "${mailpit#MAILPIT_IMAGE=}" ]; then
		if [ -n "${auth#MAILPIT_AUTH=}" ]; then
			local filled
			filled=$(mktemp)
			fill_auth_blocks "$repo/deploy/mailpit.yaml" "$filled" || {
				rm -f "$filled"
				return 1
			}
			render_manifest "$filled" "$outdir/mailpit.yaml" "$domain" "$mailpit" || {
				rm -f "$filled"
				return 1
			}
			rm -f "$filled"
		else
			render_manifest "$repo/deploy/mailpit.yaml" "$outdir/mailpit.yaml" "$domain" "$mailpit" \
				"MAILPIT_AUTH_ARGS=" "MAILPIT_AUTH_VOLUMES=" || return 1
		fi
	fi
}

# fill_auth_blocks writes the template with the two blocks a mode adds where
# their placeholders are. It happens before the values are substituted because
# a whole block of YAML is what sed cannot carry on the right of an s||| call.
fill_auth_blocks() {
	local template=$1 output=$2
	awk -v args="$(mailpit_auth_args)" -v mounts="$(mailpit_auth_volumes)" -v volumes="$(mailpit_auth_pod_volumes)" '
		/^__MAILPIT_AUTH_ARGS__$/ { print args; next }
		/^__MAILPIT_AUTH_VOLUMES__---$/ { print mounts; print volumes; print "---"; next }
		{ print }
	' "$template" >"$output"
}

# mailpit_auth_args is what makes Mailpit require STARTTLS and a password. The
# certificate and the password file come from the Secret below, so the password
# is in no argument and in no pod spec.
mailpit_auth_args() {
	printf '            - "--smtp-tls-cert"\n'
	printf '            - "%s/tls.crt"\n' "$MAILPIT_TLS_DIR"
	printf '            - "--smtp-tls-key"\n'
	printf '            - "%s/tls.key"\n' "$MAILPIT_TLS_DIR"
	printf '            - "--smtp-auth-file"\n'
	printf '            - "%s/auth"\n' "$MAILPIT_TLS_DIR"
}

# mailpit_auth_volumes mounts the certificate Mailpit serves and the authority
# it is signed with: a project's auth trusts that authority, which is the
# platform's own SMTPCAPEM.
mailpit_auth_volumes() {
	printf '          volumeMounts:\n'
	printf '            - name: smtp-tls\n'
	printf '              mountPath: %s\n' "$MAILPIT_TLS_DIR"
	printf '              readOnly: true\n'
}

# mailpit_auth_pod_volumes is the volume the mount above reads, at the pod
# level, which is where a volume belongs.
mailpit_auth_pod_volumes() {
	printf '      volumes:\n'
	printf '        - name: smtp-tls\n'
	printf '          secret:\n'
	printf '            secretName: %s\n' "$MAILPIT_TLS_SECRET"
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

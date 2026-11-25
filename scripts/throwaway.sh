#!/usr/bin/env bash
# What the two throwaway servers share, sourced by scripts/vm.sh and scripts/box.sh.
# The values are constants, written in capitals like the ones in versions.env.
# shellcheck disable=SC2034 # a script that sources this file uses what it needs

THROWAWAY_ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)

# Every name under .localhost resolves to loopback with no DNS server at all.
# Public DNS failed a smoke run once (sslip.io had no IPv4 answer for a moment
# and the CLI took the database host for IPv6 only).
THROWAWAY_DOMAIN=vm.sibilla.localhost

# The host ports both publish: 18443 is the server's 443, 18080 its 80, 5432 the
# router and 6443 the Kubernetes API. scripts/vm.sh uses all of them, scripts/box.sh
# publishes them, so a script that sources this file uses what it needs.
THROWAWAY_HTTP_PORT=18080
THROWAWAY_HTTPS_PORT=18443
THROWAWAY_PG_PORT=5432
THROWAWAY_API_PORT=6443

# throwaway_bundle <arch> prints the newest bundle of that architecture in
# dist/, or nothing when there is none.
throwaway_bundle() {
	find "$THROWAWAY_ROOT/dist" -maxdepth 1 -name "sibilla-*-$1.tar.gz" -printf '%T@ %p\n' 2>/dev/null |
		sort -rn | head -1 | cut -d' ' -f2-
}

# throwaway_certificate <dir> plays the operator who brings a certificate: a CA
# of the server's own signs a wildcard for the names install.sh asks for. Kept
# once made, so a second install applies the same certificate and changes nothing.
throwaway_certificate() {
	local dir=$1
	[ -s "$dir/tls.crt" ] && return 0
	(umask 077 &&
		openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes \
			-keyout "$dir/ca.key" -out "$dir/ca.crt" -days 30 -subj "/CN=Sibilla VM CA" \
			-config <(printf '[req]\ndistinguished_name=dn\nx509_extensions=ca\n[dn]\n[ca]\nbasicConstraints=critical,CA:TRUE\nkeyUsage=critical,keyCertSign,cRLSign\n') &&
		openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes \
			-keyout "$dir/tls.key" -out "$dir/tls.csr" -subj "/CN=*.$THROWAWAY_DOMAIN" &&
		openssl x509 -req -in "$dir/tls.csr" -CA "$dir/ca.crt" -CAkey "$dir/ca.key" \
			-CAcreateserial -days 30 -out "$dir/tls.crt" \
			-extfile <(printf 'subjectAltName=DNS:*.%s,DNS:*.studio.%s,DNS:*.site.%s\nextendedKeyUsage=serverAuth\n' \
				"$THROWAWAY_DOMAIN" "$THROWAWAY_DOMAIN" "$THROWAWAY_DOMAIN")) \
		>/dev/null 2>&1 || return 1
	rm -f "$dir/tls.csr"
}

# throwaway_kubeconfig <k3s.yaml> <out>: the server's own kubeconfig with its
# API on the host's published port, for the suite and for kubectl by hand.
throwaway_kubeconfig() {
	sed "s#https://127.0.0.1:6443#https://127.0.0.1:$THROWAWAY_API_PORT#" "$1" >"$2"
	chmod 600 "$2"
}

#!/usr/bin/env bash
# What actions/deploy/action.yml runs: download the platform's CLI, check it
# against the platform's checksums, sign in with the token on stdin, deploy a
# built folder or an image.
set -euo pipefail
note() { printf '   > %s\n' "$*"; }

# fail prints what went wrong and stops. Nothing here ever includes the token.
fail() {
	printf 'error: %s\n' "$*" >&2
	exit 1
}

address=${SIBILLA_DEPLOY_ADDRESS:-}
token=${SIBILLA_DEPLOY_TOKEN:-}
project=${SIBILLA_DEPLOY_PROJECT:-}
dir=${SIBILLA_DEPLOY_DIR:-}
image=${SIBILLA_DEPLOY_IMAGE:-}
port=${SIBILLA_DEPLOY_PORT:-}
memory=${SIBILLA_DEPLOY_MEMORY:-}
ca_pem=${SIBILLA_DEPLOY_CA:-}

[ -n "$address" ] || fail "the address input is empty: it is the platform's own, for example https://sibilla.example.com"
[ -n "$token" ] || fail "the token input is empty: it is an access token from the console's access-token page"
[ -n "$project" ] || fail "the project input is empty: it is the project's name or its ref"
[ -n "$dir" ] || [ -n "$image" ] ||
	fail "the dir and image inputs are both empty: dir is a built folder, the one that holds index.html, and image is an image the workflow pushed"
[ -z "$dir" ] || [ -z "$image" ] ||
	fail "the dir and image inputs are both set: a deploy is a built folder or an image, so pass one of them"
[ -n "$image" ] || { [ -z "$port" ] && [ -z "$memory" ]; } ||
	fail "the port and memory inputs are for an image, and this deploy is the folder $dir"

# --- the platform's address -------------------------------------------------------
#
# The console is derived from the address; the CLI checks the address again in full.

trimmed=$address
trimmed=${trimmed#"${trimmed%%[![:space:]]*}"}
trimmed=${trimmed%"${trimmed##*[![:space:]]}"}
case $trimmed in
*://*) ;;
*) trimmed="https://$trimmed" ;;
esac
case $trimmed in
https://*) ;;
http://*) fail "the address is $trimmed, and a token travels in clear over http: type the https address" ;;
*) fail "the address is $trimmed, and a Sibilla platform answers on https" ;;
esac
rest=${trimmed#https://}
rest=${rest%/}
case $rest in
*/* | *\?* | *\#* | *@*) fail "the address carries a path, a query, a fragment or credentials: type the platform itself" ;;
esac
platform_host=$rest
platform_port=""
case $rest in
*:*)
	platform_host=${rest%:*}
	platform_port=${rest##*:}
	;;
esac
# The CLI lowercases the host itself; the console's URL is built here, so it is
# lowercased here too.
platform_host=$(printf '%s' "$platform_host" | tr '[:upper:]' '[:lower:]')
case $platform_host in
"" | *[!a-z0-9.-]*) fail "the address names the host $platform_host, and a platform's host is a domain name in lower case" ;;
*..* | .* | *.) fail "the address names the host $platform_host, which is not a domain name" ;;
esac
case $platform_host in
*.*) ;;
*) fail "the address names the host $platform_host, which has no dot: type the platform's domain, for example sibilla.example.com" ;;
esac
if [ -n "$platform_port" ]; then
	case $platform_port in
	*[!0-9]* | "") fail "the address names the port $platform_port, which is not a number" ;;
	esac
	[ "$platform_port" -ge 1 ] && [ "$platform_port" -le 65535 ] ||
		fail "the address names the port $platform_port, and a port is between 1 and 65535"
fi

console_host="console.$platform_host"
[ -z "$platform_port" ] || console_host="$console_host:$platform_port"
console_url="https://$console_host"

# --- the runner's machine ---------------------------------------------------------

runner_os=${RUNNER_OS:-}
if [ -z "$runner_os" ]; then
	case $(uname -s) in
	Linux) runner_os=Linux ;;
	Darwin) runner_os=macOS ;;
	*) fail "this machine is $(uname -s), and the platform serves a CLI for Linux and macOS only" ;;
	esac
fi
case $runner_os in
Linux) cli_os=linux ;;
macOS) cli_os=darwin ;;
*) fail "this runner is $runner_os, and the platform serves a CLI for Linux and macOS only" ;;
esac

runner_arch=${RUNNER_ARCH:-}
if [ -z "$runner_arch" ]; then
	runner_arch=$(uname -m)
fi
case $runner_arch in
X64 | x86_64 | amd64) cli_arch=amd64 ;;
ARM64 | arm64 | aarch64) cli_arch=arm64 ;;
*) fail "this runner is $runner_arch, and the platform serves a CLI for amd64 and arm64 only" ;;
esac
cli_name="sibilla-$cli_os-$cli_arch"

# --- a private folder for the download and the configuration ----------------------

work=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/sibilla-deploy.XXXXXX") ||
	fail "cannot make a temporary folder"
chmod 700 "$work"
cleanup() { rm -rf "$work"; }
trap cleanup EXIT

curl_arguments=(-fsS --proto '=https' --tlsv1.2 --retry 3 --retry-delay 2)
ca_file=""
if [ -n "$ca_pem" ]; then
	ca_file="$work/ca.crt"
	(umask 077 && printf '%s\n' "$ca_pem" >"$ca_file") || fail "cannot write the certificate authority the ca input carries"
	curl_arguments+=(--cacert "$ca_file")
fi

note "downloading $cli_name from $console_url/cli/"
# The console's own version comes with the same answer, in a header.
curl "${curl_arguments[@]}" -o "$work/SHA256SUMS" -D "$work/headers" "$console_url/cli/SHA256SUMS" ||
	fail "cannot download $console_url/cli/SHA256SUMS: is $console_url a Sibilla platform of a version that serves its CLI?"
console_version=$(awk 'tolower($1) == "x-sibilla-version:" { print $2 }' "$work/headers" | tr -d '\r' | tail -1)
curl "${curl_arguments[@]}" -o "$work/$cli_name" "$console_url/cli/$cli_name" ||
	fail "cannot download $console_url/cli/$cli_name"

# --- the checksum ----------------------------------------------------------------

# The first line of SHA256SUMS names the version the binaries were built from, so
# a download says what it is before it runs.
platform_version=$(sed -n '1s/^# sibilla //p' "$work/SHA256SUMS")
[ -n "$platform_version" ] ||
	fail "$console_url/cli/SHA256SUMS does not start with '# sibilla <version>': is it a Sibilla platform's?"
want=$(awk -v name="$cli_name" '$2 == name { print $1; exit }' "$work/SHA256SUMS")
[ -n "$want" ] || fail "$console_url/cli/SHA256SUMS has no line for $cli_name"

if command -v sha256sum >/dev/null 2>&1; then
	got=$(sha256sum "$work/$cli_name" | cut -d' ' -f1)
else
	got=$(shasum -a 256 "$work/$cli_name" | cut -d' ' -f1)
fi
[ "$got" = "$want" ] ||
	fail "the $cli_name $console_url served has SHA-256 $got, and its SHA256SUMS says $want: refusing to run it"

chmod +x "$work/$cli_name"
cli="$work/$cli_name"

# The binary and the checksums have to agree on the version too: a platform whose
# image holds one version's checksums and another version's binary is a platform
# to fix, not a CLI to run.
binary_version=$("$cli" version | awk 'NR == 1 { print $2 }')
[ "$binary_version" = "$platform_version" ] ||
	fail "the $cli_name $console_url served says it is $binary_version, and its SHA256SUMS says $platform_version"
# The console says which version its image is built from, and it has to be the
# one of the binaries: an image half replaced is a platform to fix.
if [ -n "$console_version" ] && [ "$console_version" != "$platform_version" ]; then
	fail "$console_url says it is $console_version and serves a CLI of $platform_version"
fi
note "$cli_name $binary_version, checked against $console_url/cli/SHA256SUMS"

# --- sign in ---------------------------------------------------------------------

# The configuration is this folder's own, private, and removed when this script
# ends, whatever happened.
export SIBILLA_CONFIG_DIR="$work/config"
if [ -n "$ca_file" ]; then
	printf '%s' "$token" | "$cli" login --address "$address" --token-stdin --ca "$ca_file" ||
		fail "sibilla login refused the token"
else
	printf '%s' "$token" | "$cli" login --address "$address" --token-stdin ||
		fail "sibilla login refused the token"
fi
# From here on nothing needs it, and a subprocess cannot inherit what is gone.
unset SIBILLA_DEPLOY_TOKEN

# --- deploy ----------------------------------------------------------------------

# cli_error prints one string field of the error document the CLI writes on
# stderr with --json. Control characters are already stripped, and the document
# escapes no HTML, so a quote and a backslash are the only escapes it can hold.
cli_error() {
	sed -nE 's/.*"'"$1"'":"(([^"\\]|\\.)*)".*/\1/p' "$2" | head -1 | sed -e 's/\\"/"/g' -e 's/\\\\/\\/g'
}

if [ -n "$image" ]; then
	what=$image
	deploy_arguments=(deploy --image "$image")
	[ -z "$port" ] || deploy_arguments+=(--port "$port")
	[ -z "$memory" ] || deploy_arguments+=(--memory "$memory")
	note "deploying $image to $project, then waiting until it is live"
else
	what=$dir
	deploy_arguments=(deploy "$dir")
fi

if ! document=$("$cli" "${deploy_arguments[@]}" --project "$project" --json 2>"$work/deploy-error"); then
	message=$(cli_error message "$work/deploy-error")
	if [ -z "$message" ]; then
		cat "$work/deploy-error" >&2
		fail "sibilla deploy of $what to $project failed"
	fi
	# A deploy of an image that failed on the platform has a reason whose first
	# line is in the message; the deploy itself carries the rest, the app's last
	# lines when it crashed.
	if [[ $message =~ ^deploy\ ([0-9]+)\ of\ .+\ failed:\  ]]; then
		"$cli" deploys "${BASH_REMATCH[1]}" --project "$project" >&2 || true
	fi
	hint=$(cli_error hint "$work/deploy-error")
	printf 'error: %s\n' "$message" >&2
	[ -z "$hint" ] || printf '       %s\n' "$hint" >&2
	exit 1
fi

deploy_number=$(printf '%s' "$document" | sed -n 's/.*"number":\([0-9][0-9]*\).*/\1/p')
deploy_url=$(printf '%s' "$document" | sed -n 's/.*"url":"\([^"\\]*\)".*/\1/p')
[ -n "$deploy_number" ] && [ -n "$deploy_url" ] ||
	fail "sibilla deploy answered something that is not a deploy document: $document"

note "$project (deploy $deploy_number) is live at $deploy_url"

# The two outputs a workflow reads, one line each, in the file the runner gives.
if [ -n "${GITHUB_OUTPUT:-}" ]; then
	{
		printf 'url=%s\n' "$deploy_url"
		printf 'number=%s\n' "$deploy_number"
	} >>"$GITHUB_OUTPUT"
else
	printf 'url=%s\n' "$deploy_url"
	printf 'number=%s\n' "$deploy_number"
fi

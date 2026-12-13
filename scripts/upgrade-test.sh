#!/usr/bin/env bash
# The upgrade of a server that has been running: the bundle of an older commit
# installs in the box, a project is filled with everything a project has, and
# this tree's bundle upgrades it. Everything is then still there and works. The
# older commit is built from a detached worktree under .cache/.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
# shellcheck disable=SC1091
# the domain, the ports and the certificate, shared with the box and the VM
source "$here/scripts/throwaway.sh"
# shellcheck disable=SC1091
# the pins: the local S3 server's image
source "$here/deploy/versions.env"
# shellcheck disable=SC1091
# render_manifest, which the S3 server's manifest goes through
source "$here/scripts/manifests.sh"
# shellcheck disable=SC1091
# the local S3 server and the key pair the upgrade turns backups on with
source "$here/scripts/dev-s3.sh"

# The newest release before this commit: what a server runs when this tree is
# released, and what its upgrade starts from.
old_commit=${UPGRADE_FROM:-$(git -C "$here" describe --tags --abbrev=0 --match '[0-9]*.[0-9]*.[0-9]*' HEAD^ 2>/dev/null || true)}
if [ -z "$old_commit" ]; then
	printf 'upgrade-test: no release tag before this commit: fetch the tags, or name the start with UPGRADE_FROM=\n' >&2
	exit 1
fi
work="$here/.cache/upgrade-test"
state_log="$work/upgrade.log"
requests="$work/requests.log"
old_tree="$here/.cache/upgrade-from-$old_commit"
# The room two bundles and the images they unpack need. A build that runs out of
# disk fills it, so every build is asked first.
room_wanted=${UPGRADE_ROOM_GB:-30}
# Below this the run stops: the images a box install unpacks grow the box's own
# file on this host.
floor_wanted=${UPGRADE_FLOOR_GB:-15}

note() { printf '   > %s\n' "$*"; }
die() { printf 'upgrade-test: %s\n' "$*" >&2; exit 1; }

# background holds the steps that run alongside the upgrade, so a failure stops
# them instead of leaving them asking a box that is going away. The group is the
# whole thing: a subshell killed alone leaves its Node behind, still asking a
# host that is gone.
background=()

cleanup() {
	local rc=$? pid
	for pid in "${background[@]}"; do kill -- "-$pid" 2>/dev/null || kill "$pid" 2>/dev/null || true; done
	# A failed run keeps the box, so what went wrong can be looked at: nothing
	# else of the machine is touched, and the next run removes it.
	if [ "$rc" -ne 0 ] && [ "${BOX_KEEP:-0}" = 0 ]; then
		printf 'upgrade-test: the box is kept to look at it: make box-shell, or make box-down to remove it\n' >&2
		BOX_KEEP=1
	fi
	if [ "${BOX_KEEP:-0}" = 1 ]; then
		note "BOX_KEEP=1: keeping the box, make box-down removes it"
	else
		"$here/scripts/box.sh" down >/dev/null 2>&1 || true
	fi
	if [ "$rc" -ne 0 ]; then
		printf 'upgrade-test: failed, the log is in %s\n' "$state_log" >&2
		tail -40 "$state_log" >&2 || true
	fi
	exit "$rc"
}
trap cleanup EXIT

# in_box runs a command in the box as root, which is what a server is.
in_box() { docker exec -i sibilla-box "$@"; }

# the_box_is_not_up refuses a machine whose 5432 is the local environment's.
the_box_is_not_up() {
	if docker ps --format '{{.Names}}' 2>/dev/null | grep -q '^k3d-sibilla-dev-server'; then
		die "the local environment is up and the box needs its port 5432: make env-down first"
	fi
}

# free_gb is the free space of the filesystem the repository is on.
free_gb() { df -BG --output=avail "$here" | tail -1 | tr -dc '0-9'; }

# require_room refuses a machine without room for two bundles and the images
# they unpack. A build that runs out of disk fills it with a layer nobody asked
# for, so the check comes before every build, not once.
require_room() { # <what>
	local free
	free=$(free_gb)
	if [ "$free" -lt "$room_wanted" ]; then
		die "$1 needs ${room_wanted} GB free and this machine has ${free} GB. Nothing was started: free some space first"
	fi
}

# require_floor stops the run when the machine is close to full, rather than let
# a later step fail on a disk it cannot write: the images of a box install land on
# the host as the box's own file grows.
require_floor() { # <what>
	local free
	free=$(free_gb)
	if [ "$free" -lt "$floor_wanted" ]; then
		die "$1: this machine is down to ${free} GB free, below the ${floor_wanted} GB this run may go to. Stopped, and nothing else was touched"
	fi
}

# bundle_of <commit> <dir>: builds the bundle of an older commit from a detached
# worktree of its own, and prints the archive. A second run reuses it.
bundle_of() {
	local commit=$1 tree=$2 archive
	# The notes go to stderr: this function's stdout is the archive's path.
	if [ ! -d "$tree" ]; then
		note "checking out $commit in $tree" >&2
		git -C "$here" worktree add --detach "$tree" "$commit" >/dev/null ||
			die "cannot check out $commit"
	fi
	archive=$(find "$tree/dist" -maxdepth 1 -name "sibilla-*-$(host_arch).tar.gz" -printf '%T@ %p\n' 2>/dev/null |
		sort -rn | head -1 | cut -d' ' -f2-)
	if [ -z "$archive" ]; then
		keep_build_context "$tree"
		require_room "the bundle of $commit"
		note "building the bundle of $commit" >&2
		# SIBILLA_VERSION keeps the name exact: the .dockerignore this writes is
		# a change the old tree did not have, and git describe would say dirty.
		SIBILLA_VERSION=$commit make -C "$tree" --no-print-directory dist >"$work/dist-$commit.log" 2>&1 ||
			die "cannot build the bundle of $commit: see $work/dist-$commit.log"
		archive=$(find "$tree/dist" -maxdepth 1 -name "sibilla-*-$(host_arch).tar.gz" -printf '%T@ %p\n' |
			sort -rn | head -1 | cut -d' ' -f2-)
	fi
	[ -n "$archive" ] || die "the bundle of $commit is not in $tree/dist"
	printf '%s' "$archive"
}

# keep_build_context gives an older tree the same .dockerignore this one has, so
# its builds send the sources and not its .cache and dist. A commit from before
# the list existed has none, and a build without it sends everything the tree
# holds, which is enough to fill the disk.
keep_build_context() { # <tree>
	local tree=$1
	[ -f "$tree/.dockerignore" ] && return 0
	cp "$here/.dockerignore" "$tree/.dockerignore" ||
		die "cannot give $tree the .dockerignore its build needs"
	note "$tree had no .dockerignore: it builds with this tree's" >&2
}

host_arch() {
	case "$(uname -m)" in
	x86_64) printf amd64 ;;
	aarch64) printf arm64 ;;
	*) die "unsupported architecture $(uname -m)" ;;
	esac
}

# bundle_root <dir>: the folder of an unpacked bundle that holds install.sh, its
# own top folder, or <dir> itself for a bundle from before it had one.
bundle_root() { find "$1" -maxdepth 2 -name install.sh -printf '%h\n' | head -1; }

# bundle_version <archive> reads the version from the bundle's bundle.env, in
# either layout.
bundle_version() {
	tar -xzOf "$1" --wildcards '*bundle.env' | sed -n 's/^SIBILLA_BUNDLE_VERSION=//p'
}

# repacked_bundle <archive> <version> [broken]: a copy of a bundle under another
# version and a date of its own, as sibilla-<version>-<arch>.tar.gz with its
# top folder. The images are the same ones retagged, so the install finds the
# tags bundle.env names, and the archive's sums are written again. The two that
# are tagged by their content keep their tags, as a real build of the same
# files does. With broken,
# the API image is one that exits at start, so the new platform never comes up
# and the upgrade has to put the old one back.
repacked_bundle() {
	local archive=$1 version=$2 broken=${3:-} dir name root from copy sum file image api_content backup
	name="sibilla-$version-$(host_arch)"
	copy="$work/$name.tar.gz"
	dir="$work/repack"
	rm -rf "$dir" "$copy"
	mkdir -p "$dir/unpacked"
	tar -xzf "$archive" -C "$dir/unpacked" || die "cannot unpack $archive"
	root=$(bundle_root "$dir/unpacked")
	[ -n "$root" ] || die "$archive holds no install.sh"
	mv "$root" "$dir/$name"
	root="$dir/$name"
	from=$(sed -n 's/^SIBILLA_BUNDLE_VERSION=//p' "$root/bundle.env")
	[ -n "$from" ] || die "cannot read the version of $archive"
	api_content=$(sed -n 's/^SIBILLA_BUNDLE_API_CONTENT_TAG=//p' "$root/bundle.env")
	backup=$(sed -n 's/^SIBILLA_BUNDLE_BACKUP_TAG=//p' "$root/bundle.env")
	[ -n "$api_content" ] && [ -n "$backup" ] || die "$archive names no content tags in its bundle.env"
	# A date of its own: the same one would make it the bundle the server
	# already runs, which the upgrade rightly says there is nothing to do about.
	sed -i "s|^SIBILLA_BUNDLE_VERSION=.*|SIBILLA_BUNDLE_VERSION=$version|" "$root/bundle.env"
	sed -i "s|^SIBILLA_BUNDLE_BUILT=.*|SIBILLA_BUNDLE_BUILT=$(date -u +%Y-%m-%dT%H:%M:%SZ)|" "$root/bundle.env"
	docker load -i "$root/images.tar" >/dev/null || die "cannot load the images of $archive"
	# The three images tagged by version under the new one: the install asks for
	# every one.
	for image in api router console; do
		docker tag "sibilla.local/sibilla-$image:$from" "sibilla.local/sibilla-$image:$version" ||
			die "$archive carries no sibilla.local/sibilla-$image:$from"
	done
	if [ -n "$broken" ]; then
		mkdir -p "$dir/build"
		printf '#!/bin/sh\necho "the API of this bundle exits at start, on purpose" >&2\nexit 1\n' >"$dir/build/entrypoint"
		chmod 0755 "$dir/build/entrypoint"
		printf 'FROM sibilla.local/sibilla-api:%s\nCOPY entrypoint /entrypoint\nENTRYPOINT ["/entrypoint"]\n' "$from" \
			>"$dir/build/Dockerfile"
		docker build -q -t "sibilla.local/sibilla-api:$version" "$dir/build" >/dev/null || die "cannot build the broken API image"
	fi
	docker save -o "$root/images.tar" "sibilla.local/sibilla-api:$version" "sibilla.local/sibilla-api:$api_content" \
		"sibilla.local/sibilla-router:$version" "sibilla.local/sibilla-console:$version" \
		"sibilla.local/sibilla-backup:$backup" ||
		die "cannot save the images of $name"
	docker rmi "sibilla.local/sibilla-api:$version" "sibilla.local/sibilla-router:$version" \
		"sibilla.local/sibilla-console:$version" >/dev/null 2>&1 || true
	# The archive's own sums have to match again, or the install refuses it for
	# the wrong reason: both files this changed are in them.
	for file in images.tar bundle.env; do
		sum=$(sha256sum "$root/$file" | cut -d' ' -f1)
		sed -i "s|^[0-9a-f]*  $file\$|$sum  $file|" "$root/SHA256SUMS"
	done
	tar -czf "$copy" -C "$dir" "$name" || die "cannot write $copy"
	rm -rf "$dir"
	# On stderr: this function's stdout is the archive's path.
	note "repacked $(basename "$archive") as $name${broken:+, with an API image that exits at start}" >&2
	printf '%s' "$copy"
}

# install_bundle <archive> [--upgrade]: the install or the upgrade in the box,
# the same command a person runs.
# shellcheck disable=SC2154 # dev_s3_endpoint and dev_s3_bucket come from dev-s3.sh
install_bundle() {
	local archive=$1 mode=${2:-}
	in_box rm -rf /root/sibilla /root/bundle.tar.gz
	docker cp "$archive" sibilla-box:/root/bundle.tar.gz >/dev/null || die "cannot copy $archive into the box"
	in_box bash -c "set -e
		mkdir -p /root/sibilla
		tar -xzf /root/bundle.tar.gz -C /root/sibilla
		install=\$(find /root/sibilla -maxdepth 2 -name install.sh | head -1)
		if [ '$mode' = --upgrade ]; then
			\"\$install\" --upgrade
		elif [ '$mode' = --upgrade-with-backups ]; then
			\"\$install\" --upgrade --backup-s3-endpoint $dev_s3_endpoint --backup-s3-bucket $dev_s3_bucket \
				--backup-s3-region garage --backup-s3-credentials-file /root/backup-credentials --backup-public-key /root/backup-public.asc
		else
			\"\$install\" --domain $THROWAWAY_DOMAIN --admin-email admin@$THROWAWAY_DOMAIN --with-test-mail \
				--tls-cert /root/tls.crt --tls-key /root/tls.key
		fi"
}

# box_kubectl is kubectl against the box's cluster.
box_kubectl() { KUBECONFIG="$here/.cache/vm/kubeconfig" kubectl "$@"; }

# wait_platform_archived waits for the platform database's sidecar to have a
# base backup and a segment in the bucket, which its status says.
wait_platform_archived() {
	local status _
	for _ in $(seq 120); do
		status=$(box_kubectl get --raw "/api/v1/namespaces/sibilla-system/pods/sibilla-db-0:9187/proxy/status" 2>/dev/null || true)
		if printf '%s' "$status" | grep -q '"base_backups":{"count":[1-9]' &&
			printf '%s' "$status" | grep -q '"last_pushed":"[0-9A-F]\{24\}"'; then
			return 0
		fi
		sleep 5
	done
	die "the platform database's sidecar has no base backup and no segment in the bucket after 10 minutes: $status"
}

# box_backups_ready puts what the upgrade turns backups on with in the box: the
# local S3 server in its cluster, and the credentials and the public key as the
# files a person passes the install.
box_backups_ready() {
	local dir="$work/backup"
	dev_backup_keys "$dir" || die "cannot make the backup key pair (gpg)"
	docker image inspect "$DEV_S3_IMAGE" >/dev/null 2>&1 || docker pull -q "$DEV_S3_IMAGE" >/dev/null ||
		die "cannot pull $DEV_S3_IMAGE"
	docker save "$DEV_S3_IMAGE" | in_box k3s ctr images import - >/dev/null || die "cannot import $DEV_S3_IMAGE into the box"
	dev_s3_up "$here" "$dir" box_kubectl || die "the local S3 server did not come up in the box"
	printf '%s\n%s\n' "$(cat "$dir/s3-access")" "$(cat "$dir/s3-secret")" |
		in_box sh -c 'umask 077 && cat >/root/backup-credentials' || die "cannot copy the S3 credentials into the box"
	in_box sh -c 'cat >/root/backup-public.asc' <"$dir/public-key.asc" || die "cannot copy the public key into the box"
}

# platform_db_window prints, in UTC to the second, when the platform database
# could have started to go away (the old pod's 30 s of grace before the new one
# was made) and the second after the new one was ready.
platform_db_window() {
	local made ready
	made=$(box_kubectl get pod -n sibilla-system sibilla-db-0 -o jsonpath='{.metadata.creationTimestamp}') ||
		die "cannot read when the platform database's pod was made"
	ready=$(box_kubectl get pod -n sibilla-system sibilla-db-0 \
		-o jsonpath='{.status.conditions[?(@.type=="Ready")].lastTransitionTime}') ||
		die "cannot read when the platform database's pod was ready"
	printf '%s %s\n' "$(date -u -d "$made - 30 seconds" +%Y-%m-%dT%H:%M:%S)" \
		"$(date -u -d "$ready + 1 second" +%Y-%m-%dT%H:%M:%S)"
}

# upgrade_step runs one step of the Node driver.
upgrade_step() {
	(cd "$here/e2e" && SIBILLA_E2E_TARGET=vm node upgrade.ts "$1")
}

# count_failures reads a loop's log, the first upgrade's by default, and answers
# the two counts the report needs.
count_failures() {
	awk '/ site /{ site++ } / rest /{ rest++ } END { printf "%d %d\n", site + 0, rest + 0 }' "${1:-$requests}"
}

# start_loop <log>: asks the site and the REST API every second into <log>
# until stop_loop, so a request that failed is one the upgrade caused.
start_loop() {
	setsid env UPGRADE_LOOP_SECONDS="${UPGRADE_LOOP_SECONDS:-900}" UPGRADE_REQUESTS_LOG="$1" bash -c \
		"cd '$here/e2e' && SIBILLA_E2E_TARGET=vm exec node upgrade.ts loop" >"$work/loop.log" 2>&1 &
	loop_pid=$!
	background+=("$loop_pid")
	sleep 2
}

stop_loop() {
	kill "$loop_pid" 2>/dev/null || true
	wait "$loop_pid" 2>/dev/null || true
	grep -E '^LOOP ' "$work/loop.log" >>"$state_log" || true
}

# The release step: a release of this tree under a version no real release
# has, signed with a key made here and served from this host to the box.
release_version=999.0.0
releases="$work/releases"
release_log="$work/release-server.log"

# release_keys makes the throwaway release key, another key that is not it, and
# the signers file of the first, the way deploy/release-signers names the real one.
release_keys() {
	rm -f "$work"/release-key "$work"/release-key.pub "$work"/other-key "$work"/other-key.pub
	ssh-keygen -q -t ed25519 -N '' -C release@sibilla -f "$work/release-key" || die "cannot make the release key"
	ssh-keygen -q -t ed25519 -N '' -C other -f "$work/other-key" || die "cannot make the other key"
	printf 'release@sibilla namespaces="sibilla-release" %s\n' "$(cut -d' ' -f1,2 "$work/release-key.pub")" \
		>"$work/release-signers"
}

# release_trees writes three releases of the same version, each under its own
# base URL: the good one, one whose tarball differs by one byte, and one whose
# SHA256SUMS is signed by the other key.
release_trees() { # <tarball>
	local tarball=$1 good="$releases/good/download/$release_version" bad
	rm -rf "$releases"
	SIBILLA_RELEASE_KEY="$work/release-key" SIBILLA_RELEASE_SIGNERS="$work/release-signers" \
		"$here/scripts/release-assets.sh" "$good" "$tarball" >>"$state_log" || die "cannot make the release"

	bad="$releases/tampered/download/$release_version"
	mkdir -p "$bad"
	cp "$good/SHA256SUMS" "$good/SHA256SUMS.sig" "$bad/"
	cp "$good/$(basename "$tarball")" "$bad/"
	python3 -I -c 'import sys
with open(sys.argv[1], "r+b") as f:
    f.seek(4096); b = f.read(1); f.seek(4096); f.write(bytes([b[0] ^ 1]))' "$bad/$(basename "$tarball")" ||
		die "cannot change a byte of the tarball"

	bad="$releases/other-key/download/$release_version"
	mkdir -p "$bad"
	cp "$good/SHA256SUMS" "$bad/"
	ln "$good/$(basename "$tarball")" "$bad/"
	ssh-keygen -q -Y sign -f "$work/other-key" -n sibilla-release "$bad/SHA256SUMS" || die "cannot sign with the other key"
}

# release_server serves $releases on the box network's gateway, which is this
# host as the box sees it, on a free port, and answers /latest with the
# redirect GitHub gives. Every request is logged, so a test can tell what the
# box downloaded.
release_server() {
	local gateway port_file="$work/release-server.port" _
	gateway=$(docker network inspect sibilla-box -f '{{(index .IPAM.Config 0).Gateway}}') ||
		die "cannot read the box network's gateway"
	rm -f "$port_file"
	: >"$release_log"
	cat >"$work/release-server.py" <<'PYTHON'
import functools, http.server, sys

root, host, port_file, log_file, latest = sys.argv[1:6]

class Releases(http.server.SimpleHTTPRequestHandler):
    def send_head(self):
        path = self.path.rstrip("/")
        if path.endswith("/latest"):
            self.send_response(302)
            self.send_header("Location", path[: -len("latest")] + "tag/" + latest)
            self.send_header("Content-Length", "0")
            self.end_headers()
            return None
        return super().send_head()

    def log_message(self, format, *args):
        with open(log_file, "a") as log:
            log.write((format % args) + "\n")

server = http.server.ThreadingHTTPServer((host, 0), functools.partial(Releases, directory=root))
with open(port_file, "w") as f:
    f.write(str(server.server_address[1]))
server.serve_forever()
PYTHON
	setsid python3 -I "$work/release-server.py" "$releases" "$gateway" "$port_file" "$release_log" "$release_version" \
		>"$work/release-server.out" 2>&1 &
	background+=("$!")
	for _ in $(seq 50); do
		[ -s "$port_file" ] && break
		sleep 0.2
	done
	[ -s "$port_file" ] || die "the release server did not start: $(cat "$work/release-server.out")"
	release_base="http://$gateway:$(cat "$port_file")"
}

# box_upgrade <base> [argument...]: sibilla-upgrade in the box, with the
# throwaway signers where a server keeps the release keys.
box_upgrade() {
	local base=$1
	shift
	in_box sh -c 'cat >/var/lib/sibilla/release-signers' <"$work/release-signers" ||
		die "cannot write the release signers in the box"
	in_box env SIBILLA_RELEASE_URL="$base" sibilla-upgrade "$@"
}

# expect_refused <what> <message> <base> [argument...]: sibilla-upgrade fails,
# says <message>, and leaves neither the download nor an unpacked folder.
expect_refused() {
	local what=$1 message=$2 base=$3 out rc
	shift 3
	note "$what"
	set +e
	out=$(box_upgrade "$base" "$@" 2>&1)
	rc=$?
	set -e
	printf '%s\n' "$out" | tee -a "$state_log"
	[ "$rc" -ne 0 ] || die "$what: sibilla-upgrade was not refused"
	printf '%s\n' "$out" | grep -q -- "$message" || die "$what: refused without saying \"$message\""
	if [ "${keeps_install:-}" != 1 ]; then
		in_box test ! -e "/var/lib/sibilla/releases/$release_version" ||
			die "$what: the download was left in the box"
		in_box test ! -e "/opt/sibilla-$release_version-$(host_arch)" || die "$what: a release was unpacked"
	fi
}

# tarball_requests counts the requests for a tarball the release server had.
tarball_requests() { grep -c '\.tar\.gz' "$release_log" || true; }

mkdir -p "$work"
: >"$state_log"

the_box_is_not_up
require_room "the upgrade test"
note "the content tags of the images a project's pods run"
"$here/scripts/image-tag-test.sh" | tee -a "$state_log" || die "the content tags do not follow the binaries"
note "the bundle of $old_commit and the bundle of this tree"
old_bundle=$(bundle_of "$old_commit" "$old_tree")
require_room "this tree's bundle"
make -C "$here" --no-print-directory dist >"$work/dist-this.log" 2>&1 ||
	die "cannot build this tree's bundle: see $work/dist-this.log"
new_bundle=$(find "$here/dist" -maxdepth 1 -name "sibilla-*-$(host_arch).tar.gz" -printf '%T@ %p\n' |
	sort -rn | head -1 | cut -d' ' -f2-)
[ -n "$new_bundle" ] || die "this tree's bundle is not in dist/"
note "from $(basename "$old_bundle"), to $(basename "$new_bundle")"
new_version=$(bundle_version "$new_bundle")
[ -n "$new_version" ] || die "cannot read the version of $new_bundle"

note "the box, and the install of $old_commit"
require_floor "before the box"
make -C "$here" --no-print-directory box-up >"$work/box.log" 2>&1 || die "cannot bring the box up: see $work/box.log"
make -C "$here" --no-print-directory box-install BOX_BUNDLE="$old_bundle" >>"$work/box.log" 2>&1 ||
	die "the install of $old_commit failed: see $work/box.log"
"$here/scripts/box.sh" kubeconfig >/dev/null || die "cannot read the box's kubeconfig"

note "a project with everything a project has"
make -C "$here" --no-print-directory e2e-deps >/dev/null || die "cannot install the suite's dependencies"
# The driver links the project with this tree's sibilla CLI, which a fresh
# clone has not built yet.
make -C "$here" --no-print-directory cli >/dev/null || die "cannot build the sibilla CLI"
upgrade_step before | tee -a "$state_log"
upgrade_step uidBefore | tee -a "$state_log"
note "a local S3 server in the box, for the backups the upgrade turns on"
box_backups_ready

# The loop runs from the first second of the upgrade to the last, so a request
# that failed is one the upgrade caused.
note "asking the site and the REST API every second while the upgrade runs"
start_loop "$requests"

require_floor "before the upgrade"
note "the upgrade to $(basename "$new_bundle")"
# The project comes back healthy on its own, which is what the upgrade promises;
# the wait runs alongside the install so it covers the whole of it.
setsid bash -c "cd '$here/e2e' && SIBILLA_E2E_TARGET=vm exec node upgrade.ts healthy" >"$work/healthy.log" 2>&1 &
background+=("$!")
started=$SECONDS
install_bundle "$new_bundle" --upgrade-with-backups 2>&1 | tee -a "$state_log" ||
	die "the upgrade failed: see $state_log"
note "the upgrade took $((SECONDS - started))s"

stop_loop

note "everything the project had before the upgrade"
# The project's Postgres restarted for its backups: once they work, it is up.
note "the project's backups work"
upgrade_step backups | tee -a "$state_log"
# Both projects' Postgres pods restarted for their backups, and the second only
# once the first served again.
note "the two projects' Postgres pods restarted one at a time"
upgrade_step oneAtATime | tee -a "$state_log"
UPGRADE_EXPECT_VERSION=$new_version UPGRADE_BACKUPS_TURNED_ON=1 upgrade_step after | tee -a "$state_log"
# Turning backups on restarts the platform database once too, which the upgrade
# says, and from then on its WAL reaches the bucket.
note "the platform database is archived"
grep -q 'platform database: restarted once for its backups' "$state_log" ||
	die "the upgrade did not say the platform database restarted for its backups"
wait_platform_archived
# From here on the project's Postgres is the one with its backups.
upgrade_step uidBefore | tee -a "$state_log"

read -r site_failures rest_failures <<<"$(count_failures)"
requests_seen=$(wc -l <"$requests")
note "$requests_seen requests, $site_failures failed on the site, $rest_failures on REST"
# Sites are read from the platform database, and turning backups on restarts it
# once: while it is away a site answers 503. That is the only gap allowed, from
# the moment the old pod could start to stop (its 30 s of grace before the new
# one was made) to the second after the new one is ready. Any other failure
# is the upgrade taking a site down.
read -r db_away db_back <<<"$(platform_db_window)"
site_outside=$(awk -v from="$db_away" -v to="$db_back" \
	'/ site / { at = substr($1, 1, 19); if (at < from || at > to) n++ } END { print n + 0 }' "$requests")
if [ "$site_failures" -gt 0 ]; then
	printf 'upgrade-test: %d request(s) to the site failed, %d of them outside the platform database restart (%s to %s): %s\n' \
		"$site_failures" "$site_outside" "$db_away" "$db_back" "$requests" >&2
fi
[ "$site_outside" -eq 0 ] ||
	die "$site_outside requests to the site failed during the upgrade while the platform database was up: see $requests"
# Turning backups on restarts the project's Postgres once (decision 0024), and
# REST answers 503 while it comes back: that is the only gap allowed, a minute.
if [ "$rest_failures" -gt 0 ]; then
	printf 'upgrade-test: %d request(s) to REST failed, while Postgres restarted for its backups: %s\n' \
		"$rest_failures" "$requests" >&2
fi
[ "$rest_failures" -le 60 ] ||
	die "$rest_failures requests to the REST API failed during the upgrade, more than the minute a Postgres restart takes: see $requests"

# The upgrade again: nothing to do.
note "the same bundle again"
again=$(install_bundle "$new_bundle" --upgrade 2>&1)
printf '%s\n' "$again" | tee -a "$state_log"
printf '%s\n' "$again" | grep -q 'already at' ||
	die "the same bundle again did not say the server is already at this version"

# A new backup key: every project and the platform database get a backup with
# it, and the same key once more starts none of that.
note "the same bundle with a new backup key"
dev_backup_keys "$work/backup-b" || die "cannot make the second backup key pair (gpg)"
in_box sh -c 'cat >/root/backup-public.asc' <"$work/backup-b/public-key.asc" || die "cannot copy the new public key into the box"
started=$SECONDS
rekeyed=$(install_bundle "$new_bundle" --upgrade-with-backups 2>&1) || {
	printf '%s\n' "$rekeyed" | tee -a "$state_log"
	die "the upgrade with a new backup key failed"
}
printf '%s\n' "$rekeyed" | tee -a "$state_log"
note "the key change took $((SECONDS - started))s"
printf '%s\n' "$rekeyed" | grep -q 'the backup key changed from' || die "the upgrade did not say the backup key changed"
for ref in $(box_kubectl get namespaces -l sibilla.dev/project=true -o jsonpath='{.items[*].metadata.name}'); do
	printf '%s\n' "$rekeyed" | grep -qE "^  $ref: base backup base_[0-9A-F]{24}, keys " ||
		die "the upgrade printed no new base backup for $ref"
done
printf '%s\n' "$rekeyed" | grep -qE '^  platform database: .*/platform/dumps/platform-' ||
	die "the upgrade printed no platform dump with the new key"
printf '%s\n' "$rekeyed" | grep -q 'every project and the platform database have a backup with it' ||
	die "the summary does not say every backup is on the new key"
same_key=$(install_bundle "$new_bundle" --upgrade-with-backups 2>&1) || {
	printf '%s\n' "$same_key" | tee -a "$state_log"
	die "the upgrade with the same backup key failed"
}
printf '%s\n' "$same_key" | tee -a "$state_log"
! printf '%s\n' "$same_key" | grep -qE 'backup key (changed|:)' || die "the same backup key again started new backups"

# The old bundle again: refused, and nothing changes.
note "the old bundle again"
set +e
refused=$(install_bundle "$old_bundle" --upgrade 2>&1)
rc=$?
set -e
printf '%s\n' "$refused" | tee -a "$state_log"
[ "$rc" -ne 0 ] || die "the old bundle was accepted as an upgrade"
# A bundle from before this command has no --upgrade to run, which is a refusal
# too: either way the server is not moved backwards.
printf '%s\n' "$refused" | grep -qE 'older than|unknown argument: --upgrade' ||
	die "the old bundle was refused without saying why"

# A bundle whose API image exits at start: the platform has to come back on the
# one it ran before.
note "a bundle whose API image exits at start"
broken=$(repacked_bundle "$new_bundle" "$new_version-broken" broken)
set +e
failed=$(install_bundle "$broken" --upgrade 2>&1)
rc=$?
set -e
printf '%s\n' "$failed" | tee -a "$state_log"
[ "$rc" -ne 0 ] || die "a bundle whose API image exits at start was accepted"
printf '%s\n' "$failed" | grep -q 'putting back the manifests' ||
	die "the failed upgrade did not say it put the manifests back"
note "the platform answers again after the failed upgrade"
upgrade_step healthy | tee -a "$state_log"
# It is back on the bundle it ran just before, not on the one it was first
# installed from.
UPGRADE_EXPECT_VERSION=$new_version upgrade_step after | tee -a "$state_log"

# sibilla-upgrade, from a release of this tree served by this host.
note "a signed release of this tree as $release_version, served to the box"
release_tarball=$(repacked_bundle "$new_bundle" "$release_version")
release_keys
release_trees "$release_tarball"
rm -f "$release_tarball"
release_server
note "the releases are at $release_base"

expect_refused "a tarball changed by one byte" "the checksum check failed" "$release_base/tampered" "$release_version"
expect_refused "a SHA256SUMS signed by another key" "the signature check failed" "$release_base/other-key" "$release_version"
# The same checks from a file:// base, which is what assets copied to the
# server by hand use: the signature fails before any tarball is needed.
in_box rm -rf /root/release-files
in_box mkdir -p "/root/release-files/download/$release_version"
for asset in SHA256SUMS SHA256SUMS.sig; do
	docker cp "$releases/other-key/download/$release_version/$asset" \
		"sibilla-box:/root/release-files/download/$release_version/$asset" >/dev/null ||
		die "cannot copy $asset into the box"
done
expect_refused "a file:// release signed by another key" "the signature check failed" \
	file:///root/release-files "$release_version"
expect_refused "a file:// release without a version" "name the version" file:///root/release-files

# The release holds the same images as the bundle the box runs: the backup
# image keeps its tag, so the project's Postgres pod stays and REST never stops.
note "sudo sibilla-upgrade $release_version, with REST asked every second"
upgrade_step uidBefore | tee -a "$state_log"
release_requests="$work/release-requests.log"
start_loop "$release_requests"
started=$SECONDS
box_upgrade "$release_base/good" "$release_version" 2>&1 | tee -a "$state_log" ||
	die "sibilla-upgrade $release_version failed: see $state_log"
note "sibilla-upgrade took $((SECONDS - started))s"
upgrade_step healthy | tee -a "$state_log"
stop_loop
read -r release_site_failures release_rest_failures <<<"$(count_failures "$release_requests")"
note "$(wc -l <"$release_requests") requests, $release_site_failures failed on the site, $release_rest_failures on REST"
[ "$release_rest_failures" -eq 0 ] ||
	die "$release_rest_failures requests to REST failed during an upgrade that changed no project's pods: see $release_requests"
UPGRADE_EXPECT_VERSION=$release_version upgrade_step after | tee -a "$state_log"
in_box test ! -e "/var/lib/sibilla/releases/$release_version/$(basename "$release_tarball")" ||
	die "the tarball was left in /var/lib/sibilla/releases after the upgrade"

downloaded=$(tarball_requests)
keeps_install=1
expect_refused "the installed version again" "is not newer" "$release_base/good" "$release_version"
expect_refused "the latest release, which is the installed one" "is not newer" "$release_base/good"
[ "$(tarball_requests)" = "$downloaded" ] || die "a refused version still downloaded its tarball: see $release_log"

printf '\nupgrade-test: all of it passed\n'
printf '  the site and the REST API: %s requests, %s failed on the site, %s on REST\n' \
	"$requests_seen" "$site_failures" "$rest_failures"
printf '  sibilla-upgrade %s from a signed release, and its six refusals\n' "$release_version"
printf '  the same images as %s: %s failed on the site, %s on REST, and the Postgres pod is the same one\n' \
	"$release_version" "$release_site_failures" "$release_rest_failures"

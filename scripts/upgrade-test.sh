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

# The commit whose bundle the first real install runs (docs/handoff.md).
old_commit=${UPGRADE_FROM:-9a657a1}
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

# broken_bundle <archive>: a copy of a bundle whose API image exits at start, so
# the new platform never comes up and the upgrade has to put the old one back.
# The copy is the whole bundle with its images and its sums replaced, so it is an
# install script the box can run.
broken_bundle() {
	local archive=$1 name copy version image sum file
	name=$(basename "$archive" .tar.gz)
	copy="$work/$name-broken.tar.gz"
	[ -f "$copy" ] && { printf '%s' "$copy"; return 0; }

	rm -rf "$work/broken"
	mkdir -p "$work/broken"
	tar -xzf "$archive" -C "$work/broken" || die "cannot unpack $archive"
	version=$(sed -n 's/^SIBILLA_BUNDLE_VERSION=//p' "$work/broken/bundle.env")
	[ -n "$version" ] || die "cannot read the version of $archive"
	# A version and a date of its own: the same ones would make it the bundle the
	# server already runs, which the upgrade rightly says there is nothing to do
	# about.
	image="sibilla.local/sibilla-api:$version-broken"
	sed -i "s|^SIBILLA_BUNDLE_VERSION=.*|SIBILLA_BUNDLE_VERSION=$version-broken|" "$work/broken/bundle.env"
	sed -i "s|^SIBILLA_BUNDLE_BUILT=.*|SIBILLA_BUNDLE_BUILT=$(date -u +%Y-%m-%dT%H:%M:%SZ)|" "$work/broken/bundle.env"
	docker load -i "$work/broken/images.tar" >/dev/null || die "cannot load the images of $archive"
	docker image inspect "sibilla.local/sibilla-api:$version" >/dev/null 2>&1 ||
		die "$archive carries no sibilla.local/sibilla-api:$version"

	printf '#!/bin/sh\necho "the API of this bundle exits at start, on purpose" >&2\nexit 1\n' \
		>"$work/broken/entrypoint"
	chmod 0755 "$work/broken/entrypoint"
	cat >"$work/broken/Dockerfile" <<DOCKERFILE
FROM sibilla.local/sibilla-api:$version
COPY entrypoint /entrypoint
ENTRYPOINT ["/entrypoint"]
DOCKERFILE
	docker build -q -t "$image" "$work/broken" >/dev/null || die "cannot build the broken API image"
	rm -f "$work/broken/Dockerfile" "$work/broken/entrypoint"
	# All four images of the bundle, under the version this bundle says it is:
	# only the API is broken, and the install asks for every one of them.
	docker tag "sibilla.local/sibilla-router:$version" "sibilla.local/sibilla-router:$version-broken" ||
		die "cannot tag the router image"
	docker tag "sibilla.local/sibilla-console:$version" "sibilla.local/sibilla-console:$version-broken" ||
		die "cannot tag the console image"
	docker tag "sibilla.local/sibilla-backup:$version" "sibilla.local/sibilla-backup:$version-broken" ||
		die "cannot tag the backup image"
	docker save -o "$work/broken/images.tar" \
		"$image" "sibilla.local/sibilla-router:$version-broken" "sibilla.local/sibilla-console:$version-broken" \
		"sibilla.local/sibilla-backup:$version-broken" >/dev/null ||
		die "cannot save the broken bundle's images"
	# The archive's own sums have to match again, or the install refuses it for
	# the wrong reason: both files this changed are in them.
	local file
	for file in images.tar bundle.env; do
		sum=$(sha256sum "$work/broken/$file" | cut -d' ' -f1)
		sed -i "s|^[0-9a-f]*  $file\$|$sum  $file|" "$work/broken/SHA256SUMS"
	done
	tar -czf "$copy" -C "$work/broken" . || die "cannot write $copy"
	# On stderr: this function's stdout is the archive's path.
	note "the API image of $name is now one that exits at start" >&2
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
		if [ '$mode' = --upgrade ]; then
			/root/sibilla/install.sh --upgrade
		elif [ '$mode' = --upgrade-with-backups ]; then
			/root/sibilla/install.sh --upgrade --backup-s3-endpoint $dev_s3_endpoint --backup-s3-bucket $dev_s3_bucket \
				--backup-s3-region garage --backup-s3-credentials-file /root/backup-credentials --backup-public-key /root/backup-public.asc
		else
			/root/sibilla/install.sh --domain $THROWAWAY_DOMAIN --admin-email admin@$THROWAWAY_DOMAIN --with-test-mail \
				--tls-cert /root/tls.crt --tls-key /root/tls.key
		fi"
}

# box_kubectl is kubectl against the box's cluster.
box_kubectl() { KUBECONFIG="$here/.cache/vm/kubeconfig" kubectl "$@"; }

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

# upgrade_step runs one step of the Node driver.
upgrade_step() {
	(cd "$here/e2e" && SIBILLA_E2E_TARGET=vm node upgrade.ts "$1")
}

# record_request_failures reads the loop's log and answers the two counts the
# report needs.
count_failures() {
	awk '/ site /{ site++ } / rest /{ rest++ } END { printf "%d %d\n", site + 0, rest + 0 }' "$requests"
}

mkdir -p "$work"
: >"$state_log"

the_box_is_not_up
require_room "the upgrade test"
note "the bundle of $old_commit and the bundle of this tree"
old_bundle=$(bundle_of "$old_commit" "$old_tree")
require_room "this tree's bundle"
make -C "$here" --no-print-directory dist >"$work/dist-this.log" 2>&1 ||
	die "cannot build this tree's bundle: see $work/dist-this.log"
new_bundle=$(find "$here/dist" -maxdepth 1 -name "sibilla-*-$(host_arch).tar.gz" -printf '%T@ %p\n' |
	sort -rn | head -1 | cut -d' ' -f2-)
[ -n "$new_bundle" ] || die "this tree's bundle is not in dist/"
note "from $(basename "$old_bundle"), to $(basename "$new_bundle")"
new_version=$(tar -xzOf "$new_bundle" ./bundle.env | sed -n 's/^SIBILLA_BUNDLE_VERSION=//p')
[ -n "$new_version" ] || die "cannot read the version of $new_bundle"

note "the box, and the install of $old_commit"
require_floor "before the box"
make -C "$here" --no-print-directory box-up >"$work/box.log" 2>&1 || die "cannot bring the box up: see $work/box.log"
make -C "$here" --no-print-directory box-install BOX_BUNDLE="$old_bundle" >>"$work/box.log" 2>&1 ||
	die "the install of $old_commit failed: see $work/box.log"
"$here/scripts/box.sh" kubeconfig >/dev/null || die "cannot read the box's kubeconfig"

note "a project with everything a project has"
make -C "$here" --no-print-directory e2e-deps >/dev/null || die "cannot install the suite's dependencies"
upgrade_step before | tee -a "$state_log"
upgrade_step uidBefore | tee -a "$state_log"
note "a local S3 server in the box, for the backups the upgrade turns on"
box_backups_ready

# The loop runs from the first second of the upgrade to the last, so a request
# that failed is one the upgrade caused.
note "asking the site and the REST API every second while the upgrade runs"
setsid env UPGRADE_LOOP_SECONDS="${UPGRADE_LOOP_SECONDS:-900}" bash -c \
	"cd '$here/e2e' && SIBILLA_E2E_TARGET=vm exec node upgrade.ts loop" >"$work/loop.log" 2>&1 &
loop_pid=$!
background+=("$loop_pid")
sleep 2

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

kill "$loop_pid" 2>/dev/null || true
wait "$loop_pid" 2>/dev/null || true
grep -E '^LOOP ' "$work/loop.log" >>"$state_log" || true

note "everything the project had before the upgrade"
# The project's Postgres restarted for its backups: once they work, it is up.
note "the project's backups work"
upgrade_step backups | tee -a "$state_log"
UPGRADE_EXPECT_VERSION=$new_version UPGRADE_BACKUPS_TURNED_ON=1 upgrade_step after | tee -a "$state_log"
# From here on the project's Postgres is the one with its backups.
upgrade_step uidBefore | tee -a "$state_log"

read -r site_failures rest_failures <<<"$(count_failures)"
requests_seen=$(wc -l <"$requests")
note "$requests_seen requests, $site_failures failed on the site, $rest_failures on REST"
# The first upgrade replaces a sites pod the old bundle's template made, which
# has no drain pause: it goes the moment it is told to, and a request already on
# it waits. That pod is the only one this can happen to, and the pause is what
# keeps the next upgrade free of it, so it is named and counted, not hidden.
if [ "$site_failures" -gt 0 ]; then
	printf 'upgrade-test: %d request(s) to the site failed, on the pod the old bundle made (no drain pause): %s\n' \
		"$site_failures" "$requests" >&2
fi
[ "$site_failures" -le 1 ] ||
	die "$site_failures requests to the site failed during the upgrade, and only the one the old pod takes is expected: see $requests"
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
broken=$(broken_bundle "$new_bundle")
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

printf '\nupgrade-test: all of it passed\n'
printf '  the site and the REST API: %s requests, %s failed on the site, %s on REST\n' \
	"$requests_seen" "$site_failures" "$rest_failures"

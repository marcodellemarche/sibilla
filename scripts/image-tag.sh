#!/usr/bin/env bash
# The build arguments of our images and the content tag of the ones a project's
# pods run. Sourced by dist.sh and image-tag-test.sh, after deploy/versions.env.

# image_build_args <arch>: sets the array image_build_args to the arguments every
# image of ours is built with.
# shellcheck disable=SC2034 # the array is the callers'
image_build_args() {
	local arch=$1
	# shellcheck disable=SC2153 # the pins come from versions.env
	image_build_args=(
		--platform linux/"$arch"
		--build-arg TARGETARCH="$arch"
		--build-arg SIBILLA_API_BUILD_IMAGE="$SIBILLA_API_BUILD_IMAGE"
		--build-arg SIBILLA_API_RUNTIME_IMAGE="$SIBILLA_API_RUNTIME_IMAGE"
		--build-arg SIBILLA_CONSOLE_NODE_IMAGE="$SIBILLA_CONSOLE_NODE_IMAGE"
		--build-arg SIBILLA_BACKUP_RUNTIME_IMAGE="$SIBILLA_BACKUP_RUNTIME_IMAGE"
		--build-arg WALG_VERSION="$WALG_VERSION"
		--build-arg WALG_SHA256_AMD64="$WALG_SHA256_AMD64"
		--build-arg WALG_SHA256_ARM64="$WALG_SHA256_ARM64"
	)
}

# content_tag <context> <dockerfile> <arch>: a tag that changes only with the
# files of the content stage, the Dockerfile and the build arguments, never with the version.
content_tag() {
	local context=$1 dockerfile=$2 arch=$3 dir sum
	image_build_args "$arch"
	dir=$(mktemp -d) || return 1
	if ! docker build -q -f "$dockerfile" --target content "${image_build_args[@]}" \
		--output type=local,dest="$dir" "$context" >/dev/null; then
		rm -rf "$dir"
		return 1
	fi
	sum=$({
		sha256sum <"$dockerfile"
		printf '%s\n' "${image_build_args[@]}"
		(cd "$dir" && find . -type f -printf '%m %p\n' | LC_ALL=C sort)
		(cd "$dir" && find . -type f -print0 | LC_ALL=C sort -z | xargs -0 -r sha256sum)
	} | sha256sum | cut -c1-16)
	rm -rf "$dir"
	printf 'content-%s' "$sum"
}

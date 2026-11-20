#!/usr/bin/env bash
# Fetches the pinned shellcheck release into the cache and verifies its checksum.
# The version, the checksums and the archive suffix come from the Makefile; they
# are not repeated here.
set -euo pipefail

version=$1
suffix=$2
expected_sha256=$3
cache=$4

install_dir="$cache/shellcheck-$version-$suffix"
if [ -x "$install_dir/shellcheck" ]; then
	exit 0
fi

archive="$cache/shellcheck-$version.$suffix.tar.xz"
if [ ! -f "$archive" ]; then
	url="https://github.com/koalaman/shellcheck/releases/download/v$version/shellcheck-v$version.$suffix.tar.xz"
	mkdir -p "$cache"
	curl -fsSL -o "$archive.part" "$url" || {
		rm -f "$archive.part"
		echo "cannot download $url" >&2
		exit 1
	}
	mv "$archive.part" "$archive"
fi

actual_sha256=$(sha256sum "$archive" | cut -d' ' -f1)
if [ "$actual_sha256" != "$expected_sha256" ]; then
	rm -f "$archive"
	echo "shellcheck checksum mismatch for $archive: got $actual_sha256, want $expected_sha256" >&2
	exit 1
fi

mkdir -p "$install_dir"
tar -xJf "$archive" -C "$install_dir" --strip-components=1

#!/usr/bin/env bash
# The content tags follow the binaries, not the sources or the version. Copies of
# the tree rebuild from scratch, so an equal tag also says the build is reproducible.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
# shellcheck disable=SC1091
# the pins the images are built with
source "$here/deploy/versions.env"
# shellcheck disable=SC1091
# content_tag
source "$here/scripts/image-tag.sh"

case "$(uname -m)" in
x86_64) arch=amd64 ;;
aarch64) arch=arm64 ;;
*) echo "image-tag-test: unsupported architecture $(uname -m)" >&2; exit 1 ;;
esac

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
failed=0

report() { # <pass|fail> <what>
	printf '%s %s\n' "$(printf '%s' "$1" | tr '[:lower:]' '[:upper:]')" "$2"
	[ "$1" = pass ] || failed=1
}

# tree_copy <dir>: the Go sources this tree's images build from, tracked or not.
tree_copy() {
	mkdir -p "$1"
	(cd "$here" && git ls-files -co --exclude-standard -- go.mod go.sum cmd internal deploy .dockerignore |
		tar -cf - -T -) | tar -xf - -C "$1"
}

tags_of() { # <context>
	printf '%s %s' "$(content_tag "$1" "$1/deploy/api/Dockerfile" "$arch")" \
		"$(content_tag "$1" "$1/deploy/backup/Dockerfile" "$arch")"
}

read -r api backup <<<"$(tags_of "$here")"
printf 'this tree: api %s, backup %s\n' "$api" "$backup"

tree_copy "$work/comment"
printf '\n// A comment changes no byte of the binary.\n' >>"$work/comment/cmd/sibilla-backup/main.go"
read -r comment_api comment_backup <<<"$(tags_of "$work/comment")"
if [ "$comment_api" = "$api" ] && [ "$comment_backup" = "$backup" ]; then
	report pass "a comment in the backup code keeps both tags"
else
	report fail "a comment in the backup code keeps both tags: api $comment_api, backup $comment_backup"
fi

tree_copy "$work/changed"
sed -i 's|usage: sibilla-backup sidecar|usage of sibilla-backup: sidecar|' "$work/changed/cmd/sibilla-backup/main.go"
grep -q 'usage of sibilla-backup' "$work/changed/cmd/sibilla-backup/main.go" ||
	{ echo "image-tag-test: the change to the backup code did not apply" >&2; exit 1; }
read -r changed_api changed_backup <<<"$(tags_of "$work/changed")"
if [ "$changed_backup" != "$backup" ]; then
	report pass "a change to the backup code gives the backup image a new tag ($changed_backup)"
else
	report fail "a change to the backup code gives the backup image a new tag"
fi
if [ "$changed_api" = "$api" ]; then
	report pass "a change to the backup code keeps the API image's tag"
else
	report fail "a change to the backup code keeps the API image's tag: $changed_api"
fi

exit "$failed"

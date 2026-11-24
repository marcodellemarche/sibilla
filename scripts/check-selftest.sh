#!/usr/bin/env bash
# Proves make check fails on a broken change and names the cause: each break goes
# into a fresh copy of the repository and the expected step must report it.
set -euo pipefail

repo=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

failures=0
report() {
	if [ "$1" = pass ]; then
		printf 'PASS %s\n' "$2"
	else
		printf 'FAIL %s\n' "$2"
		failures=$((failures + 1))
	fi
}

# The tracked files plus anything new that git would track, so the self-test
# works before the branch is committed. Ignored paths (.cache, .worktrees) stay out.
copy_repo() {
	local dest=$1
	mkdir -p "$dest"
	(cd "$repo" && git ls-files -z --cached --others --exclude-standard) |
		(cd "$repo" && tar --null -T - -c -f -) |
		tar -xf - -C "$dest"
	# The copy typechecks its own sources but reuses the installed dependencies,
	# so a self-test case does not need the network.
	if [ -d "$repo/e2e/node_modules" ]; then
		ln -s "$repo/e2e/node_modules" "$dest/e2e/node_modules"
	fi
	if [ -d "$repo/cmd/sibilla-console/web/node_modules" ]; then
		ln -s "$repo/cmd/sibilla-console/web/node_modules" "$dest/cmd/sibilla-console/web/node_modules"
	fi
}

run_check() {
	local dir=$1
	(cd "$dir" && make --no-print-directory check CACHE="$repo/.cache" 2>&1) || return $?
}

# Breaks. Each one writes a file into the copy it is given.
break_gofmt() {
	cat >"$1/cmd/sibilla-api/badformat.go" <<'EOF'
package main

func badFormat( ) {
}
EOF
}

break_govet() {
	cat >"$1/cmd/sibilla-api/badprintf.go" <<'EOF'
package main

import "fmt"

func badPrintf(n int) {
	fmt.Printf("%s\n", n)
}
EOF
}

break_staticcheck() {
	cat >"$1/cmd/sibilla-api/badstaticcheck.go" <<'EOF'
package main

func unusedHelper() {}
EOF
}

break_gotest() {
	cat >"$1/cmd/sibilla-api/badtest_test.go" <<'EOF'
package main

import "testing"

func TestDeliberatelyBroken(t *testing.T) {
	t.Error("this test is meant to fail")
}
EOF
}

break_shellcheck() {
	cat >"$1/scripts/bad-shell.sh" <<'EOF'
#!/usr/bin/env bash
name=$1
echo $name
EOF
}

break_compile() {
	cat >"$1/cmd/sibilla-api/badcompile.go" <<'EOF'
package main

func broken() {
	undefinedIdentifier()
}
EOF
}

break_e2etypecheck() {
	cat >"$1/e2e/test/badtype.test.ts" <<'EOF'
import test from 'node:test'

test('a test with a type error', () => {
	const count: number = 'not a number'
	console.log(count)
})
EOF
}

# The token keeps its shape, so only the contrast rule can catch it.
break_designtokens() {
	sed -i '0,/--sib-muted: #a3abb2;/s//--sib-muted: #4a5058;/' "$1/docs/design/tokens.css"
}

# A type error in the application, which only its own type check sees.
break_consoleweb() {
	cat >"$1/cmd/sibilla-console/web/src/badtype.ts" <<'EOF'
export const count: number = 'not a number'
EOF
}

case_check() {
	local name=$1 expected_step=$2 apply=$3
	shift 3
	local dir="$work/$name" output rc

	copy_repo "$dir"
	"$apply" "$dir"
	set +e
	output=$(run_check "$dir")
	rc=$?
	set -e

	if [ "$rc" -eq 0 ]; then
		report fail "$name (make check exited 0)"
		printf '%s\n' "$output"
		return
	fi
	if ! printf '%s\n' "$output" | grep -qx "FAIL $expected_step"; then
		report fail "$name (summary has no 'FAIL $expected_step')"
		printf '%s\n' "$output"
		return
	fi
	local expected
	for expected in "$@"; do
		if ! printf '%s\n' "$output" | grep -qF "$expected"; then
			report fail "$name (output does not contain '$expected')"
			printf '%s\n' "$output"
			return
		fi
	done
	report pass "$name ($expected_step fails, output mentions $*)"
}

# The unchanged copy has to pass, otherwise every case below proves nothing.
clean="$work/clean"
copy_repo "$clean"
set +e
clean_output=$(run_check "$clean")
clean_rc=$?
set -e
if [ "$clean_rc" -eq 0 ]; then
	report pass "clean copy (make check exits 0)"
else
	report fail "clean copy (make check exited $clean_rc)"
	printf '%s\n' "$clean_output"
fi

case_check gofmt gofmt break_gofmt cmd/sibilla-api/badformat.go
case_check govet "go vet" break_govet cmd/sibilla-api/badprintf.go
case_check staticcheck staticcheck break_staticcheck cmd/sibilla-api/badstaticcheck.go
case_check shellcheck shellcheck break_shellcheck scripts/bad-shell.sh
# go test prints a failure as <file>:<line> inside the package, so the package
# path on the FAIL line is what carries the directory.
case_check gotest "go test" break_gotest badtest_test.go sibilla/cmd/sibilla-api
case_check compile "go vet" break_compile cmd/sibilla-api/badcompile.go
# tsc prints the path relative to e2e/, which is where the check runs it.
case_check e2etypecheck "e2e typecheck" break_e2etypecheck test/badtype.test.ts
# The design check prints the file, the token, the theme and the ratio.
case_check designtokens "design tokens" break_designtokens docs/design/tokens.css "muted #4a5058 on bg #14171a in dark is 2.21:1"
# tsc prints the path relative to the application's folder, which is where the
# check runs it.
case_check consoleweb "console web" break_consoleweb badtype.ts "src/badtype.ts"

if [ "$failures" -ne 0 ]; then
	printf '\n%d self-test case(s) failed\n' "$failures"
	exit 1
fi

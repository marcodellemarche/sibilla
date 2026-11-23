#!/usr/bin/env bash
# Shows the terminal styles of docs/design/system.md in this terminal. Everything
# goes to stdout so a redirect shows exactly what the rules give.
set -euo pipefail

# The first of LC_ALL, LC_CTYPE and LANG that is set names the character set.
locale_name=${LC_ALL:-${LC_CTYPE:-${LANG:-}}}
case ${locale_name,,} in
*utf-8* | *utf8*) utf8=1 ;;
*) utf8=0 ;;
esac

has_color() {
	local fd=$1
	if [ -n "${NO_COLOR:-}" ]; then return 1; fi
	if [ "${TERM:-}" = dumb ]; then return 1; fi
	[ -t "$fd" ]
}

has_truecolor() {
	[ "${COLORTERM:-}" = truecolor ] || [ "${COLORTERM:-}" = 24bit ]
}

# colors_of sets reset, bold, dim, red, yellow, cyan, ridge_green and ridge_blue
# for the stream, each empty when that stream has no color.
colors_of() {
	local fd=$1 reset='' bold='' dim='' red='' yellow='' cyan='' green='' blue=''
	if has_color "$fd"; then
		reset=$'\e[0m'
		bold=$'\e[1m'
		dim=$'\e[2m'
		red=$'\e[31m'
		yellow=$'\e[33m'
		cyan=$'\e[36m'
		if has_truecolor; then
			green=$'\e[38;2;111;154;60m'
			blue=$'\e[38;2;79;131;184m'
		else
			green=$'\e[32m'
			blue=$'\e[36m'
		fi
	fi
	RESET=$reset BOLD=$bold DIM=$dim RED=$red YELLOW=$yellow CYAN=$cyan
	RIDGE_GREEN=$green RIDGE_BLUE=$blue
}

colors_of 1

caption() {
	printf '\n%s-- %s%s\n' "$DIM" "$1" "$RESET"
}

# The banner is the only place the palette's own colors appear: 24-bit when the
# terminal says it can, the ANSI colors otherwise.
banner() {
	local line
	while IFS= read -r line; do
		printf '%s%s%s\n' "$RIDGE_GREEN" "$line" "$RESET"
	done <<'RIDGE'
        /\                     /\
       /  \        /\         /  \
      /    \      /  \       /    \
     /      \____/    \_____/      \
    /_______________________________\
RIDGE
	printf '             ( %s%s%ssibilla%s%s )\n' "$RIDGE_BLUE" "$BOLD" "$RIDGE_BLUE" "$RESET" "$RESET"
}

# Both sets are always shown, because the point of the table is the pair. The
# rows below it use the set the locale asks for.
symbols() {
	local bullet='-' live='*' ok='+' warn='!' bad='x'
	if [ "$utf8" = 1 ]; then
		bullet='•' live='●' ok='✔' warn='⚠' bad='✖'
	fi
	printf '%s%-8s %-6s %s%s\n' "$BOLD" 'state' 'ASCII' 'UTF-8' "$RESET"
	printf '%-8s %-6s %s\n' 'success' '+' '✔'
	printf '%-8s %-6s %s\n' 'failure' 'x' '✖'
	printf '%-8s %-6s %s\n' 'warning' '!' '⚠'
	printf '%-8s %-6s %s\n' 'live' '*' '●'
	printf '%-8s %-6s %s\n' 'bullet' '-' '•'
	printf '\n'
	printf '%s%s%s %sproject notes created%s\n' "$CYAN" "$ok" "$RESET" "$DIM" "$RESET"
	printf '%s%s%s %sthe last deploy failed, run sibilla deploy again%s\n' "$RED" "$bad" "$RESET" "$DIM" "$RESET"
	printf '%s%s%s %snotes is building%s\n' "$YELLOW" "$warn" "$RESET" "$DIM" "$RESET"
	printf '%s%s%s %snotes is live%s\n' "$CYAN" "$live" "$RESET" "$DIM" "$RESET"
	printf '%s%s%s %skxwqnbrmtzvphlgdacfe%s\n' "$DIM" "$bullet" "$RESET" "$DIM" "$RESET"
}

table() {
	printf '%s%s%s\n' "$BOLD" 'NAME   REF                   STATUS  URL' "$RESET"
	printf 'notes  kxwqnbrmtzvphlgdacfe  %sready%s   https://kxwqnbrmtzvphlgdacfe.sibilla.example\n' "$CYAN" "$RESET"
	printf 'notes  pmvbcrkztlqshdawgxfe  %sbuild%s   https://pmvbcrkztlqshdawgxfe.sibilla.example\n' "$YELLOW" "$RESET"
}

# An error is two lines: what failed, then what to do next.
failure() {
	printf '%serror:%s %s\n' "$RED" "$RESET" 'the project notes is not ready yet, its first deploy is still running'
	printf '       %srun sibilla projects to watch it, or wait a minute and try again%s\n' "$DIM" "$RESET"
}

# The spinner is a small ridge moving sideways, on one line, only on a terminal
# that is not dumb. Otherwise each step prints one line when it starts and one
# when it ends. NO_COLOR keeps the spinner, without color.
spinner() {
	local utf8_frames=('▂▄▁▁▁▁' '▁▂▄▁▁▁' '▁▁▂▄▁▁' '▁▁▁▂▄▁' '▁▁▁▁▂▄' '▄▁▁▁▁▂')
	local frames=()
	local message='deploying notes'
	if [ "$utf8" = 1 ]; then
		frames=("${utf8_frames[@]}")
	else
		mapfile -t frames <<'ASCII'
_/\___
__/\__
___/\_
____/\
\____/
/\____
ASCII
	fi
	if [ ! -t 1 ] || [ "${TERM:-}" = dumb ]; then
		printf '%s\n' "$message"
		printf '%s done\n' "$message"
		return
	fi
	local frame
	for _ in {1..17}; do
		for frame in "${frames[@]}"; do
			printf '\r%s%s%s %s' "$RIDGE_GREEN" "$frame" "$RESET" "$message"
			sleep 0.02
		done
	done
	printf '\r%s%s%s %s done\n' "$RIDGE_GREEN" "${frames[0]}" "$RESET" "$message"
}

caption 'the banner: sibilla login, and sibilla with no arguments'
banner

caption 'the symbols, both sets, then the set this locale asks for'
symbols

caption 'a table: no box drawing, two spaces between columns, a bold header'
table

caption 'an error: what failed, then what to do next'
failure

caption 'a step: the spinner on a terminal, two plain lines otherwise'
spinner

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

# colors_of sets reset, bold, dim, red, green, yellow, cyan, ridge_green and
# ridge_blue for the stream, each empty when that stream has no color.
colors_of() {
	local fd=$1 reset='' bold='' dim='' red='' green='' yellow='' cyan=''
	local ridge_green='' ridge_blue=''
	if has_color "$fd"; then
		reset=$'\e[0m'
		bold=$'\e[1m'
		dim=$'\e[2m'
		red=$'\e[31m'
		green=$'\e[32m'
		yellow=$'\e[33m'
		cyan=$'\e[36m'
		if has_truecolor; then
			ridge_green=$'\e[38;2;99;144;54m'
			ridge_blue=$'\e[38;2;74;127;181m'
		else
			ridge_green=$'\e[32m'
			ridge_blue=$'\e[36m'
		fi
	fi
	RESET=$reset BOLD=$bold DIM=$dim RED=$red GREEN=$green YELLOW=$yellow CYAN=$cyan
	RIDGE_GREEN=$ridge_green RIDGE_BLUE=$ridge_blue
}

colors_of 1

caption() {
	printf '\n%s-- %s%s\n' "$DIM" "$1" "$RESET"
}

# Monte Sibilla's ridge: one summit, a lower shoulder, the cave's arch at the
# foot. The base is the pasture. Only ever drawn on a terminal, because it is a
# picture and a log wants lines of text.
banner() {
	printf '%s        /\\%s\n' "$RIDGE_BLUE" "$RESET"
	printf '%s       /  \\  /\\%s\n' "$RIDGE_BLUE" "$RESET"
	printf '%s      /    \\/  \\_%s      %ssibilla%s\n' "$RIDGE_BLUE" "$RESET" "$BOLD$RIDGE_BLUE" "$RESET"
	printf '%s   __/   _       \\__%s\n' "$RIDGE_BLUE" "$RESET"
	printf '%s  /_____/ \\_________\\%s\n' "$RIDGE_GREEN" "$RESET"
}

# Both sets are always shown, because the point of the table is the pair. The
# rows below it use the set the locale asks for.
symbols() {
	local bullet='-' live='*' ok='+' warn='!' bad='x'
	if [ "$utf8" = 1 ]; then
		bullet='•' live='●' ok='✓' warn='!' bad='✗'
	fi
	printf '%s%-10s %-6s %s%s\n' "$BOLD" 'state' 'ASCII' 'UTF-8' "$RESET"
	printf '%-10s %-6s %s\n' 'success' '+' '✓'
	printf '%-10s %-6s %s\n' 'failure' 'x' '✗'
	printf '%-10s %-6s %s\n' 'warning' '!' '!'
	printf '%-10s %-6s %s\n' 'live' '*' '●'
	printf '%-10s %-6s %s\n' 'bullet' '-' '•'
	printf '\n'
	printf '%s%s%s %sproject notes created%s\n' "$GREEN" "$ok" "$RESET" "$DIM" "$RESET"
	printf '%s%s%s %sthe last deploy failed, run sibilla deploy again%s\n' "$RED" "$bad" "$RESET" "$DIM" "$RESET"
	printf '%s%s%s %sthe free space on the server is down to 6%%%s\n' "$YELLOW" "$warn" "$RESET" "$DIM" "$RESET"
	printf '%s%s%s %snotes (deploy 4) is live at https://kxwqnbrmtzvphlgdacfe.site.sibilla.example%s\n' "$GREEN" "$live" "$RESET" "$DIM" "$RESET"
	printf '%s%s%s %skxwqnbrmtzvphlgdacfe%s\n' "$DIM" "$bullet" "$RESET" "$DIM" "$RESET"
}

# In progress is information, not a warning: a project coming up or upgrading is
# doing what it should.
table() {
	printf '%s%s%s\n' "$BOLD" 'NAME   REF                   STATUS     URL' "$RESET"
	printf 'notes  kxwqnbrmtzvphlgdacfe  %shealthy%s    https://kxwqnbrmtzvphlgdacfe.sibilla.example\n' "$GREEN" "$RESET"
	printf 'tasks  pmvbcrkztlqshdawgxfe  %scoming up%s  https://pmvbcrkztlqshdawgxfe.sibilla.example\n' "$CYAN" "$RESET"
	printf 'atlas  rtbqwnkzmvlsxhdaepfc  %supgrading%s  https://rtbqwnkzmvlsxhdaepfc.sibilla.example\n' "$CYAN" "$RESET"
}

# An error is two lines: what failed, then what to do next.
failure() {
	printf '%serror:%s %s\n' "$RED" "$RESET" 'the project tasks (pmvbcrkztlqshdawgxfe) is not ready yet'
	printf '       %srun sibilla projects to watch it, or wait a minute and try again%s\n' "$DIM" "$RESET"
}

# The spinner is a small ridge moving sideways, one line, 0.1 s a frame for two
# seconds. Otherwise each step prints one line when it starts and one when it
# ends. NO_COLOR keeps the spinner, without color.
spinner() {
	local utf8_frames=('▂▅▂▁▁▁' '▁▂▅▂▁▁' '▁▁▂▅▂▁' '▁▁▁▂▅▂' '▂▁▁▁▂▅' '▅▂▁▁▁▂')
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
		printf 'notes (deploy 4) is live at https://kxwqnbrmtzvphlgdacfe.site.sibilla.example\n'
		return
	fi
	# 0.1 s a frame, 20 frames: two seconds in all.
	local i
	for i in {1..20}; do
		printf '\r%s%s%s %s' "$RIDGE_GREEN" "${frames[i % ${#frames[@]}]}" "$RESET" "$message"
		sleep 0.1
	done
	printf '\r\e[K%s%s%s notes (deploy 4) is live at https://kxwqnbrmtzvphlgdacfe.site.sibilla.example\n' "$GREEN" "${frames[0]}" "$RESET"
}

caption 'the banner: sibilla login prints it on stderr, sibilla with no arguments on stdout'
if [ -t 1 ] && [ "${TERM:-}" != dumb ]; then
	banner
else
	printf '%s\n' 'not printed here: this stream is not a terminal, and a picture is for a person'
fi

caption 'the symbols, both sets, then the set this locale asks for'
symbols

caption 'a table: no box drawing, two spaces between columns, a bold header'
table

caption 'an error: what failed, then what to do next'
failure

caption 'a step: the spinner on a terminal, two plain lines otherwise'
spinner

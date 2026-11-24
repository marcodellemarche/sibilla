package main

import (
	"fmt"
	"net/url"
	"strings"

	platformconfig "sibilla/internal/config"
)

// consoleURLPattern is what SIBILLA_CONSOLE_URL has to be, for the message a
// refused one prints.
const consoleURLPattern = "https://console.<domain>[:port]"

// consoleLabel is the label the console's host starts with.
const consoleLabel = "console."

// parseConsoleURL reads SIBILLA_CONSOLE_URL: the host has to be the platform's
// own with console in front of it, and the rest is the platform address, which
// internal/config parses with the rules the CLI applies.
func parseConsoleURL(raw string) (platformconfig.Address, error) {
	trimmed := strings.TrimSpace(raw)
	refuse := func(why string) (platformconfig.Address, error) {
		return platformconfig.Address{}, fmt.Errorf(
			"SIBILLA_CONSOLE_URL is %q, and %s: it is the console's public URL, %s", raw, why, consoleURLPattern)
	}
	if trimmed == "" {
		return refuse("it is empty")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Hostname() == "" {
		return refuse("that is not a URL with a host")
	}
	host := parsed.Hostname()
	if !strings.HasPrefix(strings.ToLower(host), consoleLabel) || len(host) == len(consoleLabel) {
		return refuse("its host is not console.<domain>")
	}

	// The platform is the same address without the console label, and the rest
	// of what was typed (the scheme, a path, a query, a port) is left for
	// ParseAddress to accept or refuse.
	at := strings.Index(strings.ToLower(trimmed), strings.ToLower(host))
	if at < 0 {
		return refuse("that is not a URL with a host")
	}
	platform := trimmed[:at] + trimmed[at+len(consoleLabel):]
	address, err := platformconfig.ParseAddress(platform)
	if err != nil {
		return refuse(err.Error())
	}
	return address, nil
}

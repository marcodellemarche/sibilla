package main

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// platformAddress is the platform a console belongs to, derived from its own
// public URL: SIBILLA_CONSOLE_URL is https://console.<domain>[:port], and every
// other host of that platform is a subdomain of <domain>.
type platformAddress struct {
	host string
	port string
}

// consoleURLPattern is what SIBILLA_CONSOLE_URL has to be, for the message a
// refused one prints.
const consoleURLPattern = "https://console.<domain>[:port]"

// parsePlatformAddress applies the rules: https only, because a session cookie
// and a token travel in clear over http, a host whose first label is console,
// and no path, query, credentials or fragment.
func parsePlatformAddress(raw string) (platformAddress, error) {
	trimmed := strings.TrimSpace(raw)
	refuse := func(why string) (platformAddress, error) {
		return platformAddress{}, fmt.Errorf(
			"SIBILLA_CONSOLE_URL is %q, and %s: it is the console's public URL, %s", raw, why, consoleURLPattern)
	}
	if trimmed == "" {
		return refuse("it is empty")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return refuse("that is not a URL")
	}
	if parsed.Scheme != "https" {
		return refuse("only https is served")
	}
	if parsed.User != nil {
		return refuse("it carries credentials")
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return refuse("it carries a path")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return refuse("it carries a query or a fragment")
	}
	host := strings.ToLower(parsed.Hostname())
	port := parsed.Port()
	if host == "" {
		return refuse("it names no host")
	}
	if port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return refuse("its port is not a port")
		}
	}
	if !strings.HasPrefix(host, "console.") || len(host) == len("console.") {
		return refuse("its host is not console.<domain>")
	}
	return platformAddress{host: strings.TrimPrefix(host, "console."), port: port}, nil
}

// projectURL is where one project answers: <ref>.<domain>, the same host the CLI
// and the platform API print.
func (p platformAddress) projectURL(ref string) string {
	return "https://" + withPort(ref+"."+p.host, p.port)
}

// address is the platform as a person types it at `sibilla login`.
func (p platformAddress) address() string {
	return "https://" + withPort(p.host, p.port)
}

func withPort(host, port string) string {
	if port == "" {
		return host
	}
	return host + ":" + port
}

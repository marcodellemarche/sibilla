package config

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// Address is the platform a person typed: https://<domain>[:port]. Everything
// else on the platform is derived from it, because a platform lives under one
// domain and one port.
type Address struct {
	scheme string
	host   string
	port   string
}

// ParseAddress applies the rules: a bare domain gets https, http is refused
// because the token would travel in clear, so is a path, a query, credentials or
// an empty host; a trailing slash is dropped and the host is lowercased.
func ParseAddress(raw string) (Address, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return Address{}, errors.New("the platform address is empty")
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "https://" + trimmed
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return Address{}, fmt.Errorf("%q is not a valid address: %w", raw, err)
	}
	if parsed.Scheme != "https" {
		return Address{}, fmt.Errorf("%q is %s: a token travels in clear over http, so the address is https", raw, parsed.Scheme)
	}
	if parsed.Hostname() == "" {
		return Address{}, fmt.Errorf("%q names no host", raw)
	}
	if parsed.User != nil {
		return Address{}, fmt.Errorf("%q carries credentials: the address is the platform's own, without a user or a password", raw)
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return Address{}, fmt.Errorf("%q carries the path %q: the address is the platform itself, for example https://sibilla.example.com", raw, parsed.Path)
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return Address{}, fmt.Errorf("%q carries a query or a fragment: the address is the platform itself", raw)
	}
	return Address{scheme: "https", host: strings.ToLower(parsed.Hostname()), port: parsed.Port()}, nil
}

// Host is the domain without the port.
func (a Address) Host() string { return a.host }

// Port is the port the platform answers on, empty when it answers on 443.
func (a Address) Port() string { return a.port }

// String is the address as a person writes it.
func (a Address) String() string {
	if a.port == "" {
		return a.scheme + "://" + a.host
	}
	return a.scheme + "://" + a.host + ":" + a.port
}

// API is where the platform's API answers.
func (a Address) API() string { return a.subdomain("api") }

// Console is where the console answers, and the access-token page a refused
// token points at.
func (a Address) Console() string { return a.subdomain("console") }

// AccessTokens is the console's page where a person makes an access token.
func (a Address) AccessTokens() string { return a.Console() + "/access-tokens" }

// Project is where one project answers.
func (a Address) Project(ref string) string { return a.subdomain(ref) }

func (a Address) subdomain(name string) string {
	host := name + "." + a.host
	if a.port != "" {
		host += ":" + a.port
	}
	return a.scheme + "://" + host
}

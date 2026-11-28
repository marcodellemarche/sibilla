package config

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// AddressError is a refused address: what is wrong with it, then what to type
// instead, which is how every error of this CLI reads.
type AddressError struct {
	Message string
	Hint    string
}

func (e *AddressError) Error() string { return e.Message }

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
// an empty host; a trailing slash is dropped and the host is lowercased. The
// host has to be a DNS name, because the API, the console and every project are
// subdomains of it.
func ParseAddress(raw string) (Address, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return Address{}, &AddressError{
			Message: "the platform address is empty",
			Hint:    "type it, for example https://sibilla.example.com",
		}
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "https://" + trimmed
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return Address{}, &AddressError{
			Message: fmt.Sprintf("%q is not a valid address", raw),
			Hint:    "type the platform's own, for example https://sibilla.example.com",
		}
	}
	if parsed.Scheme != "https" {
		return Address{}, &AddressError{
			Message: fmt.Sprintf("%q is %s, and a token travels in clear over http", raw, parsed.Scheme),
			Hint:    "type the https address, for example https://" + parsed.Host,
		}
	}
	if parsed.Hostname() == "" {
		return Address{}, &AddressError{
			Message: fmt.Sprintf("%q names no host", raw),
			Hint:    "type the platform's own, for example https://sibilla.example.com",
		}
	}
	if parsed.User != nil {
		return Address{}, &AddressError{
			Message: "the platform address carries credentials",
			Hint:    "type the platform's own address, without a user or a password",
		}
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return Address{}, &AddressError{
			Message: fmt.Sprintf("%q carries the path %q", raw, parsed.Path),
			Hint:    "type the platform itself, for example https://" + parsed.Hostname(),
		}
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return Address{}, &AddressError{
			Message: fmt.Sprintf("%q carries a query or a fragment", raw),
			Hint:    "type the platform itself, for example https://" + parsed.Hostname(),
		}
	}

	host := strings.ToLower(parsed.Hostname())
	if err := checkHost(host); err != nil {
		return Address{}, &AddressError{
			Message: fmt.Sprintf("%q is not a platform address: %s", raw, err.Message),
			Hint:    err.Hint,
		}
	}
	port := parsed.Port()
	if port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return Address{}, &AddressError{
				Message: fmt.Sprintf("%q names the port %q", raw, port),
				Hint:    "type a port between 1 and 65535, or none for 443",
			}
		}
	}
	return Address{scheme: "https", host: host, port: port}, nil
}

// checkHost accepts a DNS name only. An IP address has no subdomains, and a name
// that is not one would end up in the profile file the official CLI reads.
func checkHost(host string) *AddressError {
	const example = "type the domain, for example sibilla.example.com"
	if net.ParseIP(host) != nil {
		return &AddressError{
			Message: "it is an IP address",
			Hint:    "the API, the console and every project are subdomains of the platform's domain, so " + example,
		}
	}
	if len(host) > 253 {
		return &AddressError{
			Message: "it is longer than the 253 characters a domain name has",
			Hint:    example,
		}
	}
	for _, label := range strings.Split(host, ".") {
		switch {
		case label == "":
			return &AddressError{
				Message: fmt.Sprintf("%q has an empty label", host),
				Hint:    example,
			}
		case len(label) > 63:
			return &AddressError{
				Message: fmt.Sprintf("%q has a label longer than the 63 characters a domain name allows", host),
				Hint:    example,
			}
		case label[0] == '-' || label[len(label)-1] == '-':
			return &AddressError{
				Message: fmt.Sprintf("%q has a label that starts or ends with a hyphen", host),
				Hint:    example,
			}
		}
		for _, r := range label {
			if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' {
				continue
			}
			return &AddressError{
				Message: fmt.Sprintf("%q holds %q, and a domain name is letters, digits and hyphens only", host, r),
				Hint:    example,
			}
		}
	}
	return nil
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

// APIHost is the host the platform's API answers on, which is what an error
// names.
func (a Address) APIHost() string { return hostWithPort("api."+a.host, a.port) }

// API is where the platform's API answers.
func (a Address) API() string { return a.scheme + "://" + a.APIHost() }

// Console is where the console answers, and the access-token page a refused
// token points at.
func (a Address) Console() string { return a.subdomain("console") }

// AccessTokens is the console's page where a person makes an access token.
func (a Address) AccessTokens() string { return a.Console() + "/access-tokens" }

// Project is where one project answers.
func (a Address) Project(ref string) string { return a.subdomain(ref) }

// Site is where one project's site answers.
func (a Address) Site(ref string) string { return a.subdomain(ref + ".site") }

func (a Address) subdomain(name string) string {
	return a.scheme + "://" + hostWithPort(name+"."+a.host, a.port)
}

func hostWithPort(host, port string) string {
	if port == "" {
		return host
	}
	return host + ":" + port
}

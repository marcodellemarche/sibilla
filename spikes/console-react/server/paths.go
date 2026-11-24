package main

import (
	"net/http"
	"regexp"
	"strings"
)

// route is one API path the browser may reach through the proxy, and the
// methods it takes there. A pattern is anchored, so a trailing variable segment
// never lets a longer path through.
type route struct {
	pattern *regexp.Regexp
	methods []string
}

func routeOf(pattern string, methods ...string) route {
	return route{pattern: regexp.MustCompile(`^` + pattern + `$`), methods: methods}
}

// allowedRoutes is the allow list, one entry per call a page of the spike makes.
var allowedRoutes = []route{
	// The shell and the projects it lists.
	routeOf(`/v1/profile`, http.MethodGet),
	routeOf(`/v1/organizations`, http.MethodGet),
	routeOf(`/v1/organizations/[^/]+`, http.MethodGet),
	routeOf(`/v1/projects`, http.MethodGet),
	routeOf(`/v1/projects/[^/]+`, http.MethodGet),
	routeOf(`/v1/projects/[^/]+/api-keys`, http.MethodGet),
	// Settings: Platform Kit's secrets section and the sign-in addresses.
	routeOf(`/v1/projects/[^/]+/secrets`, http.MethodGet, http.MethodPost, http.MethodDelete),
	routeOf(`/v1/projects/[^/]+/config/auth`, http.MethodGet, http.MethodPatch),
	// Database and Users: the SQL route both Platform Kit sections query through.
	routeOf(`/v1/projects/[^/]+/database/query`, http.MethodPost),
	// The Studio hand-off.
	routeOf(`/platform/projects/[^/]+/studio-ticket`, http.MethodPost),
	// Sign-in, sign-out and the person's own access tokens.
	routeOf(`/platform/sign-in`, http.MethodPost),
	routeOf(`/platform/sign-out`, http.MethodPost),
	routeOf(`/platform/access-tokens`, http.MethodGet, http.MethodPost),
	routeOf(`/platform/access-tokens/[^/]+`, http.MethodDelete),
}

// forwardable answers whether a path and method may be forwarded, and says why
// not when they may not.
func forwardable(method, path string) (bool, string) {
	if reason := suspiciousPath(path); reason != "" {
		return false, reason
	}
	for _, entry := range allowedRoutes {
		if !entry.pattern.MatchString(path) {
			continue
		}
		for _, allowed := range entry.methods {
			if allowed == method {
				return true, ""
			}
		}
		return false, "this path does not take " + method
	}
	return false, "this path is not on the allow list"
}

// suspiciousPath finds the shapes a forwarded path must never have: a dot
// segment, an encoded separator or dot, a control character, an empty segment.
func suspiciousPath(path string) string {
	if path == "" || path[0] != '/' {
		return "the path does not start at the root"
	}
	lower := strings.ToLower(path)
	for _, marker := range []string{"%2f", "%5c", "%2e", "%00", "%25"} {
		if strings.Contains(lower, marker) {
			return "the path carries an encoded separator or dot"
		}
	}
	if strings.Contains(path, "\\") {
		return "the path carries a backslash"
	}
	if strings.Contains(path, "//") {
		return "the path carries an empty segment"
	}
	for _, segment := range strings.Split(path, "/") {
		if segment == "." || segment == ".." {
			return "the path climbs out of itself"
		}
		for _, r := range segment {
			if r < 0x20 || r == 0x7f {
				return "the path carries a control character"
			}
		}
	}
	return ""
}

package main

import (
	"fmt"
	"strings"
)

// upstreamFor turns a TLS server name into the address of the project's
// Postgres, or says why the name has no route. The route is computed from the
// name alone: the router keeps no table and asks no API.
func upstreamFor(serverName, domain string) (string, error) {
	name := normalizeHostName(serverName)
	suffix := "." + normalizeHostName(domain)
	rest, ok := strings.CutSuffix(name, suffix)
	if !ok || !strings.HasPrefix(rest, "db.") {
		return "", fmt.Errorf("no route for this server name: want db.<ref>.%s", domain)
	}
	ref := strings.TrimPrefix(rest, "db.")
	if !validRef(ref) {
		return "", fmt.Errorf("no route for this server name: %q is not a project ref", ref)
	}
	// The operator names the project's Postgres Service <project>-postgres and
	// the project chart names the project after the release, which is the ref.
	return fmt.Sprintf("%s-supabase-project-postgres.%s.svc.cluster.local:5432", ref, ref), nil
}

// refLength is the length of a project ref. internal/engine owns the rule, but
// importing it would pull the Kubernetes client and the Helm SDK in for one
// string check, so the rule is repeated here and a test keeps the two equal.
const refLength = 20

func validRef(ref string) bool {
	if len(ref) != refLength {
		return false
	}
	for _, r := range ref {
		if r < 'a' || r > 'z' {
			return false
		}
	}
	return true
}

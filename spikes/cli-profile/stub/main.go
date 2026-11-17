// Command stub is a throwaway stand-in for the Management API, used by
// spikes/cli-profile/verify.sh to see whether the official CLI can be pointed
// at a host that is not supabase.com.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
)

const (
	orgID   = "a1b2c3d4-0000-4000-8000-000000000001"
	orgSlug = "sibilla"
	orgName = "Sibilla"

	serviceKey = "stub-service-role-key"
	anonKey    = "stub-anon-key"
)

type project struct {
	Ref  string
	Name string
}

var projects = []project{
	{Ref: "sibillafirstprojecta", Name: "first"},
	{Ref: "sibillasecondproject", Name: "second"},
	// Deliberately unrouted in verify-routing.sh: db push must fail cleanly.
	{Ref: "sibillathirdprojecta", Name: "third"},
}

func projectResponse(p project) map[string]any {
	return map[string]any{
		"id":                p.Ref,
		"ref":               p.Ref,
		"organization_id":   orgID,
		"organization_slug": orgSlug,
		"name":              p.Name,
		"region":            "stub-region",
		"created_at":        "2026-01-01T00:00:00Z",
		"status":            "ACTIVE_HEALTHY",
		"database": map[string]any{
			"host":            "db." + p.Ref + ".sibilla.localhost",
			"version":         "17.4.1.075",
			"postgres_engine": "17",
			"release_channel": "ga",
		},
	}
}

func apiKeysResponse() []map[string]any {
	return []map[string]any{
		{"name": "anon", "api_key": anonKey, "type": "legacy"},
		{"name": "service_role", "api_key": serviceKey, "type": "legacy"},
	}
}

func storageConfigResponse() map[string]any {
	enabled := func(on bool) map[string]any { return map[string]any{"enabled": on} }
	return map[string]any{
		"fileSizeLimit": 52428800,
		"features": map[string]any{
			"imageTransformation": enabled(false),
			"s3Protocol":          enabled(false),
			"purgeCache":          enabled(false),
			"icebergCatalog": map[string]any{
				"enabled": false, "maxNamespaces": 0, "maxTables": 0, "maxCatalogs": 0,
			},
			"vectorBuckets": map[string]any{
				"enabled": false, "maxBuckets": 0, "maxIndexes": 0,
			},
		},
		"capabilities": map[string]any{
			"list_v2": false, "iceberg_catalog": false, "object_versioning": false,
		},
		"external":         map[string]any{"upstreamTarget": "main"},
		"migrationVersion": nil,
	}
}

func poolerConfigResponse(p project) []map[string]any {
	conn := fmt.Sprintf("postgresql://postgres.%s:password@pooler.sibilla.localhost:6543/postgres", p.Ref)
	return []map[string]any{{
		"identifier":          "stub",
		"database_type":       "PRIMARY",
		"is_using_scram_auth": false,
		"db_user":             "postgres",
		"db_host":             "db." + p.Ref + ".sibilla.localhost",
		"db_port":             5432,
		"db_name":             "postgres",
		"connection_string":   conn,
		"connectionString":    conn,
		"default_pool_size":   15,
		"max_client_conn":     200,
		"pool_mode":           "transaction",
	}}
}

// loginRoleResponse matches V1CreateLoginRoleResponse in the api.supabase.com
// v1-json spec: role, password and ttl_seconds are all required. The role must
// exist in the Postgres container; verify-db.sh creates it with this password.
func loginRoleResponse() map[string]any {
	return map[string]any{
		"role":        "cli_login_sibilla",
		"password":    "cli-login-password",
		"ttl_seconds": 3600,
	}
}

// trimProjectPath strips the "/v1/projects/" prefix and returns the ref and
// the rest of the path.
func trimProjectPath(path string) (string, bool) {
	const prefix = "/v1/projects/"
	if !strings.HasPrefix(path, prefix) {
		return "", false
	}
	return strings.TrimPrefix(path, prefix), true
}

type server struct {
	token string
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if body == nil {
		return
	}
	if err := json.NewEncoder(w).Encode(body); err != nil {
		log.Printf("encode: %v", err)
	}
}

func findProject(ref string) (project, bool) {
	for _, p := range projects {
		if p.Ref == ref {
			return p, true
		}
	}
	return project{}, false
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	handled := s.route(rec, r, path)
	if !handled {
		writeJSON(rec, http.StatusNotFound, map[string]any{"message": "not found"})
		log.Printf("UNHANDLED %s %s%s %d", r.Method, path, querySuffix(r), http.StatusNotFound)
		return
	}
	log.Printf("%s %s%s %d", r.Method, path, querySuffix(r), rec.status)
}

func querySuffix(r *http.Request) string {
	if r.URL.RawQuery == "" {
		return ""
	}
	return "?" + r.URL.RawQuery
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

func (s *server) route(w http.ResponseWriter, r *http.Request, path string) bool {
	if r.Header.Get("Authorization") != "Bearer "+s.token {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"message": "Unauthorized"})
		return true
	}

	if r.Method == http.MethodPost {
		const loginRole = "/cli/login-role"
		if rest, ok := trimProjectPath(path); ok && strings.HasSuffix(rest, loginRole) {
			ref := strings.TrimSuffix(rest, loginRole)
			if _, found := findProject(ref); found {
				writeJSON(w, http.StatusCreated, loginRoleResponse())
			} else {
				writeJSON(w, http.StatusNotFound, map[string]any{"message": "project not found"})
			}
			return true
		}
		return false
	}
	if r.Method != http.MethodGet {
		return false
	}

	switch {
	case path == "/v1/organizations":
		writeJSON(w, http.StatusOK, []map[string]any{{"id": orgID, "slug": orgSlug, "name": orgName}})
		return true

	case path == "/v1/projects":
		out := make([]map[string]any, 0, len(projects))
		for _, p := range projects {
			out = append(out, projectResponse(p))
		}
		writeJSON(w, http.StatusOK, out)
		return true
	}

	const prefix = "/v1/projects/"
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	rest := strings.TrimPrefix(path, prefix)
	parts := strings.Split(rest, "/")
	ref := parts[0]
	p, ok := findProject(ref)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "project not found"})
		return true
	}

	switch strings.Join(parts[1:], "/") {
	case "":
		writeJSON(w, http.StatusOK, projectResponse(p))
		return true
	case "api-keys":
		writeJSON(w, http.StatusOK, apiKeysResponse())
		return true
	case "config/storage":
		writeJSON(w, http.StatusOK, storageConfigResponse())
		return true
	case "config/database/pooler":
		writeJSON(w, http.StatusOK, poolerConfigResponse(p))
		return true
	}
	return false
}

func main() {
	addr := flag.String("addr", "127.0.0.1:18321", "listen address")
	token := flag.String("token", "", "expected access token")
	flag.Parse()

	if *token == "" {
		fmt.Fprintln(os.Stderr, "stub: -token is required")
		os.Exit(2)
	}

	// Bind before announcing, so verify.sh only reads the line once the port is usable.
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "stub: %v\n", err)
		os.Exit(1)
	}
	// Request log lines go to stdout; the readiness line below goes to stderr.
	log.SetOutput(os.Stdout)
	srv := &http.Server{Handler: &server{token: *token}}
	fmt.Fprintf(os.Stderr, "listening on http://%s\n", ln.Addr())
	if err := srv.Serve(ln); err != nil {
		fmt.Fprintf(os.Stderr, "stub: %v\n", err)
		os.Exit(1)
	}
}

// Command stub is a throwaway stand-in for the Management API, used by
// spikes/cli-profile/verify.sh to see whether the official CLI can be pointed
// at a host that is not supabase.com.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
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
	// secrets are in memory, per project: name -> sha256 digest. The list
	// response serves the digest, the way the hosted platform does.
	secrets map[string]string
	// functions is in memory too, keyed by slug, and nil until the first
	// deploy. The uploaded bytes live here as well, for `functions deploy`'s
	// up-to-date check.
	functions map[string]*functionRecord
}

var projects = []*project{
	{Ref: "sibillafirstprojecta", Name: "first", secrets: map[string]string{}},
	{Ref: "sibillasecondproject", Name: "second", secrets: map[string]string{}},
	// Deliberately unrouted in verify-routing.sh: db push must fail cleanly.
	{Ref: "sibillathirdprojecta", Name: "third", secrets: map[string]string{}},
	// The project verify-functions.sh deploys to.
	{Ref: "sibillafunctionsproj", Name: "functions", secrets: map[string]string{}},
}

var projectsMu sync.Mutex

// stubbedTypes is what GET /v1/projects/{ref}/types/typescript serves and
// what `gen types typescript --linked` prints when it does not introspect the
// database itself.
const stubbedTypes = `// stubbed sibilla types
export type Json = string | number | boolean | null | { [key: string]: Json | undefined }
export type Database = {
  public: {
    Tables: {
      spike_part4_stub: {
        Row: { id: number }
        Insert: { id: number }
        Update: { id?: number }
        Relationships: []
      }
    }
    Views: { [_ in never]: never }
    Functions: { [_ in never]: never }
    Enums: { [_ in never]: never }
    CompositeTypes: { [_ in never]: never }
  }
}
`

// Tenant versions served on https://<ref>.<project_host>, from the pinned
// self-hosted stack self-hosted/v0.8.4.
const (
	postgrestVersion = "v14.18"
	gotrueVersion    = "v2.197.0"
	storageVersion   = "v1.89.12"
)

func projectResponse(p *project) map[string]any {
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

func poolerConfigResponse(p *project) []map[string]any {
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
func trimProjectPath(path string) (ref string, rest string, ok bool) {
	const prefix = "/v1/projects/"
	if !strings.HasPrefix(path, prefix) {
		return "", "", false
	}
	if i := strings.Index(path[len(prefix):], "/"); i >= 0 {
		return path[len(prefix) : len(prefix)+i], path[len(prefix)+i+1:], true
	}
	return path[len(prefix):], "", true
}

type server struct {
	token   string
	uploads *uploadStore
}

// nowUnix is the millisecond timestamp the function responses carry.
func nowUnix() int64 {
	return time.Now().UnixMilli()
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

func findProject(ref string) (*project, bool) {
	for _, p := range projects {
		if p.Ref == ref {
			return p, true
		}
	}
	return nil, false
}

// digest is what secrets list reports: the platform never returns the value.
func digest(value string) string {
	h := sha256.Sum256([]byte(value))
	return "sha256:" + hex.EncodeToString(h[:])
}

func (s *server) handleSecretsCreate(w http.ResponseWriter, r *http.Request, p *project) {
	var body []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"message": err.Error()})
		return
	}
	projectsMu.Lock()
	defer projectsMu.Unlock()
	for _, secret := range body {
		p.secrets[secret.Name] = digest(secret.Value)
	}
	writeJSON(w, http.StatusCreated, nil)
}

func (s *server) handleSecretsList(w http.ResponseWriter, p *project) {
	projectsMu.Lock()
	defer projectsMu.Unlock()
	out := make([]map[string]any, 0, len(p.secrets))
	// Sorted, so the log and the output are comparable between runs.
	names := make([]string, 0, len(p.secrets))
	for name := range p.secrets {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		out = append(out, map[string]any{
			"name":       name,
			"value":      p.secrets[name],
			"updated_at": "2026-01-01T00:00:00Z",
		})
	}
	writeJSON(w, http.StatusOK, out)
}

// tenantHandler answers the three probes `link` sends to
// https://<ref>.<project_host>: the key check is ours, the bodies are the
// pinned upstream versions.
func tenantHandler(w http.ResponseWriter, r *http.Request) {
	key := r.Header.Get("apikey")
	if key == "" {
		key = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	}
	if key != serviceKey {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"message": "Invalid API key"})
		return
	}
	switch r.URL.Path {
	case "/rest/v1/":
		// The PostgREST OpenAPI document: the CLI reads info.version.
		writeJSON(w, http.StatusOK, map[string]any{
			"openapi": "3.0.0",
			"info":    map[string]any{"title": "stub", "version": postgrestVersion},
		})
	case "/auth/v1/health":
		writeJSON(w, http.StatusOK, map[string]any{
			"name":    "GoTrue",
			"version": gotrueVersion,
			"status":  "passing",
		})
	case "/storage/v1/version":
		// Plain text: the CLI takes the whole body as the version tag.
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, storageVersion)
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "not found"})
		log.Printf("UNHANDLED %s %s %d (tenant)", r.Method, r.URL.Path, http.StatusNotFound)
		return
	}
	log.Printf("%s %s %d (tenant)", r.Method, r.URL.Path, http.StatusOK)
}

func (s *server) route(w http.ResponseWriter, r *http.Request, path string, isTenant bool) bool {
	if isTenant {
		tenantHandler(w, r)
		return true
	}
	if r.Header.Get("Authorization") != "Bearer "+s.token {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"message": "Unauthorized"})
		return true
	}

	if r.Method == http.MethodPost {
		ref, rest, ok := trimProjectPath(path)
		if !ok {
			return false
		}
		p, found := findProject(ref)
		switch rest {
		case "cli/login-role":
			if found {
				writeJSON(w, http.StatusCreated, loginRoleResponse())
			} else {
				writeJSON(w, http.StatusNotFound, map[string]any{"message": "project not found"})
			}
			return true
		case "secrets":
			if found {
				s.handleSecretsCreate(w, r, p)
			} else {
				writeJSON(w, http.StatusNotFound, map[string]any{"message": "project not found"})
			}
			return true
		case "functions":
			if found {
				s.handleFunctionCreate(w, r, p)
			} else {
				writeJSON(w, http.StatusNotFound, map[string]any{"message": "project not found"})
			}
			return true
		case "functions/deploy":
			if found {
				s.handleFunctionDeployAPI(w, r, p)
			} else {
				writeJSON(w, http.StatusNotFound, map[string]any{"message": "project not found"})
			}
			return true
		}
		return false
	}

	if r.Method == http.MethodPut {
		ref, rest, ok := trimProjectPath(path)
		if !ok || rest != "functions" {
			return false
		}
		if p, found := findProject(ref); found {
			s.handleFunctionsBulkUpdate(w, r, p)
		} else {
			writeJSON(w, http.StatusNotFound, map[string]any{"message": "project not found"})
		}
		return true
	}

	if r.Method == http.MethodPatch {
		ref, rest, ok := trimProjectPath(path)
		if !ok {
			return false
		}
		const prefix = "functions/"
		if !strings.HasPrefix(rest, prefix) {
			return false
		}
		slug := strings.TrimPrefix(rest, prefix)
		if p, found := findProject(ref); found {
			s.handleFunctionUpdate(w, r, p, slug)
		} else {
			writeJSON(w, http.StatusNotFound, map[string]any{"message": "project not found"})
		}
		return true
	}

	if r.Method == http.MethodDelete {
		ref, rest, ok := trimProjectPath(path)
		if !ok {
			return false
		}
		if rest == "secrets" {
			if _, found := findProject(ref); found {
				writeJSON(w, http.StatusOK, nil)
			} else {
				writeJSON(w, http.StatusNotFound, map[string]any{"message": "project not found"})
			}
			return true
		}
		if slug, isFunction := strings.CutPrefix(rest, "functions/"); isFunction {
			if p, found := findProject(ref); found {
				s.handleFunctionDelete(w, p, slug)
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

	ref, rest, ok := trimProjectPath(path)
	if !ok {
		return false
	}
	p, found := findProject(ref)
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "project not found"})
		return true
	}

	switch rest {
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
	case "secrets":
		s.handleSecretsList(w, p)
		return true
	case "types/typescript":
		// The v1-json spec wraps the body in a TypescriptResponse_Output object;
		// the CLI decodes it and prints the `types` field.
		writeJSON(w, http.StatusOK, map[string]any{"types": stubbedTypes})
		return true
	case "functions":
		s.handleFunctionsList(w, p)
		return true
	}
	if slug, isFunction := strings.CutPrefix(rest, "functions/"); isFunction {
		s.handleFunctionGet(w, p, slug)
		return true
	}
	return false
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

func newHandler(token string, isTenant bool, uploads *uploadStore) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		handler := &server{token: token, uploads: uploads}
		if !handler.route(rec, r, path, isTenant) {
			writeJSON(rec, http.StatusNotFound, map[string]any{"message": "not found"})
			log.Printf("UNHANDLED %s %s%s %d", r.Method, path, querySuffix(r), http.StatusNotFound)
			return
		}
		if !isTenant {
			log.Printf("%s %s%s %d", r.Method, path, querySuffix(r), rec.status)
		}
	})
}

func main() {
	addr := flag.String("addr", "127.0.0.1:18321", "listen address")
	token := flag.String("token", "", "expected access token")
	tenant := flag.Bool("tenant", false, "tenant mode: serve the /rest, /auth, /storage probes")
	uploadsDir := flag.String("uploads", "", "directory to write every functions upload to (management mode)")
	cert := flag.String("cert", "", "certificate PEM to serve TLS with (tenant mode)")
	key := flag.String("key", "", "private key PEM to serve TLS with (tenant mode)")
	flag.Parse()

	if *token == "" {
		fmt.Fprintln(os.Stderr, "stub: -token is required")
		os.Exit(2)
	}

	var uploads *uploadStore
	if *uploadsDir != "" {
		if err := os.MkdirAll(*uploadsDir, 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "stub: %v\n", err)
			os.Exit(1)
		}
		uploads = newUploadStore(*uploadsDir)
	}

	handler := newHandler(*token, *tenant, uploads)
	mode := "http"
	var ln net.Listener
	var err error
	if *tenant && *cert != "" {
		mode = "https"
		ln, err = listenTLS(*addr, *cert, *key)
	} else {
		ln, err = net.Listen("tcp", *addr)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "stub: %v\n", err)
		os.Exit(1)
	}
	// Request log lines go to stdout; the readiness line below goes to stderr.
	log.SetOutput(os.Stdout)
	srv := &http.Server{Handler: handler}
	fmt.Fprintf(os.Stderr, "listening on %s://%s (%s)\n", mode, ln.Addr(), listenerMode(*tenant))
	if err := srv.Serve(ln); err != nil {
		fmt.Fprintf(os.Stderr, "stub: %v\n", err)
		os.Exit(1)
	}
}

func listenerMode(tenant bool) string {
	if tenant {
		return "tenant"
	}
	return "management"
}

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"sibilla/internal/engine"
	"sibilla/internal/store"
)

// seededSQL opens the API with one healthy project and one query answer set:
// one row, two columns, the way the SQL routes answer.
func seededSQL(t *testing.T) (http.Handler, *store.Store, *fakeEngine, string, string, string) {
	t.Helper()
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "sql@example.com", "sqlorg")
	project := healthyProject(t, handler, s, token, org.Slug)
	fake.mu.Lock()
	fake.queryRows[project.Ref] = fakeRow{
		columns: []string{"id", "name"},
		values:  [][]any{{int64(1), "higher"}},
	}
	fake.mu.Unlock()
	return handler, s, fake, token, org.Slug, project.Ref
}

func TestDatabaseQuery(t *testing.T) {
	handler, s, fake, token, _, ref := seededSQL(t)
	path := "/v1/projects/" + ref + "/database/query"

	t.Run("answers the upstream shape: an array of row objects", func(t *testing.T) {
		rec := do(t, handler, http.MethodPost, path, token, `{"query":"select 1","read_only":false}`)
		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201: %s", rec.Code, rec.Body.String())
		}
		got := decodeJSON[[]map[string]any](t, rec)
		if len(got) != 1 || got[0]["name"] != "higher" {
			t.Fatalf("answer = %+v, want one row with name higher", got)
		}
	})

	t.Run("runs in a read-only transaction when the caller asks", func(t *testing.T) {
		if rec := do(t, handler, http.MethodPost, path, token, `{"query":"select 1","read_only":true}`); rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201: %s", rec.Code, rec.Body.String())
		}
		fake.mu.Lock()
		defer fake.mu.Unlock()
		if len(fake.queryReadOnly) == 0 || !fake.queryReadOnly[len(fake.queryReadOnly)-1] {
			t.Fatalf("the engine was not asked for a read-only transaction: %v", fake.queryReadOnly)
		}
	})

	t.Run("a project of another organization is 404", func(t *testing.T) {
		_, otherToken, otherOrg := userWithOrg(t, s, "other@example.com", "otherorg")
		other := healthyProject(t, handler, s, otherToken, otherOrg.Slug)
		rec := do(t, handler, http.MethodPost, "/v1/projects/"+other.Ref+"/database/query", token, `{"query":"select 1"}`)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("a refused token is 401", func(t *testing.T) {
		rec := do(t, handler, http.MethodPost, path, "sbp_"+"wrong-token", `{"query":"select 1"}`)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})

	t.Run("an empty query is 400", func(t *testing.T) {
		if rec := do(t, handler, http.MethodPost, path, token, `{"query":"  "}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("parameters are bound, not spliced into the text", func(t *testing.T) {
		body := `{"query":"select * from t where a = $1","read_only":false,"parameters":[42]}`
		if rec := do(t, handler, http.MethodPost, path, token, body); rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201: %s", rec.Code, rec.Body.String())
		}
		fake.mu.Lock()
		defer fake.mu.Unlock()
		last := fake.queryCalls[len(fake.queryCalls)-1]
		if strings.Contains(last, "42") {
			t.Fatalf("the parameter reached the query text: %q", last)
		}
	})

	t.Run("the audit row says SQL ran and carries no SQL text", func(t *testing.T) {
		events, err := s.AuditEventsForOrganization(t.Context(), mustOrgUUID(t, s, ref))
		if err != nil {
			t.Fatalf("read the audit log: %v", err)
		}
		var found bool
		for _, event := range events {
			if event.Action != "database.query" {
				continue
			}
			found = true
			for key, value := range event.Details {
				encoded, err := json.Marshal(value)
				if err != nil {
					t.Fatalf("encode one detail: %v", err)
				}
				if strings.Contains(strings.ToLower(key+" "+string(encoded)), "select") {
					t.Fatalf("the audit row carries SQL: %s = %s", key, encoded)
				}
			}
		}
		if !found {
			t.Fatalf("no database.query audit row for %s: %+v", ref, events)
		}
	})
}

func TestDatabaseQueryReadOnlyRefusal(t *testing.T) {
	handler, _, fake, token, _, ref := seededSQL(t)
	fake.mu.Lock()
	fake.queryError = engine.ErrReadOnly
	fake.mu.Unlock()
	path := "/v1/projects/" + ref + "/database/query"

	// The read-only transaction is the server's own refusal, answered with the
	// message the tools surface to the model.
	rec := do(t, handler, http.MethodPost, path, token, `{"query":"insert into t values (1)","read_only":true}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() == "" || !strings.Contains(rec.Body.String(), "read-only") {
		t.Fatalf("the answer does not say read-only: %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "insert into t") {
		t.Fatalf("the answer carries the SQL text: %s", rec.Body.String())
	}
}

func TestDatabaseQueryLimitsSayWhichOne(t *testing.T) {
	handler, _, fake, token, _, ref := seededSQL(t)
	path := "/v1/projects/" + ref + "/database/query"

	for _, c := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("engine: wrapped: %w", engine.ErrTooManyRows), "rows, add a limit"},
		{fmt.Errorf("engine: run the query: %w", context.DeadlineExceeded), "the statement ran over"},
	} {
		fake.mu.Lock()
		fake.queryError = c.err
		fake.mu.Unlock()
		rec := do(t, handler, http.MethodPost, path, token, `{"query":"select 1"}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), c.want) {
			t.Fatalf("the answer does not say %q: %s", c.want, rec.Body.String())
		}
	}
}

func TestDatabaseMigrations(t *testing.T) {
	handler, s, fake, token, _, ref := seededSQL(t)
	path := "/v1/projects/" + ref + "/database/migrations"

	t.Run("GET lists the history in the upstream shape", func(t *testing.T) {
		fake.mu.Lock()
		fake.migrations = []engine.Migration{{Version: "20260101000000", Name: "notes"}}
		fake.mu.Unlock()
		rec := do(t, handler, http.MethodGet, path, token, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		got := decodeJSON[[]migrationResponse](t, rec)
		if len(got) != 1 || got[0].Version != "20260101000000" || got[0].Name != "notes" {
			t.Fatalf("answer = %+v, want the notes migration", got)
		}
	})

	t.Run("POST applies and records it, in one call", func(t *testing.T) {
		body := `{"name":"mcp_test","query":"create table mcp_t ()"}`
		rec := do(t, handler, http.MethodPost, path, token, body)
		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201: %s", rec.Code, rec.Body.String())
		}
		got := decodeJSON[migrationResponse](t, rec)
		if got.Version == "" || got.Name != "mcp_test" {
			t.Fatalf("answer = %+v, want a version and the name", got)
		}
		fake.mu.Lock()
		defer fake.mu.Unlock()
		if len(fake.applyCalls) != 1 || fake.applyCalls[0].query != "create table mcp_t ()" {
			t.Fatalf("the engine got %+v", fake.applyCalls)
		}
	})

	t.Run("the audit row carries no SQL text and no name", func(t *testing.T) {
		events, err := s.AuditEventsForOrganization(t.Context(), mustOrgUUID(t, s, ref))
		if err != nil {
			t.Fatalf("read the audit log: %v", err)
		}
		for _, event := range events {
			if event.Action != "database.migration_applied" {
				continue
			}
			if len(event.Details) == 0 {
				t.Fatalf("the audit row has no details at all: %+v", event)
			}
			encoded, err := json.Marshal(event.Details)
			if err != nil {
				t.Fatalf("encode the details: %v", err)
			}
			if strings.Contains(string(encoded), "mcp_test") || strings.Contains(string(encoded), "create table") {
				t.Fatalf("the audit row carries the migration: %s", encoded)
			}
		}
	})

	t.Run("a project of another organization is 404 on both verbs", func(t *testing.T) {
		_, otherToken, otherOrg := userWithOrg(t, s, "other2@example.com", "otherorg2")
		other := healthyProject(t, handler, s, otherToken, otherOrg.Slug)
		otherPath := "/v1/projects/" + other.Ref + "/database/migrations"
		if rec := do(t, handler, http.MethodGet, otherPath, token, ""); rec.Code != http.StatusNotFound {
			t.Fatalf("GET status = %d, want 404", rec.Code)
		}
		if rec := do(t, handler, http.MethodPost, otherPath, token, `{"name":"x","query":"select 1"}`); rec.Code != http.StatusNotFound {
			t.Fatalf("POST status = %d, want 404", rec.Code)
		}
	})
}

func TestLegacyAPIKeys(t *testing.T) {
	handler, s, _, token, org, _ := newProjectAPIEntities(t)
	project := healthyProject(t, handler, s, token, org.Slug)
	path := "/v1/projects/" + project.Ref + "/api-keys/legacy"

	t.Run("answers enabled, the constant truth", func(t *testing.T) {
		rec := do(t, handler, http.MethodGet, path, token, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		got := decodeJSON[legacyAPIKeysResponse](t, rec)
		if !got.Enabled {
			t.Fatalf("enabled = false, want true")
		}
	})

	t.Run("a project of another organization is 404", func(t *testing.T) {
		_, otherToken, _ := userWithOrg(t, s, "other3@example.com", "otherorg3")
		if rec := do(t, handler, http.MethodGet, path, otherToken, ""); rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
}

func TestFunctionBodyRoute(t *testing.T) {
	handler, s, _, token, org, _ := newProjectAPIEntities(t)
	project := healthyProject(t, handler, s, token, org.Slug)
	slug, _ := seedFunction(t, s, project.Ref)
	path := "/v1/projects/" + project.Ref + "/functions/" + slug + "/body"

	t.Run("answers the sources as multipart parts", func(t *testing.T) {
		rec := do(t, handler, http.MethodGet, path, token, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		contentType := rec.Header().Get("Content-Type")
		mediaType, params, err := mime.ParseMediaType(contentType)
		if err != nil || mediaType != "multipart/form-data" {
			t.Fatalf("content type = %q, want multipart/form-data", contentType)
		}
		files := parseMultipart(t, rec.Body, params["boundary"])
		if len(files) != 2 {
			t.Fatalf("got %d files, want 2: %v", len(files), files)
		}
		if files["_shared/greeting.ts"] != "export const greeting = 'hello'\n" {
			t.Fatalf("the shared part is wrong: %q", files["_shared/greeting.ts"])
		}
		if !strings.Contains(files["bodytest/index.ts"], "Deno.serve") {
			t.Fatalf("the entrypoint is not the stored one: %q", files["bodytest/index.ts"])
		}
	})

	t.Run("a project of another organization is 404", func(t *testing.T) {
		_, otherToken, otherOrg := userWithOrg(t, s, "other4@example.com", "otherorg4")
		other := healthyProject(t, handler, s, otherToken, otherOrg.Slug)
		otherPath := "/v1/projects/" + other.Ref + "/functions/" + slug + "/body"
		if rec := do(t, handler, http.MethodGet, otherPath, token, ""); rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("an unknown slug is 404", func(t *testing.T) {
		rec := do(t, handler, http.MethodGet, "/v1/projects/"+project.Ref+"/functions/unknown/body", token, "")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
}

func TestOrganizationBySlug(t *testing.T) {
	handler, s, _, token, org, _ := newProjectAPIEntities(t)

	t.Run("answers the organization the token's user is a member of", func(t *testing.T) {
		rec := do(t, handler, http.MethodGet, "/v1/organizations/"+org.Slug, token, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		got := decodeJSON[organizationDetail](t, rec)
		if got.Name != org.Name || got.Slug != org.Slug {
			t.Fatalf("answer = %+v, want %q / %q", got, org.Name, org.Slug)
		}
		if len(got.AllowedReleaseChannels) == 0 {
			t.Fatalf("allowed_release_channels is empty, the tools parse the field")
		}
	})

	t.Run("the uuid works too", func(t *testing.T) {
		rec := do(t, handler, http.MethodGet, "/v1/organizations/"+org.ID.String(), token, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("a member of no such organization gets 404", func(t *testing.T) {
		_, otherToken, _ := userWithOrg(t, s, "other5@example.com", "otherorg5")
		rec := do(t, handler, http.MethodGet, "/v1/organizations/"+org.Slug, otherToken, "")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("an unknown slug is 404", func(t *testing.T) {
		if rec := do(t, handler, http.MethodGet, "/v1/organizations/nope", token, ""); rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
}

func TestProfile(t *testing.T) {
	handler, s, _, token, _, user := newProjectAPIEntitiesWithUser(t)

	t.Run("answers the caller without leaking another user", func(t *testing.T) {
		rec := do(t, handler, http.MethodGet, "/v1/profile", token, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		got := decodeJSON[profileResponse](t, rec)
		if got.GotrueID != user.ID.String() {
			t.Fatalf("answer = %+v, want the token's own user %s", got, user.ID)
		}
		if got.PrimaryEmail != user.Email || got.Username != user.Email {
			t.Fatalf("answer = %+v, want the caller's address %s in both fields", got, user.Email)
		}
		_, otherToken, _ := userWithOrg(t, s, "other6@example.com", "otherorg6")
		other := decodeJSON[profileResponse](t, do(t, handler, http.MethodGet, "/v1/profile", otherToken, ""))
		if other.GotrueID == user.ID.String() {
			t.Fatalf("both tokens got the same profile id %s", other.GotrueID)
		}
	})

	t.Run("a refused token is 401", func(t *testing.T) {
		if rec := do(t, handler, http.MethodGet, "/v1/profile", "sbp_wrong-token", ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
}

// mustOrgUUID reads the organization a project belongs to, for the audit checks.
func mustOrgUUID(t *testing.T, s *store.Store, ref string) uuid.UUID {
	t.Helper()
	project, err := s.ProjectByRef(t.Context(), ref)
	if err != nil {
		t.Fatalf("read project %s: %v", ref, err)
	}
	return project.OrganizationID
}

// newProjectAPIEntities is newProjectAPI with the token and the organization
// handed back, for the tests that need both.
func newProjectAPIEntities(t *testing.T) (http.Handler, *store.Store, *fakeEngine, string, store.Organization, store.Project) {
	t.Helper()
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "routes@example.com", "routesorg")
	return handler, s, fake, token, org, store.Project{}
}

// newProjectAPIEntitiesWithUser is newProjectAPIEntities with the user too.
func newProjectAPIEntitiesWithUser(t *testing.T) (http.Handler, *store.Store, *fakeEngine, string, store.Organization, store.User) {
	t.Helper()
	handler, s, fake := newProjectAPI(t)
	user, token, org := userWithOrg(t, s, "profile@example.com", "profileorg")
	return handler, s, fake, token, org, user
}

// seedFunction stores one function with sources and returns its slug.
func seedFunction(t *testing.T, s *store.Store, ref string) (string, *store.Store) {
	t.Helper()
	slug := "bodytest"
	_, err := s.DeployFunctionSources(t.Context(), store.SystemActor, ref, store.FunctionSources{
		Slug:           slug,
		Name:           slug,
		EntrypointPath: "supabase/functions/bodytest/index.ts",
		Files: map[string][]byte{
			"supabase/functions/bodytest/index.ts":   []byte("import { greeting } from '../_shared/greeting.ts'\nDeno.serve(() => new Response(greeting()))\n"),
			"supabase/functions/_shared/greeting.ts": []byte("export const greeting = 'hello'\n"),
		},
	})
	if err != nil {
		t.Fatalf("store the function: %v", err)
	}
	return slug, s
}

// parseMultipart reads the file parts of a multipart body, keyed by the
// filename the Content-Disposition header carries. Go's Part.FileName strips
// the directory part, and the consumers the route serves keep it.
func parseMultipart(t *testing.T, body *bytes.Buffer, boundary string) map[string]string {
	t.Helper()
	reader := multipart.NewReader(bufio.NewReader(body), boundary)
	files := map[string]string{}
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("read a part: %v", err)
		}
		content, err := io.ReadAll(part)
		if err != nil {
			t.Fatalf("read the part body: %v", err)
		}
		files[filenameOf(part.Header.Get("Content-Disposition"))] = string(content)
		part.Close()
	}
	return files
}

// filenameOf reads the filename parameter of a Content-Disposition value.
func filenameOf(disposition string) string {
	for _, part := range strings.Split(disposition, ";") {
		part = strings.TrimSpace(part)
		name, value, found := strings.Cut(part, "=")
		if !found || strings.TrimSpace(name) != "filename" {
			continue
		}
		return strings.Trim(strings.TrimSpace(value), `"`)
	}
	return ""
}

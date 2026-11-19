package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"sibilla/internal/store"
)

// healthyProject creates a project through the routes and moves it to healthy,
// which is what the database and secret routes need.
func healthyProject(t *testing.T, handler http.Handler, s *store.Store, token, slug string) projectResponse {
	t.Helper()
	created := createProject(t, handler, token, slug, "database")
	if _, err := s.SetProjectStatus(context.Background(), store.SystemActor, created.Ref, store.ProjectHealthy); err != nil {
		t.Fatalf("move %s to healthy: %v", created.Ref, err)
	}
	return created
}

func sha256Digest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func TestLoginRole(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	project := healthyProject(t, handler, s, token, org.Slug)
	path := "/v1/projects/" + project.Ref + "/cli/login-role"

	t.Run("a mint answers 201 with the role, the password and the ttl", func(t *testing.T) {
		rec := do(t, handler, http.MethodPost, path, token, `{"read_only":false}`)
		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201: %s", rec.Code, rec.Body.String())
		}
		got := decodeJSON[loginRoleResponse](t, rec)
		if got.Role != fake.loginRole.Role || got.Password != fake.loginRole.Password {
			t.Fatalf("answer = %+v, want the engine's %+v", got, fake.loginRole)
		}
		if got.TTLSeconds != int64(loginRoleTTL.Seconds()) {
			t.Errorf("ttl_seconds = %d, want %d", got.TTLSeconds, int64(loginRoleTTL.Seconds()))
		}
	})

	t.Run("the read_only flag reaches the engine", func(t *testing.T) {
		fake.mu.Lock()
		fake.loginRoleReadOnly = nil
		fake.mu.Unlock()
		if rec := do(t, handler, http.MethodPost, path, token, `{"read_only":true}`); rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201: %s", rec.Code, rec.Body.String())
		}
		fake.mu.Lock()
		defer fake.mu.Unlock()
		if len(fake.loginRoleReadOnly) != 1 || !fake.loginRoleReadOnly[0] {
			t.Fatalf("read_only reached the engine as %v, want [true]", fake.loginRoleReadOnly)
		}
	})

	t.Run("a body the CLI does not send is still a mint", func(t *testing.T) {
		if rec := do(t, handler, http.MethodPost, path, token, ""); rec.Code != http.StatusCreated {
			t.Fatalf("an empty body = %d, want 201: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("a body that is not JSON is 400", func(t *testing.T) {
		if rec := do(t, handler, http.MethodPost, path, token, "{"); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("the password never reaches the audit log", func(t *testing.T) {
		events, err := s.AuditEventsForOrganization(context.Background(), org.ID)
		if err != nil {
			t.Fatalf("read the audit log: %v", err)
		}
		var seen bool
		for _, event := range events {
			if event.Action != "login_role.created" {
				continue
			}
			seen = true
			if _, ok := event.Details["password"]; ok {
				t.Errorf("the audit event carries a password: %+v", event.Details)
			}
			if event.Details["role"] != fake.loginRole.Role {
				t.Errorf("the audit event names %v, want %q", event.Details["role"], fake.loginRole.Role)
			}
		}
		if !seen {
			t.Fatal("no login_role.created event in the audit log")
		}
	})

	t.Run("another organization's project is 404", func(t *testing.T) {
		_, otherToken, _ := userWithOrg(t, s, "two@example.com", "two")
		if rec := do(t, handler, http.MethodPost, path, otherToken, `{"read_only":false}`); rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("no token is 401", func(t *testing.T) {
		if rec := do(t, handler, http.MethodPost, path, "", ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})

	t.Run("a project that is not healthy is 409", func(t *testing.T) {
		coming := createProject(t, handler, token, org.Slug, "coming-up")
		rec := do(t, handler, http.MethodPost, "/v1/projects/"+coming.Ref+"/cli/login-role", token, "")
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("a database that does not answer is 503", func(t *testing.T) {
		fake.setLoginRoleError(errEngineUnavailable)
		defer fake.setLoginRoleError(nil)
		rec := do(t, handler, http.MethodPost, path, token, "")
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503: %s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), fake.loginRole.Password) {
			t.Error("the answer carries a password")
		}
	})
}

func TestSecrets(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	project := healthyProject(t, handler, s, token, org.Slug)
	path := "/v1/projects/" + project.Ref + "/secrets"

	t.Run("set answers 201 and the list shows a digest", func(t *testing.T) {
		rec := do(t, handler, http.MethodPost, path, token,
			`[{"name":"FOO","value":"bar"},{"name":"BAZ","value":"qux"}]`)
		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201: %s", rec.Code, rec.Body.String())
		}

		list := decodeJSON[[]secretResponse](t, do(t, handler, http.MethodGet, path, token, ""))
		if len(list) != 2 {
			t.Fatalf("list = %+v, want the two secrets", list)
		}
		if list[0].Name != "BAZ" || list[1].Name != "FOO" {
			t.Errorf("list is not sorted by name: %+v", list)
		}
		for _, secret := range list {
			want := map[string]string{"FOO": "bar", "BAZ": "qux"}[secret.Name]
			if secret.Value != sha256Digest(want) {
				t.Errorf("%s has value %q, want the digest of %q", secret.Name, secret.Value, want)
			}
			if secret.UpdatedAt == "" {
				t.Errorf("%s has no updated_at", secret.Name)
			}
			if strings.Contains(secret.Value, want) {
				t.Errorf("%s leaks its value: %q", secret.Name, secret.Value)
			}
		}
	})

	t.Run("a SUPABASE_ name is 400 and nothing is written", func(t *testing.T) {
		before := len(fake.secretsSet)
		rec := do(t, handler, http.MethodPost, path, token,
			`[{"name":"OK_ONE","value":"1"},{"name":"SUPABASE_URL","value":"x"}]`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
		}
		if len(fake.secretsSet) != before {
			t.Fatalf("the refused request still wrote %v", fake.secretsSet[before:])
		}
	})

	t.Run("a malformed name is 400", func(t *testing.T) {
		for _, name := range []string{"1LEADING", "with space", "with-dash", ""} {
			body, _ := json.Marshal([]map[string]string{{"name": name, "value": "x"}})
			rec := do(t, handler, http.MethodPost, path, token, string(body))
			if rec.Code != http.StatusBadRequest {
				t.Errorf("name %q = %d, want 400: %s", name, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("an empty list is 400", func(t *testing.T) {
		if rec := do(t, handler, http.MethodPost, path, token, `[]`); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("a body that is not a list of secrets is 400", func(t *testing.T) {
		if rec := do(t, handler, http.MethodPost, path, token, `{"name":"A"}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("delete removes the names it is given", func(t *testing.T) {
		rec := do(t, handler, http.MethodDelete, path, token, `["FOO"]`)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		list := decodeJSON[[]secretResponse](t, do(t, handler, http.MethodGet, path, token, ""))
		for _, secret := range list {
			if secret.Name == "FOO" {
				t.Fatalf("FOO is still there: %+v", list)
			}
		}
	})

	t.Run("a delete of a SUPABASE_ name is 400", func(t *testing.T) {
		if rec := do(t, handler, http.MethodDelete, path, token, `["SUPABASE_URL"]`); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("the audit log has the names and never a value", func(t *testing.T) {
		events, err := s.AuditEventsForOrganization(context.Background(), org.ID)
		if err != nil {
			t.Fatalf("read the audit log: %v", err)
		}
		actions := map[string]bool{}
		for _, event := range events {
			if event.Action != "secrets.set" && event.Action != "secrets.deleted" {
				continue
			}
			actions[event.Action] = true
			encoded, err := json.Marshal(event.Details)
			if err != nil {
				t.Fatalf("encode the details: %v", err)
			}
			for _, value := range []string{"bar", "qux"} {
				if strings.Contains(string(encoded), value) {
					t.Errorf("the audit event carries the value %q: %s", value, encoded)
				}
			}
			if _, ok := event.Details["names"]; !ok {
				t.Errorf("the audit event has no names: %+v", event.Details)
			}
		}
		for _, action := range []string{"secrets.set", "secrets.deleted"} {
			if !actions[action] {
				t.Errorf("no %s event in the audit log", action)
			}
		}
	})

	t.Run("a cluster failure is 503", func(t *testing.T) {
		fake.setSecretsError(errEngineUnavailable)
		defer fake.setSecretsError(nil)
		requests := []struct{ method, body string }{
			{http.MethodGet, ""},
			{http.MethodPost, `[{"name":"A","value":"1"}]`},
			{http.MethodDelete, `["A"]`},
		}
		for _, request := range requests {
			rec := do(t, handler, request.method, path, token, request.body)
			if rec.Code != http.StatusServiceUnavailable {
				t.Errorf("%s = %d, want 503: %s", request.method, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("another organization's project is 404", func(t *testing.T) {
		_, otherToken, _ := userWithOrg(t, s, "two@example.com", "two")
		requests := []struct{ method, body string }{
			{http.MethodGet, ""},
			{http.MethodPost, `[{"name":"A","value":"1"}]`},
			{http.MethodDelete, `["A"]`},
		}
		for _, request := range requests {
			rec := do(t, handler, request.method, path, otherToken, request.body)
			if rec.Code != http.StatusNotFound {
				t.Errorf("%s = %d, want 404", request.method, rec.Code)
			}
		}
	})
}

func TestTypes(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	project := healthyProject(t, handler, s, token, org.Slug)
	path := "/v1/projects/" + project.Ref + "/types/typescript"

	t.Run("the answer wraps the types in a JSON field", func(t *testing.T) {
		rec := do(t, handler, http.MethodGet, path, token, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		got := decodeJSON[typesResponse](t, rec)
		if got.Types != fake.types {
			t.Fatalf("types = %q, want %q", got.Types, fake.types)
		}
		if !strings.Contains(rec.Body.String(), `"types":`) {
			t.Fatalf("the body is not the schema's object: %s", rec.Body.String())
		}
	})

	t.Run("included_schemas reaches postgres-meta", func(t *testing.T) {
		fake.mu.Lock()
		fake.typesSchemas = nil
		fake.mu.Unlock()
		if rec := do(t, handler, http.MethodGet, path+"?included_schemas=public,%20storage", token, ""); rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		fake.mu.Lock()
		defer fake.mu.Unlock()
		if len(fake.typesSchemas) != 1 {
			t.Fatalf("the engine was asked %d times, want once", len(fake.typesSchemas))
		}
		if got := fake.typesSchemas[0]; len(got) != 2 || got[0] != "public" || got[1] != "storage" {
			t.Fatalf("schemas = %v, want [public storage]", got)
		}
	})

	t.Run("a meta failure is an error, not an empty 200", func(t *testing.T) {
		fake.setTypesError(errEngineUnavailable)
		defer fake.setTypesError(nil)
		rec := do(t, handler, http.MethodGet, path, token, "")
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502: %s", rec.Code, rec.Body.String())
		}
		if message := decodeJSON[apiError](t, rec).Message; message == "" {
			t.Fatal("the error has no message")
		}
	})

	t.Run("another organization's project is 404", func(t *testing.T) {
		_, otherToken, _ := userWithOrg(t, s, "two@example.com", "two")
		if rec := do(t, handler, http.MethodGet, path, otherToken, ""); rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("no token is 401", func(t *testing.T) {
		if rec := do(t, handler, http.MethodGet, path, "", ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
}

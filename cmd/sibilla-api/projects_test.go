package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"sibilla/internal/engine"
	"sibilla/internal/pgtest"
	"sibilla/internal/store"
)

// newProjectAPI builds the routes over the real store and a fake engine, and
// returns the handler, the store and the fake.
func newProjectAPI(t *testing.T) (http.Handler, *store.Store, *fakeEngine) {
	t.Helper()
	s, err := store.Open(context.Background(), pgtest.New(t))
	if err != nil {
		t.Fatalf("open the store: %v", err)
	}
	t.Cleanup(s.Close)
	fake := newFakeEngine()
	return newAPIHandler(storeBackend{s}, fake, testVersions, testProjectDomain, log.New(io.Discard, "", 0)), s, fake
}

// do runs one request against the handler with a token, or none when the token
// is empty.
func do(t *testing.T, handler http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

// decodeJSON decodes a response body and fails the test with the raw body when
// it is not JSON.
func decodeJSON[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(rec.Body.Bytes(), &value); err != nil {
		t.Fatalf("body %q is not the expected JSON: %v", rec.Body.String(), err)
	}
	return value
}

// createProject posts a project and returns its response.
func createProject(t *testing.T, handler http.Handler, token, slug, name string) projectResponse {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"name": name, "organization_slug": slug})
	rec := do(t, handler, http.MethodPost, "/v1/projects", token, string(body))
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /v1/projects = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	return decodeJSON[projectResponse](t, rec)
}

func TestProjectsCreateAndList(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")

	created := createProject(t, handler, token, org.Slug, "first")
	if created.Ref == "" || len(created.Ref) != 20 {
		t.Fatalf("ref = %q, want 20 letters", created.Ref)
	}
	if created.ID != created.Ref {
		t.Errorf("id = %q, want the ref %q", created.ID, created.Ref)
	}
	if created.OrganizationID != org.ID.String() || created.OrganizationSlug != org.Slug {
		t.Errorf("organization = %q/%q, want %q/%q",
			created.OrganizationID, created.OrganizationSlug, org.ID, org.Slug)
	}
	if created.Status != "COMING_UP" {
		t.Errorf("status = %q, want COMING_UP", created.Status)
	}
	if created.Name != "first" || created.Region == "" {
		t.Errorf("name = %q, region = %q", created.Name, created.Region)
	}
	// V1ProjectResponse has no database block; the CLI reads id as the ref.
	if created.Database != nil {
		t.Errorf("the create response carries a database block: %+v", created.Database)
	}

	list := decodeJSON[[]projectResponse](t, do(t, handler, http.MethodGet, "/v1/projects", token, ""))
	if len(list) != 1 || list[0].Ref != created.Ref {
		t.Fatalf("list = %+v, want the one project %s", list, created.Ref)
	}
	if list[0].Database == nil {
		t.Fatal("the list has no database block, which the schema requires")
	}
	if got, want := list[0].Database.Host, "db."+created.Ref+"."+testProjectDomain; got != want {
		t.Errorf("database host = %q, want %q", got, want)
	}
	if got, want := list[0].Database.Version, testVersions.ProjectPostgresVersion; got != want {
		t.Errorf("database version = %q, want the pinned %q", got, want)
	}
	if got, want := list[0].Database.PostgresEngine, "17"; got != want {
		t.Errorf("postgres engine = %q, want %q", got, want)
	}

	// A second user sees none of it.
	_, otherToken, _ := userWithOrg(t, s, "two@example.com", "two")
	list = decodeJSON[[]projectResponse](t, do(t, handler, http.MethodGet, "/v1/projects", otherToken, ""))
	if len(list) != 0 {
		t.Fatalf("another organization's user sees %+v", list)
	}
}

func TestProjectsCreateRefusesWhatItCannotDo(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")

	t.Run("a db_pass is refused with 400", func(t *testing.T) {
		body, _ := json.Marshal(map[string]string{
			"name": "with-pass", "organization_slug": org.Slug, "db_pass": "chosen-by-the-client",
		})
		rec := do(t, handler, http.MethodPost, "/v1/projects", token, string(body))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
		}
		if message := decodeJSON[apiError](t, rec).Message; !strings.Contains(message, "database password") {
			t.Errorf("message = %q, want it to name the database password", message)
		}
	})

	t.Run("an unknown organization is 404", func(t *testing.T) {
		body, _ := json.Marshal(map[string]string{"name": "x", "organization_slug": "nope"})
		rec := do(t, handler, http.MethodPost, "/v1/projects", token, string(body))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("a user of another organization gets 403", func(t *testing.T) {
		_, otherToken, _ := userWithOrg(t, s, "two@example.com", "two")
		body, _ := json.Marshal(map[string]string{"name": "x", "organization_slug": org.Slug})
		rec := do(t, handler, http.MethodPost, "/v1/projects", otherToken, string(body))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("a body that is not JSON is 400", func(t *testing.T) {
		rec := do(t, handler, http.MethodPost, "/v1/projects", token, "{")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("the organization can also be named by its id", func(t *testing.T) {
		body, _ := json.Marshal(map[string]string{"name": "by-id", "organization_id": org.ID.String()})
		rec := do(t, handler, http.MethodPost, "/v1/projects", token, string(body))
		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201: %s", rec.Code, rec.Body.String())
		}
	})
}

func TestProjectsCreateRefusesOverQuota(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	// userWithOrg gives the organization a quota of 3.
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	for i := 0; i < 3; i++ {
		createProject(t, handler, token, org.Slug, "project")
	}

	body, _ := json.Marshal(map[string]string{"name": "one-too-many", "organization_slug": org.Slug})
	rec := do(t, handler, http.MethodPost, "/v1/projects", token, string(body))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if message := decodeJSON[apiError](t, rec).Message; !strings.Contains(message, "quota") {
		t.Errorf("message = %q, want it to name the quota", message)
	}
}

func TestProjectsGet(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := createProject(t, handler, token, org.Slug, "first")

	rec := do(t, handler, http.MethodGet, "/v1/projects/"+created.Ref, token, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	got := decodeJSON[projectResponse](t, rec)
	if got.Ref != created.Ref || got.Status != "COMING_UP" {
		t.Fatalf("project = %+v", got)
	}
	if got.Database == nil || got.Database.Host == "" {
		t.Fatalf("no database block: %+v", got.Database)
	}

	t.Run("an unknown ref is 404", func(t *testing.T) {
		rec := do(t, handler, http.MethodGet, "/v1/projects/aaaaaaaaaaaaaaaaaaaa", token, "")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("another organization's project is 404, not 403", func(t *testing.T) {
		_, otherToken, _ := userWithOrg(t, s, "two@example.com", "two")
		for _, path := range []string{
			"/v1/projects/" + created.Ref,
			"/v1/projects/" + created.Ref + "/api-keys",
			"/v1/projects/" + created.Ref + "/config/storage",
			"/v1/projects/" + created.Ref + "/config/database/pooler",
		} {
			rec := do(t, handler, http.MethodGet, path, otherToken, "")
			if rec.Code != http.StatusNotFound {
				t.Errorf("GET %s = %d, want 404", path, rec.Code)
			}
		}
		if rec := do(t, handler, http.MethodDelete, "/v1/projects/"+created.Ref, otherToken, ""); rec.Code != http.StatusNotFound {
			t.Errorf("DELETE = %d, want 404", rec.Code)
		}
	})

	t.Run("no token is 401", func(t *testing.T) {
		for _, path := range []string{
			"/v1/projects",
			"/v1/projects/" + created.Ref,
			"/v1/projects/" + created.Ref + "/api-keys",
			"/v1/projects/" + created.Ref + "/config/storage",
			"/v1/projects/" + created.Ref + "/config/database/pooler",
		} {
			rec := do(t, handler, http.MethodGet, path, "", "")
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("GET %s without a token = %d, want 401", path, rec.Code)
			}
		}
		rec := do(t, handler, http.MethodPost, "/v1/projects", "", `{"name":"x","organization_slug":"one"}`)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("POST without a token = %d, want 401", rec.Code)
		}
		rec = do(t, handler, http.MethodDelete, "/v1/projects/"+created.Ref, "", "")
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("DELETE without a token = %d, want 401", rec.Code)
		}
	})
}

func TestProjectStatusMapping(t *testing.T) {
	cases := map[store.ProjectStatus]string{
		store.ProjectCreating:  "COMING_UP",
		store.ProjectHealthy:   "ACTIVE_HEALTHY",
		store.ProjectFailed:    "INIT_FAILED",
		store.ProjectUpgrading: "UPGRADING",
		store.ProjectDeleting:  "GOING_DOWN",
		store.ProjectDeleted:   "REMOVED",
	}
	for status, want := range cases {
		if got := managementStatus(status); got != want {
			t.Errorf("managementStatus(%s) = %q, want %q", status, got, want)
		}
	}
}

func TestProjectDelete(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := createProject(t, handler, token, org.Slug, "first")

	rec := do(t, handler, http.MethodDelete, "/v1/projects/"+created.Ref, token, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	deleted := decodeJSON[deletedProjectResponse](t, rec)
	if deleted.Ref != created.Ref || deleted.Name != "first" {
		t.Fatalf("deleted = %+v", deleted)
	}

	project, err := s.ProjectByRef(context.Background(), created.Ref)
	if err != nil {
		t.Fatalf("read the project: %v", err)
	}
	if project.Status != store.ProjectDeleting {
		t.Fatalf("status = %s, want deleting", project.Status)
	}
	// The route moves the project and nothing else: the reconciler deletes it.
	if len(fake.deletedRefs()) != 0 {
		t.Fatalf("the route deleted the project itself: %v", fake.deletedRefs())
	}

	// A second DELETE is idempotent.
	if rec := do(t, handler, http.MethodDelete, "/v1/projects/"+created.Ref, token, ""); rec.Code != http.StatusOK {
		t.Fatalf("second DELETE = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	// Once the reconciler has marked it deleted, the project is not found.
	if _, err := s.MarkProjectDeleted(context.Background(), store.SystemActor, created.Ref); err != nil {
		t.Fatalf("mark deleted: %v", err)
	}
	if rec := do(t, handler, http.MethodGet, "/v1/projects/"+created.Ref, token, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("GET a deleted project = %d, want 404", rec.Code)
	}
	list := decodeJSON[[]projectResponse](t, do(t, handler, http.MethodGet, "/v1/projects", token, ""))
	if len(list) != 0 {
		t.Fatalf("the list still has a deleted project: %+v", list)
	}
}

func TestProjectAPIKeys(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := createProject(t, handler, token, org.Slug, "first")
	path := "/v1/projects/" + created.Ref + "/api-keys"

	t.Run("a project that is not healthy gets 409", func(t *testing.T) {
		rec := do(t, handler, http.MethodGet, path, token, "")
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409: %s", rec.Code, rec.Body.String())
		}
		if decodeJSON[apiError](t, rec).Message == "" {
			t.Fatal("empty error message")
		}
	})

	if _, err := s.SetProjectStatus(context.Background(), store.SystemActor, created.Ref, store.ProjectHealthy); err != nil {
		t.Fatalf("move to healthy: %v", err)
	}

	t.Run("without reveal the values are null", func(t *testing.T) {
		keys := decodeJSON[[]apiKeyResponse](t, do(t, handler, http.MethodGet, path, token, ""))
		if len(keys) != 4 {
			t.Fatalf("got %d keys, want 4: %+v", len(keys), keys)
		}
		types := map[string]string{}
		for _, key := range keys {
			if key.APIKey != nil {
				t.Errorf("key %q/%q is revealed without reveal=true", key.Name, key.Type)
			}
			types[key.Type+"/"+key.Name] = key.Type
		}
		for _, want := range []string{"legacy/anon", "legacy/service_role", "publishable/default", "secret/default"} {
			if _, ok := types[want]; !ok {
				t.Errorf("no %s key in %+v", want, keys)
			}
		}
	})

	t.Run("reveal=true gives the values", func(t *testing.T) {
		keys := decodeJSON[[]apiKeyResponse](t, do(t, handler, http.MethodGet, path+"?reveal=true", token, ""))
		values := map[string]string{}
		for _, key := range keys {
			if key.APIKey == nil {
				t.Fatalf("key %q/%q is null with reveal=true", key.Name, key.Type)
			}
			values[key.Type+"/"+key.Name] = *key.APIKey
		}
		want := map[string]string{
			"legacy/anon":         fake.keys.AnonKey,
			"legacy/service_role": fake.keys.ServiceKey,
			"publishable/default": fake.keys.PublishableKey,
			"secret/default":      fake.keys.SecretKey,
		}
		for key, value := range want {
			if values[key] != value {
				t.Errorf("%s = %q, want %q", key, values[key], value)
			}
		}
	})

	t.Run("a key read failure is 503", func(t *testing.T) {
		fake.keysError = errEngineUnavailable
		defer func() { fake.keysError = nil }()
		rec := do(t, handler, http.MethodGet, path+"?reveal=true", token, "")
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503: %s", rec.Code, rec.Body.String())
		}
	})
}

func TestProjectConfigRoutes(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := createProject(t, handler, token, org.Slug, "first")

	storage := decodeJSON[map[string]any](t,
		do(t, handler, http.MethodGet, "/v1/projects/"+created.Ref+"/config/storage", token, ""))
	for _, field := range []string{"fileSizeLimit", "features", "capabilities", "external", "migrationVersion"} {
		if _, ok := storage[field]; !ok {
			t.Errorf("the storage config has no %s, which the schema requires: %+v", field, storage)
		}
	}

	pooler := decodeJSON[[]any](t,
		do(t, handler, http.MethodGet, "/v1/projects/"+created.Ref+"/config/database/pooler", token, ""))
	if len(pooler) != 0 {
		t.Errorf("the pooler config = %+v, want an empty list: the stack runs no Supavisor", pooler)
	}
}

func TestReconcilerCreatesAndDeletes(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := createProject(t, handler, token, org.Slug, "first")

	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0), publicURL{Scheme: "http", Domain: testProjectDomain})

	// The engine is not ready yet: the project stays creating.
	r.reconcile(context.Background())
	if project, _ := s.ProjectByRef(context.Background(), created.Ref); project.Status != store.ProjectCreating {
		t.Fatalf("status = %s after a not-ready pass, want creating", project.Status)
	}

	fake.setStatus(created.Ref, engine.Status{State: engine.StateReady, Reason: "ready"})
	r.reconcile(context.Background())
	project, _ := s.ProjectByRef(context.Background(), created.Ref)
	if project.Status != store.ProjectHealthy {
		t.Fatalf("status = %s, want healthy", project.Status)
	}

	// The status change is audited as the system.
	events, err := s.AuditEventsForOrganization(context.Background(), org.ID)
	if err != nil {
		t.Fatalf("read the audit log: %v", err)
	}
	var statusChange *store.AuditEvent
	for i, event := range events {
		if event.Action == "project.status_changed" {
			statusChange = &events[i]
		}
	}
	if statusChange == nil {
		t.Fatalf("no status change in the audit log: %+v", events)
	}
	if statusChange.ActorUserID != nil {
		t.Errorf("the status change is attributed to a user: %v", *statusChange.ActorUserID)
	}
	if statusChange.Details["actor"] != "system" {
		t.Errorf("the status change is not marked as the system: %+v", statusChange.Details)
	}
	if statusChange.Details["to"] != "healthy" {
		t.Errorf("the status change says to=%v, want healthy", statusChange.Details["to"])
	}

	// Delete: the engine removes it and the reconciler marks it deleted.
	if rec := do(t, handler, http.MethodDelete, "/v1/projects/"+created.Ref, token, ""); rec.Code != http.StatusOK {
		t.Fatalf("DELETE = %d: %s", rec.Code, rec.Body.String())
	}
	r.reconcile(context.Background())
	if got := fake.deletedRefs(); len(got) != 1 || got[0] != created.Ref {
		t.Fatalf("the reconciler deleted %v, want %s", got, created.Ref)
	}
	project, _ = s.ProjectByRef(context.Background(), created.Ref)
	if project.Status != store.ProjectDeleted || project.DeletedAt == nil {
		t.Fatalf("status = %s, deleted_at = %v, want deleted", project.Status, project.DeletedAt)
	}

	// Nothing is left for the next pass: no more engine calls.
	creates, deletes := len(fake.createdRefs()), len(fake.deletedRefs())
	r.reconcile(context.Background())
	if got := len(fake.createdRefs()); got != creates {
		t.Errorf("the reconciler created %d more times", got-creates)
	}
	if got := len(fake.deletedRefs()); got != deletes {
		t.Errorf("the reconciler deleted %d more times", got-deletes)
	}
}

func TestReconcilerMovesAFailedInstallToFailed(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := createProject(t, handler, token, org.Slug, "first")
	fake.setCreateError(created.Ref, engine.ErrInstallFailed)

	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0), publicURL{Scheme: "http", Domain: testProjectDomain})
	r.reconcile(context.Background())

	project, _ := s.ProjectByRef(context.Background(), created.Ref)
	if project.Status != store.ProjectFailed {
		t.Fatalf("status = %s, want failed", project.Status)
	}
	events, _ := s.AuditEventsForOrganization(context.Background(), org.ID)
	var reason any
	for _, event := range events {
		if event.Action == "project.status_changed" {
			reason = event.Details["reason"]
		}
	}
	if reason == nil || !strings.Contains(reason.(string), "install failed") {
		t.Fatalf("the audit event has no install failure reason: %v", reason)
	}
}

func TestReconcilerDeadlineMovesAStuckProjectToFailed(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := createProject(t, handler, token, org.Slug, "first")

	// An install that keeps failing with the clock past the deadline.
	fake.setCreateError(created.Ref, errEngineUnavailable)
	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0), publicURL{Scheme: "http", Domain: testProjectDomain})
	r.now = func() time.Time { return time.Now().Add(r.createDeadline + time.Minute) }
	r.reconcile(context.Background())

	project, _ := s.ProjectByRef(context.Background(), created.Ref)
	if project.Status != store.ProjectFailed {
		t.Fatalf("status = %s, want failed after the deadline", project.Status)
	}
	events, _ := s.AuditEventsForOrganization(context.Background(), org.ID)
	var reason any
	for _, event := range events {
		if event.Action == "project.status_changed" {
			reason = event.Details["reason"]
		}
	}
	if reason == nil || !strings.Contains(reason.(string), "not ready after") {
		t.Fatalf("the audit event does not name the deadline: %v", reason)
	}

	// Before the deadline the same project is left alone.
	_, token2, org2 := userWithOrg(t, s, "three@example.com", "three")
	second := createProject(t, handler, token2, org2.Slug, "second")
	fake.setCreateError(second.Ref, errEngineUnavailable)
	r.now = time.Now
	r.reconcile(context.Background())
	if project, _ := s.ProjectByRef(context.Background(), second.Ref); project.Status != store.ProjectCreating {
		t.Fatalf("status = %s before the deadline, want creating", project.Status)
	}
}

func TestReconcilerOneErrorDoesNotBlockAnother(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	broken := createProject(t, handler, token, org.Slug, "broken")
	working := createProject(t, handler, token, org.Slug, "working")

	// The first project fails with an error the reconciler can only log; the
	// second must still become healthy.
	fake.setStatusError(broken.Ref, errEngineUnavailable)
	fake.setStatus(working.Ref, engine.Status{State: engine.StateReady, Reason: "ready"})

	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0), publicURL{Scheme: "http", Domain: testProjectDomain})
	r.reconcile(context.Background())

	if project, _ := s.ProjectByRef(context.Background(), broken.Ref); project.Status != store.ProjectCreating {
		t.Errorf("the broken project moved to %s", project.Status)
	}
	if project, _ := s.ProjectByRef(context.Background(), working.Ref); project.Status != store.ProjectHealthy {
		t.Errorf("the working project is %s, want healthy: one project's error stopped another", project.Status)
	}
}

func TestReconcilerRetriesAFailedDelete(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := createProject(t, handler, token, org.Slug, "first")
	if rec := do(t, handler, http.MethodDelete, "/v1/projects/"+created.Ref, token, ""); rec.Code != http.StatusOK {
		t.Fatalf("DELETE = %d", rec.Code)
	}
	fake.setDeleteError(created.Ref, errEngineUnavailable)

	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0), publicURL{Scheme: "http", Domain: testProjectDomain})
	r.reconcile(context.Background())
	if project, _ := s.ProjectByRef(context.Background(), created.Ref); project.Status != store.ProjectDeleting {
		t.Fatalf("status = %s after a failed delete, want deleting", project.Status)
	}

	fake.setDeleteError(created.Ref, nil)
	r.reconcile(context.Background())
	if project, _ := s.ProjectByRef(context.Background(), created.Ref); project.Status != store.ProjectDeleted {
		t.Fatalf("status = %s after the retry, want deleted", project.Status)
	}
}

func TestReconcilerASlowInstallDoesNotHoldUpAnother(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	slow := createProject(t, handler, token, org.Slug, "slow")
	quick := createProject(t, handler, token, org.Slug, "quick")

	release := fake.blockCreate(slow.Ref)
	defer release()
	fake.setStatus(quick.Ref, engine.Status{State: engine.StateReady, Reason: "ready"})

	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0), publicURL{Scheme: "http", Domain: testProjectDomain})
	r.dispatch(context.Background())

	// The quick project is healthy while the slow install is still running.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		project, err := s.ProjectByRef(context.Background(), quick.Ref)
		if err != nil {
			t.Fatalf("read the project: %v", err)
		}
		if project.Status == store.ProjectHealthy {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	project, _ := s.ProjectByRef(context.Background(), quick.Ref)
	if project.Status != store.ProjectHealthy {
		t.Fatalf("the quick project is %s while another install runs, want healthy", project.Status)
	}
	if project, _ := s.ProjectByRef(context.Background(), slow.Ref); project.Status != store.ProjectCreating {
		t.Errorf("the slow project is %s, want creating", project.Status)
	}

	// A second dispatch does not start the slow install twice.
	r.dispatch(context.Background())
	release()
	r.wg.Wait()
	creates := 0
	for _, ref := range fake.createdRefs() {
		if ref == slow.Ref {
			creates++
		}
	}
	if creates != 1 {
		t.Errorf("the slow project was created %d times, want 1", creates)
	}
}

func TestReconcilerResumesAfterARestart(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := createProject(t, handler, token, org.Slug, "first")

	// The first process starts the install and dies before reading the status.
	first := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0), publicURL{Scheme: "http", Domain: testProjectDomain})
	first.reconcile(context.Background())
	if project, _ := s.ProjectByRef(context.Background(), created.Ref); project.Status != store.ProjectCreating {
		t.Fatalf("status = %s, want creating", project.Status)
	}

	// A fresh process finds the project in the store and finishes the job.
	fake.setStatus(created.Ref, engine.Status{State: engine.StateReady, Reason: "ready"})
	second := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0), publicURL{Scheme: "http", Domain: testProjectDomain})
	second.reconcile(context.Background())
	if project, _ := s.ProjectByRef(context.Background(), created.Ref); project.Status != store.ProjectHealthy {
		t.Fatalf("status = %s after the restart, want healthy", project.Status)
	}
}

func TestReconcilerRunLoopsAndStopsWithTheContext(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := createProject(t, handler, token, org.Slug, "first")
	fake.setStatus(created.Ref, engine.Status{State: engine.StateReady, Reason: "ready"})

	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0), publicURL{Scheme: "http", Domain: testProjectDomain})
	r.interval = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		r.run(ctx)
		close(done)
	}()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if project, err := s.ProjectByRef(context.Background(), created.Ref); err == nil &&
			project.Status == store.ProjectHealthy {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	project, _ := s.ProjectByRef(context.Background(), created.Ref)
	if project.Status != store.ProjectHealthy {
		t.Fatalf("the loop did not move the project to healthy: %s", project.Status)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("run did not return after the context ended")
	}
}

func TestReconcilerRecoversFromAnInstallThatDied(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := createProject(t, handler, token, org.Slug, "first")

	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0), publicURL{Scheme: "http", Domain: testProjectDomain})

	// The previous process was killed mid-install: the release record says an
	// install is still going, and the stack never came up.
	fake.setCreateError(created.Ref, engine.ErrInstallInProgress)
	r.reconcile(context.Background())
	if got := fake.deletedRefs(); len(got) != 1 || got[0] != created.Ref {
		t.Fatalf("the reconciler removed %v, want the half-installed %s", got, created.Ref)
	}
	if project, _ := s.ProjectByRef(context.Background(), created.Ref); project.Status != store.ProjectCreating {
		t.Fatalf("status = %s, want creating: the project is installed again", project.Status)
	}

	// The next pass installs it from scratch and it becomes healthy.
	fake.setCreateError(created.Ref, nil)
	fake.setStatus(created.Ref, engine.Status{State: engine.StateReady, Reason: "ready"})
	r.reconcile(context.Background())
	if project, _ := s.ProjectByRef(context.Background(), created.Ref); project.Status != store.ProjectHealthy {
		t.Fatalf("status = %s after the reinstall, want healthy", project.Status)
	}
}

func TestReconcilerKeepsAProjectThatCameUpUnderADeadInstall(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := createProject(t, handler, token, org.Slug, "first")

	// The release record still says an install is going, but the operator
	// brought the stack up: the project is healthy, not reinstalled.
	fake.setCreateError(created.Ref, engine.ErrInstallInProgress)
	fake.setStatus(created.Ref, engine.Status{State: engine.StateReady, Reason: "ready"})
	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0), publicURL{Scheme: "http", Domain: testProjectDomain})
	r.reconcile(context.Background())

	if project, _ := s.ProjectByRef(context.Background(), created.Ref); project.Status != store.ProjectHealthy {
		t.Fatalf("status = %s, want healthy", project.Status)
	}
	if got := fake.deletedRefs(); len(got) != 0 {
		t.Fatalf("the reconciler removed a healthy project: %v", got)
	}
}

func TestProjectAPIKeyRoutes(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "keys-one@example.com", "keys-one")
	created := createProject(t, handler, token, org.Slug, "first")
	path := "/v1/projects/" + created.Ref + "/api-keys"
	if _, err := s.SetProjectStatus(context.Background(), store.SystemActor, created.Ref, store.ProjectHealthy); err != nil {
		t.Fatalf("move to healthy: %v", err)
	}

	list := decodeJSON[[]apiKeyResponse](t, do(t, handler, http.MethodGet, path+"?reveal=true", token, ""))
	byID := map[string]apiKeyResponse{}
	for _, key := range list {
		byID[key.ID] = key
	}
	publishableID := apiKeyID(created.Ref, "publishable").String()
	secretID := apiKeyID(created.Ref, "secret").String()
	for _, id := range []string{publishableID, secretID, "anon", "service_role"} {
		if _, ok := byID[id]; !ok {
			t.Fatalf("the list has no key with id %s: %+v", id, list)
		}
	}
	// The prefix of the new pair, and the timestamps from the jwt secret.
	if got := byID[publishableID].Prefix; got == nil || *got != "sb_publishable_" {
		t.Errorf("the publishable prefix = %v, want sb_publishable_", byID[publishableID].Prefix)
	}
	if got := byID[secretID].Prefix; got == nil || *got != "sb_secret_" {
		t.Errorf("the secret prefix = %v, want sb_secret_", byID[secretID].Prefix)
	}
	for _, key := range list {
		if key.Prefix != nil && key.Type == "legacy" {
			t.Errorf("the legacy key %s carries a prefix", key.Name)
		}
		if key.InsertedAt == "" || key.UpdatedAt == "" {
			t.Errorf("the key %s/%s has no timestamps: %+v", key.Name, key.Type, key)
		}
	}

	// One key answers by its id, with the same reveal rule and the same
	// value as the list.
	for _, id := range []string{publishableID, secretID} {
		one := decodeJSON[apiKeyResponse](t, do(t, handler, http.MethodGet, path+"/"+id+"?reveal=true", token, ""))
		if one.ID != id || one.Type != byID[id].Type || *one.APIKey != *byID[id].APIKey {
			t.Errorf("GET %s answered %+v, want the list's entry %+v", id, one, byID[id])
		}
		hidden := decodeJSON[apiKeyResponse](t, do(t, handler, http.MethodGet, path+"/"+id, token, ""))
		if hidden.APIKey != nil {
			t.Errorf("GET %s without reveal answered the value", id)
		}
	}

	if rec := do(t, handler, http.MethodGet, path+"/"+uuid.NewString(), token, ""); rec.Code != http.StatusNotFound {
		t.Errorf("an unknown id = %d, want 404", rec.Code)
	}

	// A project of another organization is not visible, and neither is the
	// its keys: both are 404, so a ref leaks nothing.
	_, outsider, _ := userWithOrg(t, s, "keys-two@example.com", "keys-two")
	if rec := do(t, handler, http.MethodGet, path+"/"+publishableID, outsider, ""); rec.Code != http.StatusNotFound {
		t.Errorf("an outsider = %d, want 404", rec.Code)
	}

	// The same 409 rule as the list, on a project that is still coming up:
	// the lifecycle never moves a healthy project back to creating.
	coming := createProject(t, handler, token, org.Slug, "second")
	if rec := do(t, handler, http.MethodGet, "/v1/projects/"+coming.Ref+"/api-keys/"+publishableID, token, ""); rec.Code != http.StatusConflict {
		t.Errorf("a not-healthy project = %d, want 409", rec.Code)
	}
	if _, err := s.SetProjectStatus(context.Background(), store.SystemActor, coming.Ref, store.ProjectFailed); err != nil {
		t.Fatalf("move the coming project to failed: %v", err)
	}
	if rec := do(t, handler, http.MethodGet, "/v1/projects/"+coming.Ref+"/api-keys", token, ""); rec.Code != http.StatusConflict {
		t.Errorf("a failed project = %d, want 409", rec.Code)
	}
	fake.setKeysError(errEngineUnavailable)
	defer fake.setKeysError(nil)
	if rec := do(t, handler, http.MethodGet, path+"/"+publishableID, token, ""); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("a key read failure = %d, want 503", rec.Code)
	}
}

func TestSigningKeyRoutes(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "signing-one@example.com", "signing-one")
	created := createProject(t, handler, token, org.Slug, "first")
	base := "/v1/projects/" + created.Ref + "/config/auth/signing-keys"
	if _, err := s.SetProjectStatus(context.Background(), store.SystemActor, created.Ref, store.ProjectHealthy); err != nil {
		t.Fatalf("move to healthy: %v", err)
	}

	answer := decodeJSON[struct {
		Keys []signingKeyResponse `json:"keys"`
	}](t, do(t, handler, http.MethodGet, base, token, ""))
	if len(answer.Keys) != 2 {
		t.Fatalf("got %d signing keys, want 2: %+v", len(answer.Keys), answer.Keys)
	}
	inUse, previously := answer.Keys[0], answer.Keys[1]
	if inUse.Status != "in_use" || inUse.Algorithm != "ES256" {
		t.Fatalf("the first key is %s/%s, want ES256 in use: %+v", inUse.Algorithm, inUse.Status, inUse)
	}
	if previously.Status != "previously_used" || previously.Algorithm != "HS256" {
		t.Fatalf("the second key is %s/%s, want HS256 previously used: %+v", previously.Algorithm, previously.Status, previously)
	}
	if string(previously.PublicJWK) != "null" {
		t.Errorf("the HS256 key answers a public JWK %s, want none", previously.PublicJWK)
	}
	// The ids are the stable derived ones, and the whole answer is free of
	// private material.
	if inUse.ID != signingKeyID(created.Ref, fake.keys.SigningKeys[0].KeyID).String() {
		t.Errorf("the ES256 id = %s, want the derived one", inUse.ID)
	}
	if previously.ID != signingKeyID(created.Ref, "legacy").String() {
		t.Errorf("the HS256 id = %s, want the derived legacy one", previously.ID)
	}
	for _, key := range answer.Keys {
		body := string(key.PublicJWK)
		if strings.Contains(body, `"k":`) || strings.Contains(body, `"d":`) {
			t.Errorf("the %s key's public JWK leaks a private member: %s", key.Algorithm, body)
		}
		if _, err := uuid.Parse(key.ID); err != nil {
			t.Errorf("the id %s is not a UUID: %v", key.ID, err)
		}
	}

	// The {id} route answers the list's own entries, legacy the HS256 one,
	// and an unknown id 404.
	for _, key := range answer.Keys {
		one := decodeJSON[signingKeyResponse](t, do(t, handler, http.MethodGet, base+"/"+key.ID, token, ""))
		if one.ID != key.ID || one.Status != key.Status {
			t.Errorf("GET %s answered %+v, want the list's %+v", key.ID, one, key)
		}
	}
	legacy := decodeJSON[signingKeyResponse](t, do(t, handler, http.MethodGet, base+"/legacy", token, ""))
	if legacy.ID != previously.ID {
		t.Errorf("legacy answered %s, want the HS256 key %s", legacy.ID, previously.ID)
	}
	if rec := do(t, handler, http.MethodGet, base+"/"+uuid.NewString(), token, ""); rec.Code != http.StatusNotFound {
		t.Errorf("an unknown id = %d, want 404", rec.Code)
	}

	// The outsider sees none of them.
	_, outsider, _ := userWithOrg(t, s, "signing-two@example.com", "signing-two")
	for _, suffix := range []string{"", "/" + inUse.ID, "/legacy"} {
		if rec := do(t, handler, http.MethodGet, base+suffix, outsider, ""); rec.Code != http.StatusNotFound {
			t.Errorf("an outsider on %s = %d, want 404", suffix, rec.Code)
		}
	}

	// Not healthy is 409, on the same still-creating project, and a cluster
	// that does not answer is 503.
	coming := createProject(t, handler, token, org.Slug, "second")
	if rec := do(t, handler, http.MethodGet, base, token, ""); rec.Code != http.StatusOK {
		t.Fatalf("the healthy project's signing keys = %d, want 200", rec.Code)
	}
	if rec := do(t, handler, http.MethodGet, "/v1/projects/"+coming.Ref+"/config/auth/signing-keys", token, ""); rec.Code != http.StatusConflict {
		t.Errorf("a not-healthy project = %d, want 409", rec.Code)
	}
	fake.setKeysError(errEngineUnavailable)
	defer fake.setKeysError(nil)
	if rec := do(t, handler, http.MethodGet, base, token, ""); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("a key read failure = %d, want 503", rec.Code)
	}
}

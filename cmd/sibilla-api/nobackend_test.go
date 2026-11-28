package main

// Projects without a backend (decision 0026): made with "backend": false, left
// alone by the reconciler, refused with one 409 on every route that needs the
// stack, and served like any other on their site.

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"sibilla/internal/store"
)

// createSiteOnlyProject posts a create with no backend and answers the 201.
func createSiteOnlyProject(t *testing.T, handler http.Handler, token, slug, name string) projectResponse {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"name": name, "organization_slug": slug, "backend": false})
	rec := do(t, handler, http.MethodPost, "/v1/projects", token, string(body))
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /v1/projects with no backend = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	return decodeJSON[projectResponse](t, rec)
}

func TestCreateWithoutABackend(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := createSiteOnlyProject(t, handler, token, org.Slug, "site")

	if created.Status != "INACTIVE" || created.Database != nil {
		t.Errorf("created = %+v, want INACTIVE and no database block", created)
	}
	site, ok := fake.syncedSite(created.Ref)
	if !ok || !site.NoBackend {
		t.Errorf("the site Ingress after the create = %+v, %v, want one that takes the API host", site, ok)
	}

	newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0)).reconcile(t.Context())
	if got := fake.createdRefs(); len(got) != 0 {
		t.Errorf("the reconciler installed %v", got)
	}

	rec := do(t, handler, http.MethodGet, "/v1/projects/"+created.Ref, token, "")
	shown := decodeJSON[projectResponse](t, rec)
	if rec.Code != http.StatusOK || shown.Status != "INACTIVE" || shown.Database == nil {
		t.Errorf("GET = %d %+v, want INACTIVE with the database block the schema requires", rec.Code, shown)
	}

	// A project with a backend is today's create, and its Ingress keeps the
	// site host alone.
	withBackend := createProject(t, handler, token, org.Slug, "backend")
	if site, _ := fake.syncedSite(withBackend.Ref); site.NoBackend || withBackend.Status != "COMING_UP" {
		t.Errorf("a default create = %s with site %+v", withBackend.Status, site)
	}
	explicit, _ := json.Marshal(map[string]any{"name": "explicit", "organization_slug": org.Slug, "backend": true})
	if rec := do(t, handler, http.MethodPost, "/v1/projects", token, string(explicit)); rec.Code != http.StatusCreated ||
		decodeJSON[projectResponse](t, rec).Status != "COMING_UP" {
		t.Errorf(`"backend": true = %d %s, want a project coming up`, rec.Code, rec.Body.String())
	}
}

func TestCreateRefusesABackendThatIsNotABoolean(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	user, token, org := userWithOrg(t, s, "one@example.com", "one")
	for _, value := range []string{`"false"`, `0`, `{}`, `[]`} {
		body := `{"name":"site","organization_slug":"` + org.Slug + `","backend":` + value + `}`
		rec := do(t, handler, http.MethodPost, "/v1/projects", token, body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "backend must be true or false") {
			t.Errorf("backend %s = %d %s, want 400 saying why", value, rec.Code, rec.Body.String())
		}
	}
	projects, err := s.ProjectsForUser(t.Context(), user.ID)
	if err != nil || len(projects) != 0 {
		t.Errorf("projects = %v, %v, want none made", projects, err)
	}
}

// The quota counts backends: an organization at its max_projects (3 here)
// still makes projects without one.
func TestTheQuotaCountsOnlyBackends(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	createSiteOnlyProject(t, handler, token, org.Slug, "site before")
	for _, name := range []string{"one", "two", "three"} {
		createProject(t, handler, token, org.Slug, name)
	}
	body, _ := json.Marshal(map[string]string{"name": "four", "organization_slug": org.Slug})
	if rec := do(t, handler, http.MethodPost, "/v1/projects", token, string(body)); rec.Code != http.StatusForbidden {
		t.Errorf("a fourth backend = %d %s, want 403", rec.Code, rec.Body.String())
	}
	createSiteOnlyProject(t, handler, token, org.Slug, "site after")
}

// backendRoutes is every route that needs the project's stack.
var backendRoutes = []struct{ method, path, body string }{
	{http.MethodGet, "/v1/projects/{ref}/api-keys", ""},
	{http.MethodGet, "/v1/projects/{ref}/api-keys/anon", ""},
	{http.MethodGet, "/v1/projects/{ref}/api-keys/legacy", ""},
	{http.MethodGet, "/v1/projects/{ref}/config/auth/signing-keys", ""},
	{http.MethodGet, "/v1/projects/{ref}/config/auth/signing-keys/legacy", ""},
	{http.MethodGet, "/v1/projects/{ref}/config/auth", ""},
	{http.MethodPatch, "/v1/projects/{ref}/config/auth", `{"site_url":"https://app.example.com"}`},
	{http.MethodGet, "/v1/projects/{ref}/config/storage", ""},
	{http.MethodGet, "/v1/projects/{ref}/config/database/pooler", ""},
	{http.MethodPost, "/v1/projects/{ref}/cli/login-role", `{}`},
	{http.MethodGet, "/v1/projects/{ref}/secrets", ""},
	{http.MethodPost, "/v1/projects/{ref}/secrets", `[{"name":"ONE","value":"1"}]`},
	{http.MethodDelete, "/v1/projects/{ref}/secrets", `["ONE"]`},
	{http.MethodGet, "/v1/projects/{ref}/types/typescript", ""},
	{http.MethodPost, "/v1/projects/{ref}/database/query", `{"query":"select 1"}`},
	{http.MethodGet, "/v1/projects/{ref}/database/migrations", ""},
	{http.MethodPost, "/v1/projects/{ref}/database/migrations", `{"query":"select 1","name":"one"}`},
	{http.MethodGet, "/v1/projects/{ref}/functions", ""},
	{http.MethodPost, "/v1/projects/{ref}/functions", `{"slug":"hello","name":"hello","body":"x"}`},
	{http.MethodPut, "/v1/projects/{ref}/functions", `[]`},
	{http.MethodPost, "/v1/projects/{ref}/functions/deploy?slug=hello", ""},
	{http.MethodGet, "/v1/projects/{ref}/functions/hello", ""},
	{http.MethodPatch, "/v1/projects/{ref}/functions/hello", `{}`},
	{http.MethodDelete, "/v1/projects/{ref}/functions/hello", ""},
	{http.MethodGet, "/v1/projects/{ref}/functions/hello/body", ""},
	{http.MethodPost, "/platform/projects/{ref}/studio-ticket", `{"path":"/"}`},
	{http.MethodGet, "/platform/projects/{ref}/backups", ""},
}

func TestEveryBackendRouteRefusesAProjectWithNoBackend(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := createSiteOnlyProject(t, handler, token, org.Slug, "my site")
	want := "project my site (" + created.Ref + ") has no backend: add one from the console or with sibilla backend add"

	for _, route := range backendRoutes {
		path := strings.ReplaceAll(route.path, "{ref}", created.Ref)
		rec := do(t, handler, route.method, path, token, route.body)
		if rec.Code != http.StatusConflict {
			t.Errorf("%s %s = %d %s, want 409", route.method, route.path, rec.Code, rec.Body.String())
			continue
		}
		if got := decodeJSON[map[string]any](t, rec)["message"]; got != want {
			t.Errorf("%s %s says %q, want %q", route.method, route.path, got, want)
		}
	}

	// The organization check still comes first: another organization's user
	// learns nothing about the project.
	_, outsider, _ := userWithOrg(t, s, "two@example.com", "two")
	for _, route := range backendRoutes {
		path := strings.ReplaceAll(route.path, "{ref}", created.Ref)
		if rec := do(t, handler, route.method, path, outsider, route.body); rec.Code != http.StatusNotFound {
			t.Errorf("%s %s by an outsider = %d, want 404", route.method, route.path, rec.Code)
		}
	}
}

// A project losing its backend answers the same 409; one coming up keeps its
// own message, with its status in it.
func TestTheBackendRoutesWhileABackendIsRemovedOrComingUp(t *testing.T) {
	handler, s, _, url := newProjectAPIWithURL(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	coming := createProject(t, handler, token, org.Slug, "coming")
	removing := createProject(t, handler, token, org.Slug, "removing")
	if _, err := s.SetProjectStatus(t.Context(), store.SystemActor, removing.Ref, store.ProjectHealthy); err != nil {
		t.Fatalf("move to healthy: %v", err)
	}
	// Nothing moves a project to removing_backend yet: the row is set by hand.
	conn, err := pgx.Connect(t.Context(), url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(t.Context())
	if _, err := conn.Exec(t.Context(), "update projects set status = $2 where ref = $1",
		removing.Ref, store.ProjectRemovingBackend); err != nil {
		t.Fatalf("move to removing_backend: %v", err)
	}

	for _, route := range backendRoutes {
		path := strings.ReplaceAll(route.path, "{ref}", removing.Ref)
		rec := do(t, handler, route.method, path, token, route.body)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "has no backend") {
			t.Errorf("%s %s while removing = %d %s, want the no-backend 409", route.method, route.path, rec.Code, rec.Body.String())
		}
	}
	rec := do(t, handler, http.MethodGet, "/v1/projects/"+removing.Ref, token, "")
	if got := decodeJSON[projectResponse](t, rec).Status; got != "PAUSING" {
		t.Errorf("status while removing = %s, want PAUSING", got)
	}

	rec = do(t, handler, http.MethodGet, "/v1/projects/"+coming.Ref+"/api-keys", token, "")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "COMING_UP") {
		t.Errorf("the keys of a project coming up = %d %s, want its own 409", rec.Code, rec.Body.String())
	}
}

// The site, its domains and the delete work as for any project.
func TestASiteOnlyProjectDeploysAndIsDeleted(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := createSiteOnlyProject(t, handler, token, org.Slug, "site")

	archive := tarOf(t, tarEntry{path: "index.html", body: "<h1>hi</h1>"})
	if rec := uploadSite(t, handler, created.Ref, token, "application/gzip", archive); rec.Code != http.StatusCreated {
		t.Fatalf("deploy = %d %s", rec.Code, rec.Body.String())
	}
	if rec := uploadSite(t, handler, created.Ref, token, "application/gzip", archive); rec.Code != http.StatusCreated {
		t.Fatalf("second deploy = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(t, handler, http.MethodPost, "/platform/projects/"+created.Ref+"/site/rollback", token, ""); rec.Code != http.StatusOK {
		t.Errorf("rollback = %d %s", rec.Code, rec.Body.String())
	}
	if code, body := addDomain(t, handler, created.Ref, token, "app.example.com"); code != http.StatusCreated {
		t.Errorf("add a domain = %d %s", code, body)
	}
	if got := domainsOf(t, handler, created.Ref, token); len(got) != 1 {
		t.Errorf("domains = %+v", got)
	}

	if rec := do(t, handler, http.MethodDelete, "/v1/projects/"+created.Ref, token, ""); rec.Code != http.StatusOK {
		t.Fatalf("DELETE = %d %s", rec.Code, rec.Body.String())
	}
	if got := fake.syncedSites(); slices.Contains(got, created.Ref) {
		t.Errorf("after the delete the sites are %v, still with %s", got, created.Ref)
	}
	newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0)).reconcile(t.Context())
	if rec := do(t, handler, http.MethodGet, "/v1/projects/"+created.Ref, token, ""); rec.Code != http.StatusNotFound {
		t.Errorf("GET after the delete = %d, want 404", rec.Code)
	}
	if _, err := s.LiveSiteFor(t.Context(), created.Ref); err == nil {
		t.Errorf("the deleted project still has a live site")
	}
	if got := fake.syncedDomains(); len(got) != 0 {
		t.Errorf("domains left in the cluster: %v", got)
	}
}

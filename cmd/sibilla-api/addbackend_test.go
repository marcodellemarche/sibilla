package main

// POST /platform/projects/{ref}/backend (decision 0026): a project with no
// backend gets one on the same ref, and the reconciler installs it as a create.

import (
	"io"
	"log"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"sibilla/internal/engine"
	"sibilla/internal/store"
)

func addBackend(t *testing.T, handler http.Handler, token, ref string) (int, string) {
	t.Helper()
	rec := do(t, handler, http.MethodPost, "/platform/projects/"+ref+"/backend", token, "")
	return rec.Code, rec.Body.String()
}

func TestAddBackendBringsTheStackUpOnTheSameRef(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	site := createSiteOnlyProject(t, handler, token, org.Slug, "site")

	rec := do(t, handler, http.MethodPost, "/platform/projects/"+site.Ref+"/backend", token, "")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("the add = %d %s, want 202", rec.Code, rec.Body.String())
	}
	added := decodeJSON[projectResponse](t, rec)
	if added.Ref != site.Ref || added.Name != "site" || added.Status != "COMING_UP" {
		t.Errorf("the add answered %+v, want the same project coming up", added)
	}

	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0))
	r.reconcile(t.Context())
	if got := fake.createdRefs(); len(got) != 1 || got[0] != site.Ref {
		t.Fatalf("the reconciler installed %v, want %s", got, site.Ref)
	}
	if params := fake.createParams[0].params; params.Generation != 1 {
		t.Errorf("the install is generation %d, want 1", params.Generation)
	}
	fake.setStatus(site.Ref, engine.Status{State: engine.StateReady, Reason: "ready"})
	r.reconcile(t.Context())
	if project, _ := s.ProjectByRef(t.Context(), site.Ref); project.Status != store.ProjectHealthy {
		t.Errorf("after the install the project is %s, want healthy", project.Status)
	}
	if synced, ok := fake.syncedSite(site.Ref); !ok || synced.NoBackend || !synced.BackendAdded {
		t.Errorf("the site Ingress = %+v, %v, want one of a backend that was added", synced, ok)
	}
}

func TestAddBackendRefusesAProjectThatHasOne(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	withBackend := createProject(t, handler, token, org.Slug, "backend")
	if code, body := addBackend(t, handler, token, withBackend.Ref); code != http.StatusConflict ||
		!strings.Contains(body, "project backend ("+withBackend.Ref+") is creating: only a project with no backend can get one") {
		t.Errorf("an add to a creating project = %d %s, want 409 naming its status", code, body)
	}

	site := createSiteOnlyProject(t, handler, token, org.Slug, "site")
	if code, body := addBackend(t, handler, token, site.Ref); code != http.StatusAccepted {
		t.Fatalf("the first add = %d %s", code, body)
	}
	if code, body := addBackend(t, handler, token, site.Ref); code != http.StatusConflict || !strings.Contains(body, "is creating") {
		t.Errorf("a second add = %d %s, want 409", code, body)
	}

	_, otherToken, _ := userWithOrg(t, s, "two@example.com", "two")
	other := createSiteOnlyProject(t, handler, token, org.Slug, "other")
	if code, _ := addBackend(t, handler, otherToken, other.Ref); code != http.StatusNotFound {
		t.Errorf("an add by another organization = %d, want 404", code)
	}
	if code, _ := addBackend(t, handler, "", other.Ref); code != http.StatusUnauthorized {
		t.Errorf("an add without a token = %d, want 401", code)
	}
}

// The organization of userWithOrg runs at most 3 backends.
func TestAddBackendCountsAgainstTheQuota(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	site := createSiteOnlyProject(t, handler, token, org.Slug, "site")
	for _, name := range []string{"one", "two", "three"} {
		createProject(t, handler, token, org.Slug, name)
	}
	code, body := addBackend(t, handler, token, site.Ref)
	if code != http.StatusForbidden ||
		!strings.Contains(body, "organization one has reached its project quota; a project without a backend does not count") {
		t.Errorf("an add past the quota = %d %s, want 403 with the quota's message", code, body)
	}
	if project, _ := s.ProjectByRef(t.Context(), site.Ref); project.Status != store.ProjectNoBackend {
		t.Errorf("the refused project is %s, want no_backend", project.Status)
	}
}

// A project made long ago gets the whole deadline for its new backend: the
// clock starts at the add, not at the create.
func TestTheDeadlineCountsFromTheAdd(t *testing.T) {
	handler, s, fake, url := newProjectAPIWithURL(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	site := createSiteOnlyProject(t, handler, token, org.Slug, "site")

	conn, err := pgx.Connect(t.Context(), url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(t.Context())
	if _, err := conn.Exec(t.Context(), "update projects set created_at = now() - interval '30 days' where ref = $1", site.Ref); err != nil {
		t.Fatalf("age the project: %v", err)
	}
	if code, body := addBackend(t, handler, token, site.Ref); code != http.StatusAccepted {
		t.Fatalf("the add = %d %s", code, body)
	}

	fake.setCreateError(site.Ref, errEngineUnavailable)
	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0))
	r.reconcile(t.Context())
	if project, _ := s.ProjectByRef(t.Context(), site.Ref); project.Status != store.ProjectCreating {
		t.Fatalf("a month-old project with a new backend is %s, want creating", project.Status)
	}

	r.now = func() time.Time { return time.Now().Add(r.createDeadline + time.Minute) }
	r.reconcile(t.Context())
	if project, _ := s.ProjectByRef(t.Context(), site.Ref); project.Status != store.ProjectFailed {
		t.Errorf("past the deadline from the add the project is %s, want failed", project.Status)
	}
}

package main

// A platform database restored on a new server holds rows whose stack is not
// there (decision 0028): at start they wait for a restore into their ref, and
// nothing installs, moves or waits for them.

import (
	"io"
	"log"
	"net/http"
	"strings"
	"testing"
	"time"

	"sibilla/internal/store"
)

func TestTheRowsWhoseStackIsMissingAwaitARestore(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	fake.backupsOn = true
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	_, otherToken, other := userWithOrg(t, s, "two@example.com", "two")
	gone := healthyBackend(t, handler, s, fake, token, org.Slug, "gone")
	running := healthyBackend(t, handler, s, fake, otherToken, other.Slug, "running")
	removing := healthyBackend(t, handler, s, fake, token, org.Slug, "removing")
	if code, body := removeBackend(t, handler, token, removing.Ref, `{"name": "removing"}`); code != http.StatusAccepted {
		t.Fatalf("the removal = %d %s", code, body)
	}
	coming := createProject(t, handler, token, org.Slug, "coming")
	site := createSiteOnlyProject(t, handler, token, org.Slug, "site")
	for _, ref := range []string{gone.Ref, removing.Ref, coming.Ref, site.Ref} {
		fake.missingStacks[ref] = true
	}

	quiet := log.New(io.Discard, "", 0)
	// A create younger than its deadline is one the reconciler has not reached.
	markMissingStacks(t.Context(), storeBackend{s}, fake, quiet, 15*time.Minute, time.Now())
	want := map[string]store.ProjectStatus{
		gone.Ref: store.ProjectAwaitingRestore, running.Ref: store.ProjectHealthy,
		removing.Ref: store.ProjectAwaitingRestore, coming.Ref: store.ProjectCreating, site.Ref: store.ProjectNoBackend,
	}
	for ref, status := range want {
		if shown, _ := s.ProjectByRef(t.Context(), ref); shown.Status != status {
			t.Errorf("%s is %s, want %s", ref, shown.Status, status)
		}
	}
	markMissingStacks(t.Context(), storeBackend{s}, fake, quiet, 15*time.Minute, time.Now().Add(time.Hour))
	if shown, _ := s.ProjectByRef(t.Context(), coming.Ref); shown.Status != store.ProjectAwaitingRestore {
		t.Errorf("a create past its deadline is %s, want awaiting_restore", shown.Status)
	}

	before := len(fake.createdRefs())
	newReconciler(storeBackend{s}, fake, quiet).reconcile(t.Context())
	if created := fake.createdRefs(); len(created) != before {
		t.Errorf("the reconciler installed %v", created[before:])
	}
	if synced, ok := fake.syncedSite(gone.Ref); !ok || !synced.NoBackend {
		t.Errorf("the site Ingress = %+v, %v, want one that takes the API host", synced, ok)
	}

	rec := do(t, handler, http.MethodGet, "/v1/projects/"+gone.Ref, token, "")
	if shown := decodeJSON[projectResponse](t, rec); shown.Status != "RESTORING" {
		t.Errorf("GET answers %s, want RESTORING", shown.Status)
	}
	rec = do(t, handler, http.MethodGet, "/v1/projects/"+gone.Ref+"/api-keys", token, "")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "waiting to be restored") {
		t.Errorf("the keys = %d %s, want 409 saying it waits for a restore", rec.Code, rec.Body.String())
	}
	rec = do(t, handler, http.MethodDelete, "/v1/projects/"+gone.Ref, token, "")
	if rec.Code != http.StatusOK {
		t.Errorf("a delete = %d %s, want 200", rec.Code, rec.Body.String())
	}
}

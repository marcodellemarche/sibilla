package main

// DELETE /platform/projects/{ref}/backend (decision 0026): the project's name
// typed back, the final copy before the stack goes, the project kept with its
// site.

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"sibilla/internal/engine"
	"sibilla/internal/store"
)

func removeBackend(t *testing.T, handler http.Handler, token, ref, body string) (int, string) {
	t.Helper()
	rec := do(t, handler, http.MethodDelete, "/platform/projects/"+ref+"/backend", token, body)
	return rec.Code, rec.Body.String()
}

// healthyBackend creates a project through the API and lets the reconciler
// bring it up.
func healthyBackend(t *testing.T, handler http.Handler, s *store.Store, fake *fakeEngine, token, org, name string) projectResponse {
	t.Helper()
	project := createProject(t, handler, token, org, name)
	fake.setStatus(project.Ref, engine.Status{State: engine.StateReady, Reason: "ready"})
	newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0)).reconcile(t.Context())
	if shown, _ := s.ProjectByRef(t.Context(), project.Ref); shown.Status != store.ProjectHealthy {
		t.Fatalf("%s is %s, want healthy", name, shown.Status)
	}
	return project
}

func TestRemoveBackendClosesTheArchiveThenTakesTheStack(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	fake.backupsOn = true
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	project := healthyBackend(t, handler, s, fake, token, org.Slug, "app")

	code, body := removeBackend(t, handler, token, project.Ref, `{"name": "app"}`)
	if code != http.StatusAccepted {
		t.Fatalf("the removal = %d %s, want 202", code, body)
	}
	if !strings.Contains(body, `"status":"PAUSING"`) || strings.Contains(body, `"database"`) {
		t.Errorf("the removal answered %s, want V1ProjectResponse in PAUSING", body)
	}

	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0))
	r.reconcile(t.Context())
	if closes := fake.closeCalls(); len(closes) != 1 || closes[0] != (closeCall{ref: project.Ref, generation: 1}) {
		t.Errorf("final copies = %+v, want one of generation 1", closes)
	}
	if deleted := fake.deletedRefs(); len(deleted) != 1 || deleted[0] != project.Ref {
		t.Errorf("deleted = %v, want the stack of %s", deleted, project.Ref)
	}
	if steps, want := fake.removalSteps(), []string{"fence " + project.Ref, "close " + project.Ref, "delete " + project.Ref}; !slices.Equal(steps, want) {
		t.Errorf("the removal ran %v, want %v: the fence first, and up until the stack goes", steps, want)
	}
	if shown, _ := s.ProjectByRef(t.Context(), project.Ref); shown.Status != store.ProjectNoBackend {
		t.Errorf("after the removal the project is %s, want no_backend", shown.Status)
	}
	if synced, ok := fake.syncedSite(project.Ref); !ok || !synced.NoBackend {
		t.Errorf("the site Ingress = %+v, %v, want one that takes the API host", synced, ok)
	}

	// The next backend is the second, installed and upgraded as such.
	if code, body := addBackend(t, handler, token, project.Ref); code != http.StatusAccepted {
		t.Fatalf("the add = %d %s", code, body)
	}
	r.reconcile(t.Context())
	fake.mu.Lock()
	last := fake.createParams[len(fake.createParams)-1]
	fake.mu.Unlock()
	if last.ref != project.Ref || last.params.Generation != 2 {
		t.Errorf("the second install = %s generation %d, want %s generation 2", last.ref, last.params.Generation, project.Ref)
	}
	r.reconcile(t.Context())
	if rec := do(t, handler, http.MethodPatch, "/v1/projects/"+project.Ref+"/config/auth", token,
		`{"site_url":"https://app.example.test"}`); rec.Code != http.StatusOK {
		t.Fatalf("PATCH config/auth = %d %s", rec.Code, rec.Body.String())
	}
	r.reconcile(t.Context())
	fake.mu.Lock()
	applied := fake.authApplied
	fake.mu.Unlock()
	if len(applied) == 0 || applied[len(applied)-1].generation != 2 {
		t.Errorf("the second backend's settings upgrade = %+v, want generation 2", applied)
	}
}

// A copy that cannot be taken leaves the stack running and is tried again
// after closeRetry; the stack goes only once the copy is recorded.
func TestRemoveBackendKeepsTheStackUntilTheCopyIsTaken(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	fake.backupsOn = true
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	project := healthyBackend(t, handler, s, fake, token, org.Slug, "app")
	if code, body := removeBackend(t, handler, token, project.Ref, `{"name": "app"}`); code != http.StatusAccepted {
		t.Fatalf("the removal = %d %s", code, body)
	}

	fake.setCloseError(errors.New("S3 refused the push"))
	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0))
	r.reconcile(t.Context())
	r.reconcile(t.Context())
	if closes := fake.closeCalls(); len(closes) != 1 {
		t.Errorf("copies tried = %d, want one before the retry is due", len(closes))
	}
	if deleted := fake.deletedRefs(); len(deleted) != 0 {
		t.Fatalf("the stack was deleted without its copy: %v", deleted)
	}
	if shown, _ := s.ProjectByRef(t.Context(), project.Ref); shown.Status != store.ProjectRemovingBackend {
		t.Fatalf("the project is %s, want removing_backend", shown.Status)
	}

	fake.setCloseError(nil)
	r.now = func() time.Time { return time.Now().Add(closeRetry + time.Second) }
	r.reconcile(t.Context())
	if deleted := fake.deletedRefs(); len(deleted) != 1 {
		t.Errorf("after the copy the stack was deleted %d times, want once", len(deleted))
	}
	if shown, _ := s.ProjectByRef(t.Context(), project.Ref); shown.Status != store.ProjectNoBackend {
		t.Errorf("the project is %s, want no_backend", shown.Status)
	}
}

// A failed Delete is retried, and the copy already recorded is not taken
// again.
func TestRemoveBackendRetriesTheStackWithoutASecondCopy(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	fake.backupsOn = true
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	project := healthyBackend(t, handler, s, fake, token, org.Slug, "app")
	if code, body := removeBackend(t, handler, token, project.Ref, `{"name": "app"}`); code != http.StatusAccepted {
		t.Fatalf("the removal = %d %s", code, body)
	}
	fake.mu.Lock()
	fake.deleteErrors[project.Ref] = errors.New("the namespace is still terminating")
	fake.mu.Unlock()
	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0))
	r.reconcile(t.Context())
	fake.mu.Lock()
	delete(fake.deleteErrors, project.Ref)
	fake.mu.Unlock()
	r.reconcile(t.Context())
	if closes := fake.closeCalls(); len(closes) != 1 {
		t.Errorf("copies = %d, want one", len(closes))
	}
	ref := project.Ref
	if steps, want := fake.removalSteps(), []string{"fence " + ref, "close " + ref, "delete " + ref, "delete " + ref}; !slices.Equal(steps, want) {
		t.Errorf("the removal ran %v, want %v: the fence holds while the stack is retried", steps, want)
	}
	if shown, _ := s.ProjectByRef(t.Context(), project.Ref); shown.Status != store.ProjectNoBackend {
		t.Errorf("the project is %s, want no_backend", shown.Status)
	}
}

func TestRemoveBackendRules(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	project := healthyBackend(t, handler, s, fake, token, org.Slug, "app")

	for _, tc := range []struct {
		what, body string
		code       int
		message    string
	}{
		{"no body", "", http.StatusBadRequest, `the body must be {\"name\"`},
		{"another name", `{"name": "App"}`, http.StatusBadRequest, "the name does not match: type app to remove the backend of " + project.Ref},
		{"no backups, no without_copy", `{"name": "app"}`, http.StatusConflict,
			"this install has no backup settings, so the database of app (" + project.Ref + ") cannot be kept"},
	} {
		if code, body := removeBackend(t, handler, token, project.Ref, tc.body); code != tc.code || !strings.Contains(body, tc.message) {
			t.Errorf("%s: %d %s, want %d with %q", tc.what, code, body, tc.code, tc.message)
		}
	}
	if shown, _ := s.ProjectByRef(t.Context(), project.Ref); shown.Status != store.ProjectHealthy {
		t.Fatalf("a refused removal left the project %s", shown.Status)
	}

	fake.backupsOn = true
	if code, body := removeBackend(t, handler, token, project.Ref, `{"name": "app", "without_copy": true}`); code != http.StatusBadRequest ||
		!strings.Contains(body, "this install keeps a final copy of every backend it removes") {
		t.Errorf("without_copy with backups on = %d %s, want 400", code, body)
	}
	fake.backupsOn = false

	if code, body := removeBackend(t, handler, token, project.Ref, `{"name": "app", "without_copy": true}`); code != http.StatusAccepted {
		t.Fatalf("the removal without a copy = %d %s", code, body)
	}
	if code, body := removeBackend(t, handler, token, project.Ref, `{"name": "app", "without_copy": true}`); code != http.StatusConflict ||
		!strings.Contains(body, "project app ("+project.Ref+") is removing_backend") {
		t.Errorf("a second removal = %d %s, want 409", code, body)
	}
	newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0)).reconcile(t.Context())
	if closes := fake.closeCalls(); len(closes) != 0 {
		t.Errorf("a removal without a copy took one: %+v", closes)
	}
	if steps := fake.removalSteps(); slices.Contains(steps, "fence "+project.Ref) {
		t.Errorf("a removal without a copy fenced the backend: %v", steps)
	}
	if code, body := removeBackend(t, handler, token, project.Ref, `{"name": "app", "without_copy": true}`); code != http.StatusConflict ||
		!strings.Contains(body, "is no_backend") {
		t.Errorf("a removal from no_backend = %d %s, want 409", code, body)
	}

	_, otherToken, _ := userWithOrg(t, s, "two@example.com", "two")
	if code, _ := removeBackend(t, handler, otherToken, project.Ref, `{"name": "app", "without_copy": true}`); code != http.StatusNotFound {
		t.Errorf("a removal by another organization = %d, want 404", code)
	}
	if code, _ := removeBackend(t, handler, "", project.Ref, `{"name": "app", "without_copy": true}`); code != http.StatusUnauthorized {
		t.Errorf("a removal without a token = %d, want 401", code)
	}
}

// The removal ends the project's Studio sessions at once, and a session the
// removal did not reach ends on its next check because the project is no
// longer healthy.
func TestRemoveBackendEndsStudioSessions(t *testing.T) {
	a, handler, s, fake := studioAPI(t)
	newStudioUpstream(t, fake)
	ref, _, token := studioProject(t, s, "one@example.com", "one")
	other, _, otherToken := studioProject(t, s, "two@example.com", "two")
	cookie := openStudio(t, handler, ref, token)
	otherCookie := openStudio(t, handler, other, otherToken)
	if rec := page(t, handler, ref, "/project/default", cookie); rec.Code != http.StatusOK {
		t.Fatalf("Studio before the removal = %d", rec.Code)
	}

	if code, body := removeBackend(t, handler, token, ref, `{"name": "studio project", "without_copy": true}`); code != http.StatusAccepted {
		t.Fatalf("the removal = %d %s", code, body)
	}
	if rec := page(t, handler, ref, "/project/default", cookie); rec.Code != http.StatusForbidden {
		t.Errorf("Studio after the removal = %d, want 403", rec.Code)
	}
	if rec := page(t, handler, other, "/project/default", otherCookie); rec.Code != http.StatusOK {
		t.Errorf("another project's Studio = %d, want it untouched", rec.Code)
	}

	// A project that stops being healthy some other way.
	if _, err := s.SetProjectStatus(context.Background(), store.SystemActor, other, store.ProjectDeleting); err != nil {
		t.Fatalf("delete the other project: %v", err)
	}
	clock := time.Now().Add(studioRecheckAfter + time.Second)
	a.studio.now = func() time.Time { return clock }
	if rec := page(t, handler, other, "/project/default", otherCookie); rec.Code != http.StatusForbidden {
		t.Errorf("Studio of a project going away = %d, want 403", rec.Code)
	}
}

// removingProject is a healthy backend whose removal with a copy has started.
func removingProject(t *testing.T) (projectResponse, *store.Store, *fakeEngine, *reconciler) {
	t.Helper()
	handler, s, fake := newProjectAPI(t)
	fake.backupsOn = true
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	project := healthyBackend(t, handler, s, fake, token, org.Slug, "app")
	if code, body := removeBackend(t, handler, token, project.Ref, `{"name": "app"}`); code != http.StatusAccepted {
		t.Fatalf("the removal = %d %s", code, body)
	}
	return project, s, fake, newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0))
}

// A copy that fails lifts the fence, so the backend serves again while it
// waits, and the next try fences it again before its copy.
func TestRemoveBackendLiftsTheFenceWhenTheCopyFails(t *testing.T) {
	project, s, fake, r := removingProject(t)
	ref := project.Ref
	fake.setCloseError(errors.New("S3 refused the push"))
	r.reconcile(t.Context())
	if steps, want := fake.removalSteps(), []string{"fence " + ref, "close " + ref, "lift " + ref}; !slices.Equal(steps, want) {
		t.Errorf("a failed copy ran %v, want %v", steps, want)
	}
	if site, ok := fake.syncedSite(ref); !ok || !site.NoBackend {
		t.Errorf("the site Ingress = %+v, %v, want it to name the API host for the whole removal", site, ok)
	}
	if details := auditDetails(t, s, "project.backend_copy_failed"); !strings.Contains(details, "S3 refused the push") {
		t.Errorf("the failed copy is not audited: %q", details)
	}

	r.reconcile(t.Context())
	if steps := fake.removalSteps(); len(steps) != 3 {
		t.Errorf("a pass before the retry is due ran %v", steps[3:])
	}

	fake.setCloseError(nil)
	r.now = func() time.Time { return time.Now().Add(closeRetry + time.Second) }
	r.reconcile(t.Context())
	want := []string{"fence " + ref, "close " + ref, "lift " + ref, "fence " + ref, "close " + ref, "delete " + ref}
	if steps := fake.removalSteps(); !slices.Equal(steps, want) {
		t.Errorf("the retry ran %v, want %v", steps, want)
	}
}

// A fence that does not hold is never followed by a copy: what it did is
// undone and the failure is the copy's.
func TestRemoveBackendNeverCopiesWithoutAFence(t *testing.T) {
	project, s, fake, r := removingProject(t)
	ref := project.Ref
	fake.setFenceErrors(errors.New("engine: the fence of "+ref+" does not hold"), nil)
	r.reconcile(t.Context())
	if steps, want := fake.removalSteps(), []string{"fence " + ref, "lift " + ref}; !slices.Equal(steps, want) {
		t.Errorf("a failed fence ran %v, want %v", steps, want)
	}
	if details := auditDetails(t, s, "project.backend_copy_failed"); !strings.Contains(details, "does not hold") {
		t.Errorf("the failed fence is not audited: %q", details)
	}
	if shown, _ := s.ProjectByRef(t.Context(), ref); shown.Status != store.ProjectRemovingBackend {
		t.Errorf("the project is %s, want removing_backend", shown.Status)
	}
}

// A lift that fails is tried again on the next passes, until it works, while
// the copy waits for its retry.
func TestRemoveBackendTriesAFailedLiftAgain(t *testing.T) {
	project, _, fake, r := removingProject(t)
	ref := project.Ref
	fake.setCloseError(errors.New("S3 refused the push"))
	fake.setFenceErrors(nil, errors.New("the database does not answer"))
	r.reconcile(t.Context())
	r.reconcile(t.Context())
	fake.setFenceErrors(nil, nil)
	r.reconcile(t.Context())
	r.reconcile(t.Context())
	want := []string{"fence " + ref, "close " + ref, "lift " + ref, "lift " + ref, "lift " + ref}
	if steps := fake.removalSteps(); !slices.Equal(steps, want) {
		t.Errorf("the passes ran %v, want %v", steps, want)
	}
}

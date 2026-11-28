package main

// Every live project's site has its own Ingress (decision 0026): written on
// create, dropped on delete, kept by the reconciler, and no Helm upgrade of a
// project runs before that Ingress's certificate is ready.

import (
	"io"
	"log"
	"net/http"
	"slices"
	"testing"
)

func TestASiteIngressFollowsTheProject(t *testing.T) {
	handler, s, fake, _ := newProjectAPIWithURL(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")

	first := createProject(t, handler, token, org.Slug, "first")
	if got := fake.syncedSites(); !slices.Equal(got, []string{first.Ref}) {
		t.Fatalf("after the create the sites are %v, want %v at once", got, []string{first.Ref})
	}
	second := createProject(t, handler, token, org.Slug, "second")

	rec := do(t, handler, http.MethodDelete, "/v1/projects/"+first.Ref, token, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE = %d: %s", rec.Code, rec.Body.String())
	}
	if got := fake.syncedSites(); !slices.Equal(got, []string{second.Ref}) {
		t.Fatalf("after the delete the sites are %v, want only %v", got, second.Ref)
	}

	// What the cluster lost, the next pass of the reconciler writes again.
	fake.mu.Lock()
	fake.sites = nil
	fake.mu.Unlock()
	newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0)).reconcile(t.Context())
	if got := fake.syncedSites(); !slices.Equal(got, []string{second.Ref}) {
		t.Errorf("after a pass the sites are %v, want %v", got, second.Ref)
	}
}

func TestAPlatformMoveWaitsForTheSiteCertificate(t *testing.T) {
	ctx, s, fake, refs := platformAPI(t, "one", "two")
	setPlatform(t, s, "generation-1")
	fake.setSitePending(refs[0], true)

	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0))
	r.reconcile(ctx)
	r.reconcile(ctx)
	if got := fake.appliedRefs(); !slices.Equal(got, []string{refs[1]}) {
		t.Fatalf("moved %v while the first site had no certificate, want only %v", got, refs[1])
	}

	fake.setSitePending(refs[0], false)
	r.reconcile(ctx)
	if calls := len(fake.authAppliedFor(refs[0])); calls != 1 {
		t.Errorf("once its site has a certificate the project was upgraded %d times, want once", calls)
	}
}

func TestASettingWaitsForTheSiteCertificate(t *testing.T) {
	handler, s, fake, _ := newProjectAPIWithURL(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")
	fake.setSitePending(created.Ref, true)

	body := `{"site_url":"https://app.example.test"}`
	if rec := do(t, handler, http.MethodPatch, "/v1/projects/"+created.Ref+"/config/auth", token, body); rec.Code != http.StatusOK {
		t.Fatalf("PATCH config/auth = %d: %s", rec.Code, rec.Body.String())
	}
	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0))
	r.reconcile(t.Context())
	if calls := len(fake.authAppliedFor(created.Ref)); calls != 0 {
		t.Fatalf("the setting was applied %d times before the site had a certificate", calls)
	}

	fake.setSitePending(created.Ref, false)
	r.reconcile(t.Context())
	if calls := len(fake.authAppliedFor(created.Ref)); calls != 1 {
		t.Errorf("the setting was applied %d times once the site had a certificate, want once", calls)
	}
}

package main

// The mail credentials the platform sets, and how a project that already
// exists picks them up: through the reconciler's own path, with one upgrade
// and one restart of its auth.

import (
	"context"
	"io"
	"log"
	"testing"

	"sibilla/internal/engine"
	"sibilla/internal/store"
)

// setGeneration records a generation the way the API does at start, so every
// live project is behind it.
func setGeneration(t *testing.T, s *store.Store, generation string) {
	t.Helper()
	if _, err := s.SetSMTPGeneration(context.Background(), generation); err != nil {
		t.Fatalf("SetSMTPGeneration: %v", err)
	}
}

func TestReconcilerBringsAProjectCreatedBeforeToTheNewCredentials(t *testing.T) {
	handler, s, fake, _ := newProjectAPIWithURL(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := createProject(t, handler, token, org.Slug, "before")
	ctx := context.Background()

	// The project is installed and healthy with what the platform had then: no
	// credentials.
	fake.setStatus(created.Ref, engine.Status{State: engine.StateReady})
	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0))
	r.reconcile(ctx)
	if applied := fake.authAppliedFor(created.Ref); len(applied) != 0 {
		t.Fatalf("the install applied settings it did not need: %v", applied)
	}

	// The install writes the credentials and draws a generation; the API
	// records it at start.
	setGeneration(t, s, "generation-1")
	r.reconcile(ctx)

	// The project is brought to them through the engine's own settings path,
	// which writes the Secret before the upgrade: the auth pod reads it at
	// start, so it has to be there when the upgrade rolls it.
	if len(fake.smtpEnsured) != 1 || fake.smtpEnsured[0] != created.Ref {
		t.Fatalf("the credentials were ensured for %v, want %s once", fake.smtpEnsured, created.Ref)
	}
	if applied := fake.authAppliedFor(created.Ref); len(applied) != 1 {
		t.Fatalf("the settings were applied %d times, want once: %v", len(applied), applied)
	}

	// And the row says so, so the next pass does nothing.
	revision, applied, err := s.SMTPRevisions(ctx, created.Ref)
	if err != nil {
		t.Fatalf("SMTPRevisions: %v", err)
	}
	if applied != revision {
		t.Errorf("the project is at revision %d applied %d, want them equal", revision, applied)
	}
	r.reconcile(ctx)
	if calls := len(fake.authAppliedFor(created.Ref)); calls != 1 {
		t.Errorf("a second pass applied the settings again: %d calls", calls)
	}
	if len(fake.smtpEnsured) != 1 {
		t.Errorf("a second pass ensured the credentials again: %v", fake.smtpEnsured)
	}
}

// A failure is logged and left pending: the next pass tries again and the
// project stays healthy.
func TestAProjectWhoseCredentialsFailedIsTriedAgain(t *testing.T) {
	handler, s, fake, _ := newProjectAPIWithURL(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := createProject(t, handler, token, org.Slug, "retry")
	ctx := context.Background()

	fake.setStatus(created.Ref, engine.Status{State: engine.StateReady})
	setGeneration(t, s, "generation-1")
	fake.setAuthApplyError(errFake("the upgrade did not finish"))

	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0))
	r.reconcile(ctx)
	revision, applied, err := s.SMTPRevisions(ctx, created.Ref)
	if err != nil {
		t.Fatalf("SMTPRevisions: %v", err)
	}
	if applied >= revision {
		t.Fatalf("a failed upgrade was marked applied: revision %d, applied %d", revision, applied)
	}

	fake.setAuthApplyError(nil)
	r.reconcile(ctx)
	revision, applied, err = s.SMTPRevisions(ctx, created.Ref)
	if err != nil {
		t.Fatalf("SMTPRevisions: %v", err)
	}
	if applied != revision {
		t.Errorf("the retry did not bring the project to the revision: %d of %d", applied, revision)
	}
}

// A project with both the auth settings and the credentials pending is one
// upgrade: the auth pod restarts once per change, and a change to both is one.
func TestBothSettingsTravelInOneUpgrade(t *testing.T) {
	handler, s, fake, _ := newProjectAPIWithURL(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := createProject(t, handler, token, org.Slug, "both")
	ctx := context.Background()

	fake.setStatus(created.Ref, engine.Status{State: engine.StateReady})
	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0))
	// The project is installed and healthy before either setting changes.
	r.reconcile(ctx)

	if _, err := s.SetProjectAuthSettings(ctx, store.SystemActor, created.Ref, store.ProjectAuthSettingsParams{
		SiteURL: "https://app.example.test", URIAllowList: "https://app.example.test/**",
	}); err != nil {
		t.Fatalf("write the auth settings: %v", err)
	}
	setGeneration(t, s, "generation-1")
	r.reconcile(ctx)

	if applied := fake.authAppliedFor(created.Ref); len(applied) != 1 {
		t.Fatalf("the settings were applied %d times, want once: %v", len(applied), applied)
	}
	settings, err := s.ProjectAuthSettings(ctx, created.Ref)
	if err != nil {
		t.Fatalf("read the auth settings: %v", err)
	}
	if settings.Pending() {
		t.Errorf("the auth settings are still pending: %+v", settings)
	}
	revision, applied, err := s.SMTPRevisions(ctx, created.Ref)
	if err != nil {
		t.Fatalf("SMTPRevisions: %v", err)
	}
	if applied != revision {
		t.Errorf("the mail settings are still pending: %d of %d", applied, revision)
	}
}

// errFake is an error a test hands the fake engine.
type errFake string

func (e errFake) Error() string { return string(e) }

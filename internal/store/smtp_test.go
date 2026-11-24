package store_test

// The platform's mail settings and where each project is with them: a
// generation the install draws, a revision per project, and the applied one.

import (
	"context"
	"errors"
	"testing"

	"sibilla/internal/store"
)

func TestSMTPGenerationMovesTheProjectsOnce(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "smtp")

	if _, err := s.SetSMTPGeneration(ctx, "generation-1"); err != nil {
		t.Fatalf("SetSMTPGeneration: %v", err)
	}
	revision, applied, err := s.SMTPRevisions(ctx, project.Ref)
	if err != nil {
		t.Fatalf("SMTPRevisions: %v", err)
	}
	if revision != 1 || applied != 0 {
		t.Fatalf("the project is at revision %d applied %d, want 1 and 0", revision, applied)
	}

	pending, err := s.ProjectsWithPendingSettings(ctx)
	if err != nil {
		t.Fatalf("ProjectsWithPendingSettings: %v", err)
	}
	if len(pending) != 1 || pending[0].Ref != project.Ref {
		t.Fatalf("the pending projects are %v, want %s", pending, project.Ref)
	}

	if err := s.MarkSMTPSettingsApplied(ctx, project.Ref, revision); err != nil {
		t.Fatalf("MarkSMTPSettingsApplied: %v", err)
	}
	pending, err = s.ProjectsWithPendingSettings(ctx)
	if err != nil {
		t.Fatalf("ProjectsWithPendingSettings after the mark: %v", err)
	}
	if len(pending) != 0 {
		t.Errorf("the project is still pending: %v", pending)
	}

	// The same generation again changes nothing: a restart of the API with the
	// same credentials must not restart every project's auth.
	changed, err := s.SetSMTPGeneration(ctx, "generation-1")
	if err != nil {
		t.Fatalf("SetSMTPGeneration again: %v", err)
	}
	if changed {
		t.Error("the same generation said it changed something")
	}
	again, _, err := s.SMTPRevisions(ctx, project.Ref)
	if err != nil {
		t.Fatalf("SMTPRevisions again: %v", err)
	}
	if again != revision {
		t.Errorf("the revision moved from %d to %d for the same generation", revision, again)
	}

	// A new generation moves every live project, so the reconciler brings the
	// new credentials to all of them.
	changed, err = s.SetSMTPGeneration(ctx, "generation-2")
	if err != nil {
		t.Fatalf("SetSMTPGeneration with a new one: %v", err)
	}
	if !changed {
		t.Error("a new generation said it changed nothing")
	}
	after, appliedAfter, err := s.SMTPRevisions(ctx, project.Ref)
	if err != nil {
		t.Fatalf("SMTPRevisions after the new generation: %v", err)
	}
	if after != revision+1 || appliedAfter != revision {
		t.Errorf("the project is at revision %d applied %d, want %d and %d",
			after, appliedAfter, revision+1, revision)
	}
}

func TestSMTPGenerationIsNeverEmpty(t *testing.T) {
	s := open(t)
	if _, err := s.SetSMTPGeneration(context.Background(), "  "); !errors.Is(err, store.ErrInvalidInput) {
		t.Errorf("SetSMTPGeneration(\"\") = %v, want ErrInvalidInput", err)
	}
}

// Only a healthy project is listed: one coming up is installed with the
// settings it finds, and one going away has nobody left to send mail.
func TestOnlyAHealthyProjectIsPending(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	creating, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{
		OrganizationID: f.org.ID, Name: "smtp-creating", Region: "local",
	})
	if err != nil {
		t.Fatalf("create the project: %v", err)
	}

	if _, err := s.SetSMTPGeneration(ctx, "generation-1"); err != nil {
		t.Fatalf("SetSMTPGeneration: %v", err)
	}
	pending, err := s.ProjectsWithPendingSettings(ctx)
	if err != nil {
		t.Fatalf("ProjectsWithPendingSettings: %v", err)
	}
	for _, project := range pending {
		if project.Ref == creating.Ref {
			t.Errorf("a project that is still creating is pending: %v", pending)
		}
	}
}

// The auth settings and the mail settings travel in one upgrade, so a project
// behind on both is listed once.
func TestAProjectBehindOnBothSettingsIsListedOnce(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "both")

	if _, err := s.SetProjectAuthSettings(ctx, f.actor, project.Ref, store.ProjectAuthSettingsParams{
		SiteURL: "https://app.example.test", URIAllowList: "https://app.example.test/**",
	}); err != nil {
		t.Fatalf("write the auth settings: %v", err)
	}
	if _, err := s.SetSMTPGeneration(ctx, "generation-1"); err != nil {
		t.Fatalf("SetSMTPGeneration: %v", err)
	}

	pending, err := s.ProjectsWithPendingSettings(ctx)
	if err != nil {
		t.Fatalf("ProjectsWithPendingSettings: %v", err)
	}
	if len(pending) != 1 {
		t.Fatalf("%d projects are pending, want one: %v", len(pending), pending)
	}
}

func TestMarkSMTPSettingsAppliedKeepsAHigherRevision(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "smtp-race")

	if _, err := s.SetSMTPGeneration(ctx, "generation-1"); err != nil {
		t.Fatalf("SetSMTPGeneration: %v", err)
	}
	revision, _, err := s.SMTPRevisions(ctx, project.Ref)
	if err != nil {
		t.Fatalf("SMTPRevisions: %v", err)
	}
	if _, err := s.SetSMTPGeneration(ctx, "generation-2"); err != nil {
		t.Fatalf("SetSMTPGeneration with a new one: %v", err)
	}

	// A pass that read the older revision and applied it must not put the row
	// back: the newer one stays pending.
	if err := s.MarkSMTPSettingsApplied(ctx, project.Ref, revision); err != nil {
		t.Fatalf("MarkSMTPSettingsApplied: %v", err)
	}
	now, applied, err := s.SMTPRevisions(ctx, project.Ref)
	if err != nil {
		t.Fatalf("SMTPRevisions: %v", err)
	}
	if applied >= now {
		t.Errorf("applied %d is not behind revision %d: a change was marked applied that was not", applied, now)
	}
}

func TestSMTPRevisionsOfAnUnknownProject(t *testing.T) {
	s := open(t)
	if _, _, err := s.SMTPRevisions(context.Background(), "cccccccccccccccccccc"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("SMTPRevisions of an unknown ref = %v, want ErrNotFound", err)
	}
}

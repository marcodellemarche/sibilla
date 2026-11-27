package store_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"sibilla/internal/store"
)

func TestAddSiteDomainGivesTheHostToOneProjectOnly(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	first := healthyProject(t, s, f, "first")
	second := healthyProject(t, s, f, "second")

	domain, err := s.AddSiteDomain(ctx, f.actor, first.Ref, "app.example.com")
	if err != nil {
		t.Fatalf("add the domain: %v", err)
	}
	if domain.Host != "app.example.com" || domain.ProjectRef != first.Ref {
		t.Errorf("domain = %+v, want app.example.com of %s", domain, first.Ref)
	}

	_, err = s.AddSiteDomain(ctx, f.actor, first.Ref, "app.example.com")
	if !errors.Is(err, store.ErrDomainTaken) {
		t.Errorf("the same host again on the same project = %v, want ErrDomainTaken", err)
	}
	_, err = s.AddSiteDomain(ctx, f.actor, second.Ref, "app.example.com")
	if !errors.Is(err, store.ErrDomainTaken) {
		t.Fatalf("the same host on another project = %v, want ErrDomainTaken", err)
	}
	var refusal *store.Refusal
	if !errors.As(err, &refusal) || refusal.Message != "app.example.com is a domain of another project" {
		t.Errorf("the refusal = %v, want the sentence a person reads", err)
	}

	ref, err := s.SiteDomainProject(ctx, "app.example.com")
	if err != nil || ref != first.Ref {
		t.Errorf("SiteDomainProject = %q, %v, want %s", ref, err, first.Ref)
	}
	if _, err := s.SiteDomainProject(ctx, "other.example.com"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an unknown host = %v, want ErrNotFound", err)
	}
}

func TestAddSiteDomainStopsAtTheLimit(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "many")

	for i := range store.SiteDomainLimit {
		if _, err := s.AddSiteDomain(ctx, f.actor, project.Ref, fmt.Sprintf("app%d.example.com", i)); err != nil {
			t.Fatalf("add domain %d: %v", i, err)
		}
	}
	if _, err := s.AddSiteDomain(ctx, f.actor, project.Ref, "one-more.example.com"); !errors.Is(err, store.ErrDomainLimit) {
		t.Fatalf("one domain over the limit = %v, want ErrDomainLimit", err)
	}

	if err := s.RemoveSiteDomain(ctx, f.actor, project.Ref, "app0.example.com"); err != nil {
		t.Fatalf("remove a domain: %v", err)
	}
	if _, err := s.AddSiteDomain(ctx, f.actor, project.Ref, "one-more.example.com"); err != nil {
		t.Errorf("a domain after one was removed: %v", err)
	}
}

func TestAddSiteDomainRefusesAProjectThatIsNotHealthy(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{
		OrganizationID: f.org.ID, Name: "coming", Region: "eu-west",
	})
	if err != nil {
		t.Fatalf("create the project: %v", err)
	}
	if _, err := s.AddSiteDomain(ctx, f.actor, project.Ref, "app.example.com"); !errors.Is(err, store.ErrProjectNotHealthy) {
		t.Errorf("a domain on a creating project = %v, want ErrProjectNotHealthy", err)
	}
}

func TestAddSiteDomainRefusesSomeoneOutsideTheOrganization(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "theirs")
	stranger, err := s.CreateUser(ctx, store.SystemActor, "stranger@example.com")
	if err != nil {
		t.Fatalf("create the stranger: %v", err)
	}
	actor := store.Actor{UserID: stranger.ID}
	if _, err := s.AddSiteDomain(ctx, actor, project.Ref, "app.example.com"); !errors.Is(err, store.ErrNotMember) {
		t.Errorf("add as a stranger = %v, want ErrNotMember", err)
	}
	if err := s.RemoveSiteDomain(ctx, actor, project.Ref, "app.example.com"); !errors.Is(err, store.ErrNotMember) {
		t.Errorf("remove as a stranger = %v, want ErrNotMember", err)
	}
}

func TestRemoveSiteDomainOfAnotherProjectIsNotFound(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	first := healthyProject(t, s, f, "first")
	second := healthyProject(t, s, f, "second")
	if _, err := s.AddSiteDomain(ctx, f.actor, first.Ref, "app.example.com"); err != nil {
		t.Fatalf("add the domain: %v", err)
	}
	if err := s.RemoveSiteDomain(ctx, f.actor, second.Ref, "app.example.com"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("remove through the other project = %v, want ErrNotFound", err)
	}
	if ref, err := s.SiteDomainProject(ctx, "app.example.com"); err != nil || ref != first.Ref {
		t.Errorf("the domain after the refusal = %q, %v, want it still on %s", ref, err, first.Ref)
	}
}

func TestSiteDomainChangesAreAudited(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "audited")
	if _, err := s.AddSiteDomain(ctx, f.actor, project.Ref, "app.example.com"); err != nil {
		t.Fatalf("add the domain: %v", err)
	}
	if err := s.RemoveSiteDomain(ctx, f.actor, project.Ref, "app.example.com"); err != nil {
		t.Fatalf("remove the domain: %v", err)
	}
	events, err := s.AuditEventsForOrganization(ctx, f.org.ID)
	if err != nil {
		t.Fatalf("read the audit log: %v", err)
	}
	seen := map[string]bool{}
	for _, event := range events {
		if event.Action == "site.domain_added" || event.Action == "site.domain_removed" {
			if event.Details["host"] != "app.example.com" {
				t.Errorf("%s details = %v, want the host", event.Action, event.Details)
			}
			if event.ActorUserID == nil || *event.ActorUserID != f.user.ID {
				t.Errorf("%s actor = %v, want the owner", event.Action, event.ActorUserID)
			}
			seen[event.Action] = true
		}
	}
	if !seen["site.domain_added"] || !seen["site.domain_removed"] {
		t.Errorf("audit events = %v, want both changes", seen)
	}
}

func TestDeletingAProjectFreesItsDomains(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	gone := healthyProject(t, s, f, "gone")
	kept := healthyProject(t, s, f, "kept")
	if _, err := s.AddSiteDomain(ctx, f.actor, gone.Ref, "app.example.com"); err != nil {
		t.Fatalf("add the domain: %v", err)
	}
	if _, err := s.AddSiteDomain(ctx, f.actor, kept.Ref, "kept.example.com"); err != nil {
		t.Fatalf("add the other domain: %v", err)
	}

	if _, err := s.SetProjectStatus(ctx, f.actor, gone.Ref, store.ProjectDeleting); err != nil {
		t.Fatalf("move to deleting: %v", err)
	}
	served, err := s.ServedSiteDomains(ctx)
	if err != nil {
		t.Fatalf("list the served domains: %v", err)
	}
	if len(served) != 1 || served[0].Host != "kept.example.com" {
		t.Errorf("served while deleting = %+v, want only kept.example.com", served)
	}

	if _, err := s.MarkProjectDeleted(ctx, f.actor, gone.Ref); err != nil {
		t.Fatalf("mark deleted: %v", err)
	}
	if _, err := s.SiteDomainProject(ctx, "app.example.com"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the domain of a deleted project = %v, want ErrNotFound", err)
	}
	if _, err := s.AddSiteDomain(ctx, f.actor, kept.Ref, "app.example.com"); err != nil {
		t.Errorf("the freed host on another project: %v", err)
	}
}

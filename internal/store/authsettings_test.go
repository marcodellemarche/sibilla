package store_test

// A project's auth URL settings: kept per project, revisioned on every change,
// and applied by whoever moves the applied revision.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"sibilla/internal/store"
)

func TestProjectAuthSettingsStartEmpty(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{
		OrganizationID: f.org.ID, Name: "auth", Region: "local",
	})
	if err != nil {
		t.Fatalf("create the project: %v", err)
	}

	settings, err := s.ProjectAuthSettings(ctx, project.Ref)
	if err != nil {
		t.Fatalf("read the settings: %v", err)
	}
	// Nothing stored: the platform fills in the project's own URL for both.
	if settings.SiteURL != nil || settings.URIAllowList != nil {
		t.Errorf("a new project has %+v, want no stored settings", settings)
	}
	if settings.Revision != 0 || settings.AppliedRevision != 0 || settings.Pending() {
		t.Errorf("a new project is at revision %d applied %d, pending %v",
			settings.Revision, settings.AppliedRevision, settings.Pending())
	}

	if _, err := s.ProjectAuthSettings(ctx, "cccccccccccccccccccc"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an unknown ref = %v, want ErrNotFound", err)
	}
}

func TestProjectAuthSettingsBumpTheRevision(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "auth-rev")

	first, err := s.SetProjectAuthSettings(ctx, f.actor, project.Ref, store.ProjectAuthSettingsParams{
		SiteURL: "https://app.example.test", URIAllowList: "https://app.example.test/**",
	})
	if err != nil {
		t.Fatalf("write the settings: %v", err)
	}
	if first.Revision != 1 || first.AppliedRevision != 0 || !first.Pending() {
		t.Fatalf("after the first write: revision %d applied %d", first.Revision, first.AppliedRevision)
	}
	if first.SiteURL == nil || *first.SiteURL != "https://app.example.test" {
		t.Errorf("site_url = %v", first.SiteURL)
	}

	second, err := s.SetProjectAuthSettings(ctx, f.actor, project.Ref, store.ProjectAuthSettingsParams{
		SiteURL: "https://other.example.test", URIAllowList: "",
	})
	if err != nil {
		t.Fatalf("write the settings again: %v", err)
	}
	if second.Revision != 2 {
		t.Errorf("revision = %d after the second write, want 2", second.Revision)
	}
	// An empty list is a real setting: only the site URL may finish a sign-in.
	if second.URIAllowList == nil || *second.URIAllowList != "" {
		t.Errorf("uri_allow_list = %v, want the empty string the caller set", second.URIAllowList)
	}

	// The audit rows name the fields, never their values.
	events, err := s.AuditEventsForOrganization(ctx, f.org.ID)
	if err != nil {
		t.Fatalf("read the audit log: %v", err)
	}
	var changes int
	for _, event := range events {
		if event.Action != "project.auth_settings_changed" {
			continue
		}
		changes++
		serialized, err := json.Marshal(event.Details)
		if err != nil {
			t.Fatalf("marshal the audit details: %v", err)
		}
		if strings.Contains(string(serialized), "example.test") {
			t.Errorf("the audit event carries a value: %s", serialized)
		}
		if fields, ok := event.Details["fields"].([]any); !ok || len(fields) == 0 {
			t.Errorf("the audit event names no field: %s", serialized)
		}
		if event.ProjectRef == nil || *event.ProjectRef != project.Ref {
			t.Errorf("the audit event names %v", event.ProjectRef)
		}
	}
	if changes != 2 {
		t.Errorf("the audit log holds %d auth settings changes, want 2", changes)
	}
}

func TestProjectAuthSettingsRefuseAnEmptySiteURL(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "auth-empty")

	if _, err := s.SetProjectAuthSettings(ctx, f.actor, project.Ref, store.ProjectAuthSettingsParams{
		SiteURL: "  ", URIAllowList: "https://app.example.test/**",
	}); !errors.Is(err, store.ErrInvalidInput) {
		t.Errorf("an empty site_url = %v, want ErrInvalidInput", err)
	}
}

func TestProjectAuthSettingsNeedTheProjectOrganization(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "auth-member")

	other, err := s.CreateUser(ctx, store.SystemActor, "outsider@example.com")
	if err != nil {
		t.Fatalf("create the outsider: %v", err)
	}
	if _, err := s.SetProjectAuthSettings(ctx, store.Actor{UserID: other.ID}, project.Ref,
		store.ProjectAuthSettingsParams{SiteURL: "https://app.example.test"}); !errors.Is(err, store.ErrNotMember) {
		t.Errorf("an outsider writing the settings = %v, want ErrNotMember", err)
	}
}

func TestPendingAuthSettingsFollowTheAppliedRevision(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "auth-pending")

	if pending, err := s.ProjectsWithPendingAuthSettings(ctx); err != nil || len(pending) != 0 {
		t.Fatalf("a project nobody changed is pending: %+v, %v", pending, err)
	}

	written, err := s.SetProjectAuthSettings(ctx, f.actor, project.Ref, store.ProjectAuthSettingsParams{
		SiteURL: "https://app.example.test", URIAllowList: "https://app.example.test/**",
	})
	if err != nil {
		t.Fatalf("write the settings: %v", err)
	}
	pending, err := s.ProjectsWithPendingAuthSettings(ctx)
	if err != nil {
		t.Fatalf("list the pending projects: %v", err)
	}
	if len(pending) != 1 || pending[0].Ref != project.Ref {
		t.Fatalf("pending = %+v, want the one project", pending)
	}

	// Marking a revision applied takes it off the list, and marking an older
	// one does not move the row back.
	if _, err := s.MarkAuthSettingsApplied(ctx, project.Ref, written.Revision); err != nil {
		t.Fatalf("mark applied: %v", err)
	}
	if pending, err := s.ProjectsWithPendingAuthSettings(ctx); err != nil || len(pending) != 0 {
		t.Errorf("still pending after applying: %+v, %v", pending, err)
	}
	again, err := s.MarkAuthSettingsApplied(ctx, project.Ref, written.Revision-1)
	if err != nil {
		t.Fatalf("mark an older revision: %v", err)
	}
	if again.AppliedRevision != written.Revision {
		t.Errorf("applied = %d after marking an older revision, want %d", again.AppliedRevision, written.Revision)
	}

	// A project that is not healthy is not the reconciler's work, even with a
	// newer revision waiting: the install carries the settings itself.
	creating, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{
		OrganizationID: f.org.ID, Name: "auth-creating", Region: "local",
	})
	if err != nil {
		t.Fatalf("create the second project: %v", err)
	}
	if _, err := s.SetProjectAuthSettings(ctx, f.actor, creating.Ref, store.ProjectAuthSettingsParams{
		SiteURL: "https://app.example.test",
	}); err != nil {
		t.Fatalf("write the settings of the creating project: %v", err)
	}
	pending, err = s.ProjectsWithPendingAuthSettings(ctx)
	if err != nil {
		t.Fatalf("list the pending projects: %v", err)
	}
	if len(pending) != 0 {
		t.Errorf("a project that is still creating is pending: %+v", pending)
	}
}

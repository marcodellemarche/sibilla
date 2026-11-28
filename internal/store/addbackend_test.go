package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"sibilla/internal/store"
)

// A backend added to a project that had none (decision 0026): the row starts
// over as a new project's would, inside the organization's quota.

func TestAddBackendStartsTheRowOver(t *testing.T) {
	s, url := openWithURL(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := siteOnlyProject(t, s, f, "site")

	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()

	// Everything that moved while the project had no backend, and a leftover
	// sync token row.
	for _, statement := range []string{
		"update projects set auth_revision = 4, auth_applied_revision = 1, smtp_revision = 3 where ref = $1",
		"update platform_revision set revision = 7 where $1 <> ''",
	} {
		if _, err := conn.Exec(ctx, statement, project.Ref); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	if _, err := s.EnsureSyncToken(ctx, project.Ref, store.SyncTokenDigest("sbsync_old")); err != nil {
		t.Fatalf("keep a sync token: %v", err)
	}

	before := time.Now().Add(-time.Second)
	added, err := s.AddBackend(ctx, f.actor, project.Ref)
	if err != nil {
		t.Fatalf("AddBackend: %v", err)
	}
	if added.Status != store.ProjectCreating || added.BackendRequestedAt == nil || added.BackendRequestedAt.Before(before) {
		t.Errorf("added = %s at %v, want creating from now", added.Status, added.BackendRequestedAt)
	}
	if shown, _ := s.ProjectByRef(ctx, project.Ref); shown.BackendRequestedAt == nil || !shown.BackendRequestedAt.Equal(*added.BackendRequestedAt) {
		t.Errorf("the row's backend_requested_at = %v, want %v", shown.BackendRequestedAt, added.BackendRequestedAt)
	}

	var authApplied, smtpApplied, platformApplied, generation int
	if err := conn.QueryRow(ctx,
		`select auth_applied_revision, smtp_applied_revision, platform_applied_revision, backend_generation
		 from projects where ref = $1`, project.Ref).
		Scan(&authApplied, &smtpApplied, &platformApplied, &generation); err != nil {
		t.Fatalf("read the row: %v", err)
	}
	if authApplied != 4 || smtpApplied != 3 || platformApplied != 7 || generation != 1 {
		t.Errorf("applied auth %d, mail %d, platform %d, generation %d, want 4, 3, 7, 1",
			authApplied, smtpApplied, platformApplied, generation)
	}

	if _, err := s.SyncTokenHash(ctx, project.Ref); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the old sync token = %v, want it gone", err)
	}
	digest := store.SyncTokenDigest("sbsync_new")
	if kept, err := s.EnsureSyncToken(ctx, project.Ref, digest); err != nil || kept != digest {
		t.Errorf("the new backend's token = %q, %v, want its own digest", kept, err)
	}

	events, err := s.AuditEventsForOrganization(ctx, f.org.ID)
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	found := false
	for _, event := range events {
		if event.Action == "project.backend_added" {
			found = true
			if event.Details["generation"] != float64(1) {
				t.Errorf("the audit event's generation = %v, want 1", event.Details["generation"])
			}
		}
	}
	if !found {
		t.Error("no project.backend_added event")
	}

	served, err := s.ServedSites(ctx)
	if err != nil || len(served) != 1 || served[0] != (store.ServedSite{Ref: project.Ref, BackendAdded: true}) {
		t.Errorf("served sites = %+v, %v, want the project's with its backend added", served, err)
	}
}

func TestAddBackendNeedsAProjectWithNoBackend(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	withBackend, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{
		OrganizationID: f.org.ID, Name: "backend", Region: "eu-west",
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := s.AddBackend(ctx, f.actor, withBackend.Ref); !errors.Is(err, store.ErrInvalidTransition) {
		t.Errorf("an add to a creating project = %v, want ErrInvalidTransition", err)
	}

	site := siteOnlyProject(t, s, f, "site")
	if _, err := s.AddBackend(ctx, f.actor, site.Ref); err != nil {
		t.Fatalf("the first add: %v", err)
	}
	if _, err := s.AddBackend(ctx, f.actor, site.Ref); !errors.Is(err, store.ErrInvalidTransition) {
		t.Errorf("a second add = %v, want ErrInvalidTransition", err)
	}

	other := newFixtureFor(t, s, "other@example.com", "other", 3)
	stranger := siteOnlyProject(t, s, f, "stranger's")
	if _, err := s.AddBackend(ctx, other.actor, stranger.Ref); !errors.Is(err, store.ErrNotMember) {
		t.Errorf("an add by a non-member = %v, want ErrNotMember", err)
	}
	if _, err := s.AddBackend(ctx, f.actor, "nosuchprojectnosuchp"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an add to an unknown ref = %v, want ErrNotFound", err)
	}
}

func TestAddBackendCountsAgainstTheQuota(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 1)
	first := siteOnlyProject(t, s, f, "first")
	second := siteOnlyProject(t, s, f, "second")

	if _, err := s.AddBackend(ctx, f.actor, first.Ref); err != nil {
		t.Fatalf("the add within the quota: %v", err)
	}
	if _, err := s.AddBackend(ctx, f.actor, second.Ref); !errors.Is(err, store.ErrQuotaExceeded) {
		t.Errorf("an add past the quota = %v, want ErrQuotaExceeded", err)
	}
	if project, _ := s.ProjectByRef(ctx, second.Ref); project.Status != store.ProjectNoBackend {
		t.Errorf("the refused project is %s, want no_backend", project.Status)
	}
}

// A project created with its backend is its first generation, one created
// without is at none until the add.
func TestTheBackendGenerationStartsWithTheCreate(t *testing.T) {
	s, url := openWithURL(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	withBackend, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{
		OrganizationID: f.org.ID, Name: "backend", Region: "eu-west",
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	site := siteOnlyProject(t, s, f, "site")

	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	for ref, want := range map[string]int{withBackend.Ref: 1, site.Ref: 0} {
		var generation int
		var requested *time.Time
		if err := conn.QueryRow(ctx, "select backend_generation, backend_requested_at from projects where ref = $1", ref).
			Scan(&generation, &requested); err != nil {
			t.Fatalf("read %s: %v", ref, err)
		}
		if generation != want || requested != nil {
			t.Errorf("%s: generation %d, requested at %v, want %d and never", ref, generation, requested, want)
		}
	}
}

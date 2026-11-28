package store_test

import (
	"context"
	"errors"
	"testing"

	"sibilla/internal/store"
)

// Projects that are only a site (decision 0026): they rest in no_backend, do
// not count against max_projects, and their site works like any other's.

func siteOnlyProject(t *testing.T, s *store.Store, f fixture, name string) store.Project {
	t.Helper()
	project, err := s.CreateProject(context.Background(), f.actor, store.CreateProjectParams{
		OrganizationID: f.org.ID, Name: name, Region: "eu-west", NoBackend: true,
	})
	if err != nil {
		t.Fatalf("create the project %s without a backend: %v", name, err)
	}
	return project
}

func TestCreateProjectWithoutABackendRestsInNoBackend(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := siteOnlyProject(t, s, f, "site")
	if project.Status != store.ProjectNoBackend {
		t.Fatalf("status = %s, want no_backend", project.Status)
	}

	// The reconciler lists only what it works on, and never this one.
	working, err := s.ProjectsByStatus(ctx, store.ProjectCreating, store.ProjectDeleting, store.ProjectHealthy)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(working) != 0 {
		t.Errorf("the project is listed as %+v", working)
	}
	pending, err := s.ProjectsWithPendingSettings(ctx)
	if err != nil {
		t.Fatalf("list the pending settings: %v", err)
	}
	if len(pending) != 0 {
		t.Errorf("a project without a backend has pending settings: %+v", pending)
	}
}

func TestTheQuotaCountsBackends(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 1)

	// Sites before a backend do not take its place.
	siteOnlyProject(t, s, f, "site one")
	siteOnlyProject(t, s, f, "site two")
	params := store.CreateProjectParams{OrganizationID: f.org.ID, Name: "backend", Region: "eu-west"}
	if _, err := s.CreateProject(ctx, f.actor, params); err != nil {
		t.Fatalf("the one backend with two sites around: %v", err)
	}

	params.Name = "another backend"
	if _, err := s.CreateProject(ctx, f.actor, params); !errors.Is(err, store.ErrQuotaExceeded) {
		t.Fatalf("a second backend = %v, want ErrQuotaExceeded", err)
	}
	// At the quota, a project without a backend is still made.
	siteOnlyProject(t, s, f, "site three")
}

func TestANoBackendProjectOnlyGoesToDeleting(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := siteOnlyProject(t, s, f, "site")

	for _, status := range []store.ProjectStatus{
		store.ProjectHealthy, store.ProjectFailed, store.ProjectUpgrading, store.ProjectRemovingBackend, store.ProjectDeleted,
	} {
		if _, err := s.SetProjectStatus(ctx, f.actor, project.Ref, status); !errors.Is(err, store.ErrInvalidTransition) {
			t.Errorf("no_backend -> %s: err = %v, want ErrInvalidTransition", status, err)
		}
	}
	deleted := deleteProject(t, s, f.actor, project.Ref)
	if deleted.Status != store.ProjectDeleted {
		t.Errorf("status = %s, want deleted", deleted.Status)
	}
}

func TestTheStatusesSayWhetherThereIsABackend(t *testing.T) {
	for status, want := range map[store.ProjectStatus][2]bool{
		store.ProjectCreating:        {true, false},
		store.ProjectHealthy:         {true, false},
		store.ProjectFailed:          {true, false},
		store.ProjectUpgrading:       {true, false},
		store.ProjectNoBackend:       {false, false},
		store.ProjectRemovingBackend: {false, false},
		store.ProjectDeleting:        {true, true},
		store.ProjectDeleted:         {true, true},
	} {
		if got := [2]bool{status.HasBackend(), status.GoingAway()}; got != want {
			t.Errorf("%s: HasBackend, GoingAway = %v, want %v", status, got, want)
		}
	}
}

// The site does not wait for the backend: a project that has none, or whose
// backend is still coming up, deploys, rolls back and gains a domain.
func TestTheSiteWorksWithoutAHealthyBackend(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	creating, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{
		OrganizationID: f.org.ID, Name: "coming", Region: "eu-west",
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	for i, project := range []store.Project{siteOnlyProject(t, s, f, "site"), creating} {
		deploySite(t, s, f.actor, project.Ref, map[string]string{"index.html": "one"})
		deploySite(t, s, f.actor, project.Ref, map[string]string{"index.html": "two"})
		if _, err := s.RollbackSite(ctx, f.actor, project.Ref, 1); err != nil {
			t.Errorf("%s: rollback: %v", project.Status, err)
		}
		host := []string{"site.example.com", "coming.example.com"}[i]
		if _, err := s.AddSiteDomain(ctx, f.actor, project.Ref, host); err != nil {
			t.Errorf("%s: add a domain: %v", project.Status, err)
		}
		live, err := s.LiveSiteFor(ctx, project.Ref)
		if err != nil || live.Deploy != 1 {
			t.Errorf("%s: live site = %+v, %v, want deploy 1", project.Status, live, err)
		}
	}
}

// A deleted project without a backend leaves none of its site behind.
func TestDeletingANoBackendProjectRemovesItsSite(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := siteOnlyProject(t, s, f, "site")
	deploySite(t, s, f.actor, project.Ref, map[string]string{"index.html": "one"})
	if _, err := s.AddSiteDomain(ctx, f.actor, project.Ref, "app.example.com"); err != nil {
		t.Fatalf("add a domain: %v", err)
	}

	deleteProject(t, s, f.actor, project.Ref)
	if _, err := s.LiveSiteFor(ctx, project.Ref); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the deleted project's site = %v, want ErrNotFound", err)
	}
	if _, err := s.SiteDomainProject(ctx, "app.example.com"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the deleted project's domain = %v, want ErrNotFound", err)
	}
	served, err := s.ServedSites(ctx)
	if err != nil {
		t.Fatalf("served sites: %v", err)
	}
	if len(served) != 0 {
		t.Errorf("served sites = %+v, want none", served)
	}
}

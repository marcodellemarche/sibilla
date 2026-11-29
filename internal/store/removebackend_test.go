package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"

	"sibilla/internal/store"
)

// Removing a backend (decision 0026): the stack's rows go, the project and its
// site stay, and a removal that keeps a copy never finishes without it.

func auditActions(t *testing.T, s *store.Store, f fixture) map[string]map[string]any {
	t.Helper()
	events, err := s.AuditEventsForOrganization(context.Background(), f.org.ID)
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	actions := map[string]map[string]any{}
	for _, event := range events {
		actions[event.Action] = event.Details
	}
	return actions
}

func TestRemoveBackendKeepsTheProjectAndDropsTheStacksRows(t *testing.T) {
	s, url := openWithURL(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "app")
	if _, err := s.CreateFunctionBundle(ctx, f.actor, project.Ref, store.FunctionBundle{
		Slug: "hello", Name: "hello", Body: eszipBody("one"),
	}); err != nil {
		t.Fatalf("deploy a function: %v", err)
	}
	if _, err := s.EnsureSyncToken(ctx, project.Ref, store.SyncTokenDigest("sbsync_one")); err != nil {
		t.Fatalf("keep a sync token: %v", err)
	}

	removing, removal, err := s.RemoveBackend(ctx, f.actor, project.Ref, true)
	if err != nil {
		t.Fatalf("RemoveBackend: %v", err)
	}
	if removing.Status != store.ProjectRemovingBackend || !removal.Copy || removal.Generation != 1 {
		t.Fatalf("the removal = %s, %+v, want removing_backend with a copy of generation 1", removing.Status, removal)
	}
	read, err := s.BackendRemovalOf(ctx, project.Ref)
	if err != nil || !read.Copy || read.ClosedAt != nil || read.Generation != 1 {
		t.Fatalf("BackendRemovalOf = %+v, %v, want a copy not closed yet", read, err)
	}

	if _, err := s.FinishBackendRemoval(ctx, project.Ref); !errors.Is(err, store.ErrNoFinalCopy) {
		t.Fatalf("a finish before the copy = %v, want ErrNoFinalCopy", err)
	}
	if shown, _ := s.ProjectByRef(ctx, project.Ref); shown.Status != store.ProjectRemovingBackend {
		t.Fatalf("after a refused finish the project is %s", shown.Status)
	}

	if err := s.MarkBackendClosed(ctx, project.Ref, map[string]any{"segment": "000000010000000000000003"}); err != nil {
		t.Fatalf("MarkBackendClosed: %v", err)
	}
	if read, _ := s.BackendRemovalOf(ctx, project.Ref); read.ClosedAt == nil {
		t.Error("the closed copy is not recorded")
	}
	finished, err := s.FinishBackendRemoval(ctx, project.Ref)
	if err != nil {
		t.Fatalf("FinishBackendRemoval: %v", err)
	}
	if finished.Status != store.ProjectNoBackend {
		t.Errorf("the finished project is %s, want no_backend", finished.Status)
	}

	functions, err := s.FunctionsForProject(ctx, project.Ref)
	if err != nil || len(functions) != 0 {
		t.Errorf("live functions after the removal = %+v, %v, want none", functions, err)
	}
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	var status string
	var version int
	if err := conn.QueryRow(ctx, "select status, version from project_functions where project_ref = $1 and slug = 'hello'", project.Ref).
		Scan(&status, &version); err != nil || status != string(store.FunctionRemoved) || version != 1 {
		t.Errorf("the function's row = %s, version %d, %v, want it kept as REMOVED", status, version, err)
	}
	if _, err := s.FunctionBody(ctx, project.Ref, "hello"); err == nil {
		t.Error("the function's code is still there")
	}
	if _, err := s.SyncTokenHash(ctx, project.Ref); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the sync token = %v, want it gone", err)
	}

	actions := auditActions(t, s, f)
	if details := actions["project.backend_closed"]; details == nil || details["segment"] != "000000010000000000000003" || details["generation"] != float64(1) {
		t.Errorf("project.backend_closed = %v", details)
	}
	if details := actions["project.backend_removed"]; details == nil || details["copy"] != true || details["functions_removed"] != float64(1) {
		t.Errorf("project.backend_removed = %v", details)
	}

	// The next backend is the second one, and so writes an archive of its own.
	added, err := s.AddBackend(ctx, f.actor, project.Ref)
	if err != nil || added.BackendGeneration != 2 {
		t.Errorf("the next add = generation %d, %v, want 2", added.BackendGeneration, err)
	}
}

// Only a backend that was healthy holds its owner's data; one coming up or
// failed is removed without a copy even with backups on, and an install
// without backups keeps none.
func TestRemoveBackendTakesACopyOfAHealthyBackendWithBackupsOnly(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 5)

	healthy := healthyProject(t, s, f, "healthy")
	if _, removal, err := s.RemoveBackend(ctx, f.actor, healthy.Ref, false); err != nil || removal.Copy {
		t.Errorf("a healthy backend without backups = %+v, %v, want no copy", removal, err)
	}
	if _, err := s.FinishBackendRemoval(ctx, healthy.Ref); err != nil {
		t.Errorf("a removal without a copy does not finish: %v", err)
	}

	creating, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{OrganizationID: f.org.ID, Name: "creating", Region: "eu-west"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, removal, err := s.RemoveBackend(ctx, f.actor, creating.Ref, true); err != nil || removal.Copy {
		t.Errorf("a backend coming up = %+v, %v, want no copy", removal, err)
	}

	failed, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{OrganizationID: f.org.ID, Name: "failed", Region: "eu-west"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := s.SetProjectStatus(ctx, store.SystemActor, failed.Ref, store.ProjectFailed); err != nil {
		t.Fatalf("fail it: %v", err)
	}
	if _, removal, err := s.RemoveBackend(ctx, f.actor, failed.Ref, true); err != nil || removal.Copy {
		t.Errorf("a failed backend = %+v, %v, want no copy", removal, err)
	}
}

func TestRemoveBackendNeedsABackend(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)

	site := siteOnlyProject(t, s, f, "site")
	if _, _, err := s.RemoveBackend(ctx, f.actor, site.Ref, true); !errors.Is(err, store.ErrInvalidTransition) {
		t.Errorf("a removal from no_backend = %v, want ErrInvalidTransition", err)
	}
	healthy := healthyProject(t, s, f, "healthy")
	if _, _, err := s.RemoveBackend(ctx, f.actor, healthy.Ref, true); err != nil {
		t.Fatalf("the first removal: %v", err)
	}
	if _, _, err := s.RemoveBackend(ctx, f.actor, healthy.Ref, true); !errors.Is(err, store.ErrInvalidTransition) {
		t.Errorf("a second removal = %v, want ErrInvalidTransition", err)
	}
	// A create that finishes after the removal began loses the race.
	if _, err := s.SetProjectStatus(ctx, store.SystemActor, healthy.Ref, store.ProjectHealthy); !errors.Is(err, store.ErrInvalidTransition) {
		t.Errorf("removing_backend to healthy = %v, want ErrInvalidTransition", err)
	}

	deleting := healthyProject(t, s, f, "deleting")
	if _, err := s.SetProjectStatus(ctx, f.actor, deleting.Ref, store.ProjectDeleting); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, _, err := s.RemoveBackend(ctx, f.actor, deleting.Ref, true); !errors.Is(err, store.ErrInvalidTransition) {
		t.Errorf("a removal from deleting = %v, want ErrInvalidTransition", err)
	}

	other := newFixtureFor(t, s, "other@example.com", "other", 3)
	stranger := healthyProject(t, s, f, "stranger's")
	if _, _, err := s.RemoveBackend(ctx, other.actor, stranger.Ref, true); !errors.Is(err, store.ErrNotMember) {
		t.Errorf("a removal by a non-member = %v, want ErrNotMember", err)
	}
}

// A delete during a removal wins: the removal's last step finds the project
// going away and leaves it to the delete.
func TestADeleteDuringARemovalWins(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "app")
	if _, _, err := s.RemoveBackend(ctx, f.actor, project.Ref, false); err != nil {
		t.Fatalf("RemoveBackend: %v", err)
	}
	if _, err := s.SetProjectStatus(ctx, f.actor, project.Ref, store.ProjectDeleting); err != nil {
		t.Fatalf("delete during the removal: %v", err)
	}
	if _, err := s.FinishBackendRemoval(ctx, project.Ref); !errors.Is(err, store.ErrInvalidTransition) {
		t.Errorf("the finish of a deleted project = %v, want ErrInvalidTransition", err)
	}
	if shown, _ := s.ProjectByRef(ctx, project.Ref); shown.Status != store.ProjectDeleting {
		t.Errorf("the project is %s, want deleting", shown.Status)
	}
}

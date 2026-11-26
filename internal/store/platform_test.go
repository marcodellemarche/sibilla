package store_test

// The platform's own generation: the same one is a no-op, a new one moves every
// live project, and a project that is not live is not moved.

import (
	"context"
	"errors"
	"testing"

	"sibilla/internal/store"
)

func TestPlatformGenerationMovesEveryLiveProjectOnce(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	healthy := healthyProject(t, s, f, "platform")
	deleted := healthyProject(t, s, f, "platform-deleted")
	if _, err := s.SetProjectStatus(ctx, store.SystemActor, deleted.Ref, store.ProjectDeleting); err != nil {
		t.Fatalf("move the project to deleting: %v", err)
	}
	if _, err := s.MarkProjectDeleted(ctx, store.SystemActor, deleted.Ref); err != nil {
		t.Fatalf("mark the project deleted: %v", err)
	}

	changed, err := s.SetPlatformGeneration(ctx, "generation-1")
	if err != nil {
		t.Fatalf("SetPlatformGeneration: %v", err)
	}
	if !changed {
		t.Fatal("the first generation said it changed nothing")
	}
	revision, applied, err := s.PlatformRevision(ctx, healthy.Ref)
	if err != nil {
		t.Fatalf("PlatformRevision: %v", err)
	}
	if revision != 1 || applied != 0 {
		t.Fatalf("the project is at revision %d applied %d, want 1 and 0", revision, applied)
	}
	if revision, err := s.CurrentPlatformRevision(ctx); err != nil || revision != 1 {
		t.Fatalf("CurrentPlatformRevision = %d, %v, want 1", revision, err)
	}

	// A deleted project is not moved: nobody brings it forward.
	if _, applied, err := s.PlatformRevision(ctx, deleted.Ref); err != nil {
		t.Fatalf("PlatformRevision of the deleted project: %v", err)
	} else if applied != 0 {
		t.Errorf("the deleted project was moved: applied %d", applied)
	}

	if err := s.MarkPlatformApplied(ctx, healthy.Ref, revision); err != nil {
		t.Fatalf("MarkPlatformApplied: %v", err)
	}
	pending, err := s.ProjectsWithPendingSettings(ctx)
	if err != nil {
		t.Fatalf("ProjectsWithPendingSettings: %v", err)
	}
	if len(pending) != 0 {
		t.Errorf("the project is still pending: %v", pending)
	}

	// The same generation again is a no-op: an API restarting must not roll
	// every project's functions.
	changed, err = s.SetPlatformGeneration(ctx, "generation-1")
	if err != nil {
		t.Fatalf("SetPlatformGeneration again: %v", err)
	}
	if changed {
		t.Error("the same generation said it changed something")
	}
	if again, _, err := s.PlatformRevision(ctx, healthy.Ref); err != nil || again != revision {
		t.Errorf("the revision moved from %d to %d for the same generation (%v)", revision, again, err)
	}

	// A new one moves every live project again.
	changed, err = s.SetPlatformGeneration(ctx, "generation-2")
	if err != nil {
		t.Fatalf("SetPlatformGeneration with a new one: %v", err)
	}
	if !changed {
		t.Error("a new generation said it changed nothing")
	}
	after, appliedAfter, err := s.PlatformRevision(ctx, healthy.Ref)
	if err != nil {
		t.Fatalf("PlatformRevision after the new generation: %v", err)
	}
	if after != revision+1 || appliedAfter != revision {
		t.Errorf("the project is at revision %d applied %d, want %d and %d",
			after, appliedAfter, revision+1, revision)
	}
	pending, err = s.ProjectsWithPendingSettings(ctx)
	if err != nil {
		t.Fatalf("ProjectsWithPendingSettings: %v", err)
	}
	if len(pending) != 1 || pending[0].Ref != healthy.Ref {
		t.Errorf("the pending projects are %v, want %s", pending, healthy.Ref)
	}
}

func TestPlatformGenerationIsNeverEmpty(t *testing.T) {
	s := open(t)
	if _, err := s.SetPlatformGeneration(context.Background(), "  "); !errors.Is(err, store.ErrInvalidInput) {
		t.Errorf("SetPlatformGeneration(\"\") = %v, want ErrInvalidInput", err)
	}
}

// A project that is coming up is not behind the platform: it is installed with
// what the platform renders now.
func TestAProjectComingUpIsNotBehindThePlatform(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	if _, err := s.SetPlatformGeneration(ctx, "generation-1"); err != nil {
		t.Fatalf("SetPlatformGeneration: %v", err)
	}
	creating, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{
		OrganizationID: f.org.ID, Name: "platform-creating", Region: "local",
	})
	if err != nil {
		t.Fatalf("create the project: %v", err)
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

// A move that lands while an older revision is being applied does not put the
// row back.
func TestMarkPlatformAppliedKeepsAHigherRevision(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "platform-race")

	if _, err := s.SetPlatformGeneration(ctx, "generation-1"); err != nil {
		t.Fatalf("SetPlatformGeneration: %v", err)
	}
	revision, _, err := s.PlatformRevision(ctx, project.Ref)
	if err != nil {
		t.Fatalf("PlatformRevision: %v", err)
	}
	if _, err := s.SetPlatformGeneration(ctx, "generation-2"); err != nil {
		t.Fatalf("SetPlatformGeneration with a new one: %v", err)
	}
	if err := s.MarkPlatformApplied(ctx, project.Ref, revision); err != nil {
		t.Fatalf("MarkPlatformApplied: %v", err)
	}
	now, applied, err := s.PlatformRevision(ctx, project.Ref)
	if err != nil {
		t.Fatalf("PlatformRevision: %v", err)
	}
	if applied >= now {
		t.Errorf("applied %d is not behind revision %d: a move was marked applied that was not", applied, now)
	}
}

// The upgrade asks for this before it replaces the platform: a project coming
// up, going away, or behind on something the platform sets is a Helm run that
// replacing the API would interrupt.
func TestProjectsMoving(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	settled := healthyProject(t, s, f, "moving-settled")
	behind := healthyProject(t, s, f, "moving-behind")
	creating, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{
		OrganizationID: f.org.ID, Name: "moving-creating", Region: "local",
	})
	if err != nil {
		t.Fatalf("create the project: %v", err)
	}

	moving, err := s.ProjectsMoving(ctx)
	if err != nil {
		t.Fatalf("ProjectsMoving: %v", err)
	}
	if len(moving) != 1 || moving[0] != creating.Ref {
		t.Fatalf("the moving projects are %v, want the one coming up %s", moving, creating.Ref)
	}

	if _, err := s.SetProjectStatus(ctx, store.SystemActor, creating.Ref, store.ProjectHealthy); err != nil {
		t.Fatalf("move %s to healthy: %v", creating.Ref, err)
	}
	if _, err := s.SetPlatformGeneration(ctx, "generation-1"); err != nil {
		t.Fatalf("SetPlatformGeneration: %v", err)
	}
	moving, err = s.ProjectsMoving(ctx)
	if err != nil {
		t.Fatalf("ProjectsMoving: %v", err)
	}
	if len(moving) != 3 {
		t.Fatalf("the moving projects are %v, want all three behind the new generation", moving)
	}

	revision, err := s.CurrentPlatformRevision(ctx)
	if err != nil {
		t.Fatalf("CurrentPlatformRevision: %v", err)
	}
	for _, project := range []string{settled.Ref, behind.Ref, creating.Ref} {
		if err := s.MarkPlatformApplied(ctx, project, revision); err != nil {
			t.Fatalf("MarkPlatformApplied: %v", err)
		}
	}
	moving, err = s.ProjectsMoving(ctx)
	if err != nil {
		t.Fatalf("ProjectsMoving: %v", err)
	}
	if len(moving) != 0 {
		t.Errorf("the moving projects are %v, want none", moving)
	}
}

// A project made while the platform is at some revision is installed with what
// the platform renders now, so it is not behind it from its first second: a move
// right after coming up would restart the pods a person is already using.
func TestANewProjectIsNotBehindThePlatform(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	if _, err := s.SetPlatformGeneration(ctx, "generation-1"); err != nil {
		t.Fatalf("SetPlatformGeneration: %v", err)
	}
	fresh := healthyProject(t, s, f, "platform-fresh")

	revision, applied, err := s.PlatformRevision(ctx, fresh.Ref)
	if err != nil {
		t.Fatalf("PlatformRevision: %v", err)
	}
	if applied != revision {
		t.Errorf("a new project is at revision %d applied %d, so it would be moved as soon as it is up", revision, applied)
	}
	moving, err := s.ProjectsMoving(ctx)
	if err != nil {
		t.Fatalf("ProjectsMoving: %v", err)
	}
	for _, ref := range moving {
		if ref == fresh.Ref {
			t.Errorf("a project that has just come up is already moving: %v", moving)
		}
	}
}

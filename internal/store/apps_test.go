package store_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"sibilla/internal/store"
)

func deployImage(t *testing.T, s *store.Store, actor store.Actor, ref, image string) store.SiteDeploy {
	t.Helper()
	deploy, err := s.DeploySiteImage(context.Background(), actor, ref, store.ImageDeployInput{
		Image: image, ImageDigest: "example.com/app@sha256:" + strings.Repeat("a", 64), Port: 3000, MemoryMiB: 512,
	})
	if err != nil {
		t.Fatalf("deploy the image: %v", err)
	}
	return deploy
}

func siteState(t *testing.T, s *store.Store, ref string) (live, pending *int, deploys map[int]store.SiteDeploy) {
	t.Helper()
	site, err := s.ProjectSite(context.Background(), ref)
	if err != nil {
		t.Fatalf("read the site: %v", err)
	}
	deploys = map[int]store.SiteDeploy{}
	for _, deploy := range site.Deploys {
		deploys[deploy.Number] = deploy
	}
	return site.LiveDeploy, site.PendingDeploy, deploys
}

func number(value *int) int {
	if value == nil {
		return 0
	}
	return *value
}

func TestAnImageDeployWaitsUntilItsAppIsReady(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "app")

	deploySite(t, s, f.actor, project.Ref, map[string]string{"index.html": "files"})
	image := deployImage(t, s, f.actor, project.Ref, "example.com/app:1")
	if image.Kind != store.DeployImage || image.State != store.DeployPending || image.Port != 3000 || image.MemoryMiB != 512 {
		t.Fatalf("the image deploy is %+v", image)
	}

	live, pending, _ := siteState(t, s, project.Ref)
	if number(live) != 1 || number(pending) != 2 {
		t.Fatalf("live %d pending %d, want 1 and 2", number(live), number(pending))
	}
	served, err := s.LiveSiteFor(ctx, project.Ref)
	if err != nil || served.Deploy != 1 || served.Kind != store.DeployFiles {
		t.Fatalf("the served site is %+v, %v: want the files of deploy 1", served, err)
	}

	targets, err := s.AppTargets(ctx)
	if err != nil {
		t.Fatalf("list the apps: %v", err)
	}
	if len(targets) != 1 || targets[0].Ref != project.Ref || !targets[0].Pending || targets[0].Deploy.Number != 2 {
		t.Fatalf("targets = %+v", targets)
	}

	if err := s.MarkAppReady(ctx, project.Ref, 2); err != nil {
		t.Fatalf("mark the app ready: %v", err)
	}
	live, pending, deploys := siteState(t, s, project.Ref)
	if number(live) != 2 || pending != nil || deploys[2].State != store.DeployReady {
		t.Fatalf("live %d pending %v state %s, want 2, none, ready", number(live), pending, deploys[2].State)
	}
	served, err = s.LiveSiteFor(ctx, project.Ref)
	if err != nil || served.Kind != store.DeployImage {
		t.Fatalf("the served site is %+v, %v: want the image", served, err)
	}
	targets, _ = s.AppTargets(ctx)
	if len(targets) != 1 || targets[0].Pending || targets[0].Deploy.Number != 2 {
		t.Fatalf("targets = %+v, want the live image", targets)
	}
}

func TestAFailedImageLeavesTheLiveDeployServing(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "app")

	deploySite(t, s, f.actor, project.Ref, map[string]string{"index.html": "files"})
	deployImage(t, s, f.actor, project.Ref, "example.com/app:broken")
	if err := s.FailAppDeploy(ctx, project.Ref, 2, "the app crashed"); err != nil {
		t.Fatalf("fail the deploy: %v", err)
	}
	live, pending, deploys := siteState(t, s, project.Ref)
	if number(live) != 1 || pending != nil {
		t.Fatalf("live %d pending %v, want 1 and none", number(live), pending)
	}
	if deploys[2].State != store.DeployFailed || deploys[2].Reason != "the app crashed" {
		t.Fatalf("deploy 2 is %s %q", deploys[2].State, deploys[2].Reason)
	}
	if targets, _ := s.AppTargets(ctx); len(targets) != 0 {
		t.Fatalf("targets = %+v, want none: files are live", targets)
	}
	// A ready mark that comes late does nothing to a failed deploy.
	if err := s.MarkAppReady(ctx, project.Ref, 2); err != nil {
		t.Fatalf("mark ready: %v", err)
	}
	if live, _, _ := siteState(t, s, project.Ref); number(live) != 1 {
		t.Fatalf("a late ready mark moved the live deploy to %d", number(live))
	}
}

func TestANewDeployReplacesThePendingOne(t *testing.T) {
	s := open(t)
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "app")

	deployImage(t, s, f.actor, project.Ref, "example.com/app:1")
	deployImage(t, s, f.actor, project.Ref, "example.com/app:2")
	live, pending, deploys := siteState(t, s, project.Ref)
	if live != nil || number(pending) != 2 {
		t.Fatalf("live %v pending %d, want none and 2", live, number(pending))
	}
	if deploys[1].State != store.DeployFailed || !strings.Contains(deploys[1].Reason, "deploy 2") {
		t.Fatalf("deploy 1 is %s %q", deploys[1].State, deploys[1].Reason)
	}

	deploySite(t, s, f.actor, project.Ref, map[string]string{"index.html": "files"})
	live, pending, deploys = siteState(t, s, project.Ref)
	if number(live) != 3 || pending != nil || deploys[2].State != store.DeployFailed {
		t.Fatalf("live %d pending %v deploy 2 %s, want files live and the image failed", number(live), pending, deploys[2].State)
	}
}

func TestRollbackToAnImageMakesItPendingAndToFilesIsLive(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "app")

	deploySite(t, s, f.actor, project.Ref, map[string]string{"index.html": "files"})
	deployImage(t, s, f.actor, project.Ref, "example.com/app:1")
	if err := s.MarkAppReady(ctx, project.Ref, 2); err != nil {
		t.Fatalf("mark ready: %v", err)
	}

	back, err := s.RollbackSite(ctx, f.actor, project.Ref, 0)
	if err != nil || back.Number != 1 || back.Kind != store.DeployFiles {
		t.Fatalf("rollback = %+v, %v: want the files of deploy 1", back, err)
	}
	if live, _, _ := siteState(t, s, project.Ref); number(live) != 1 {
		t.Fatalf("live = %d, want 1", number(live))
	}

	again, err := s.RollbackSite(ctx, f.actor, project.Ref, 2)
	if err != nil || again.State != store.DeployPending {
		t.Fatalf("rollback to the image = %+v, %v: want it pending", again, err)
	}
	live, pending, _ := siteState(t, s, project.Ref)
	if number(live) != 1 || number(pending) != 2 {
		t.Fatalf("live %d pending %d, want 1 and 2", number(live), number(pending))
	}
	if _, err := s.RollbackSite(ctx, f.actor, project.Ref, 2); !errors.Is(err, store.ErrDeployLive) {
		t.Fatalf("a rollback to the pending deploy answered %v", err)
	}
}

func TestAppVariables(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "app")

	got, err := s.SetAppVariables(ctx, f.actor, project.Ref, map[string]string{"B": "2", "A_1": "one"}, nil)
	if err != nil || len(got) != 2 || got[0].Name != "A_1" || got[1].Value != "2" {
		t.Fatalf("set = %+v, %v", got, err)
	}
	got, err = s.SetAppVariables(ctx, f.actor, project.Ref, map[string]string{"C": "3"}, []string{"B", "MISSING"})
	if err != nil || len(got) != 2 || got[1].Name != "C" {
		t.Fatalf("set and unset = %+v, %v", got, err)
	}

	for name, change := range map[string]struct {
		set   map[string]string
		unset []string
	}{
		"a name with a dash":  {set: map[string]string{"A-B": "x"}},
		"a leading digit":     {set: map[string]string{"1A": "x"}},
		"the reserved PORT":   {set: map[string]string{"PORT": "1"}},
		"both set and unset":  {set: map[string]string{"A_1": "x"}, unset: []string{"A_1"}},
		"over the size limit": {set: map[string]string{"BIG": strings.Repeat("x", store.AppVariablesMaxBytes)}},
	} {
		if _, err := s.SetAppVariables(ctx, f.actor, project.Ref, change.set, change.unset); !errors.Is(err, store.ErrInvalidInput) {
			t.Errorf("%s answered %v, want invalid input", name, err)
		}
	}
	if kept, _ := s.AppVariables(ctx, project.Ref); len(kept) != 2 {
		t.Fatalf("a refused change changed the variables: %+v", kept)
	}
}

func TestAppRegistry(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "app")

	if _, err := s.AppRegistryOf(ctx, project.Ref); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("no credentials answered %v", err)
	}
	if _, err := s.SetAppRegistry(ctx, f.actor, project.Ref, store.AppRegistry{Registry: "ghcr.io", Username: "me", Password: "token"}); err != nil {
		t.Fatalf("set: %v", err)
	}
	got, err := s.AppRegistryOf(ctx, project.Ref)
	if err != nil || got.Registry != "ghcr.io" || got.Password != "token" {
		t.Fatalf("read = %+v, %v", got, err)
	}
	if err := s.DeleteAppRegistry(ctx, f.actor, project.Ref); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := s.DeleteAppRegistry(ctx, f.actor, project.Ref); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a second delete answered %v", err)
	}
}

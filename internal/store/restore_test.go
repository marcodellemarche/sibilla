package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"

	"sibilla/internal/store"
)

// A row whose stack is missing waits in awaiting_restore for a restore into its
// own ref (decision 0028).

func TestAProjectWithoutItsStackAwaitsARestore(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "app")

	marked, err := s.MarkAwaitingRestore(ctx, project.Ref, "no namespace")
	if err != nil {
		t.Fatalf("MarkAwaitingRestore: %v", err)
	}
	if marked.Status != store.ProjectAwaitingRestore || marked.Status.HasBackend() {
		t.Fatalf("marked = %s, HasBackend %v, want awaiting_restore with no backend", marked.Status, marked.Status.HasBackend())
	}
	if details := auditActions(t, s, f)["project.stack_missing"]; details["from"] != "healthy" || details["reason"] != "no namespace" {
		t.Errorf("the audit event = %v, want from healthy with the reason", details)
	}

	// Nothing runs Helm on it or waits for it.
	pending, err := s.ProjectsWithPendingSettings(ctx)
	if err != nil {
		t.Fatalf("ProjectsWithPendingSettings: %v", err)
	}
	if len(pending) != 0 {
		t.Errorf("pending = %v, want none", pending)
	}
	sites, err := s.ServedSites(ctx)
	if err != nil {
		t.Fatalf("ServedSites: %v", err)
	}
	if len(sites) != 1 || !sites[0].NoBackend {
		t.Errorf("the served sites = %+v, want its site answering the API host", sites)
	}

	// Only a delete takes it anywhere by the lifecycle.
	if _, err := s.SetProjectStatus(ctx, f.actor, project.Ref, store.ProjectHealthy); !errors.Is(err, store.ErrInvalidTransition) {
		t.Errorf("awaiting_restore to healthy = %v, want ErrInvalidTransition", err)
	}
	if _, err := s.AddBackend(ctx, f.actor, project.Ref); !errors.Is(err, store.ErrInvalidTransition) {
		t.Errorf("an add = %v, want ErrInvalidTransition", err)
	}
	if _, err := s.MarkAwaitingRestore(ctx, project.Ref, "again"); !errors.Is(err, store.ErrInvalidTransition) {
		t.Errorf("a second mark = %v, want ErrInvalidTransition", err)
	}
	if _, err := s.SetProjectStatus(ctx, f.actor, project.Ref, store.ProjectDeleting); err != nil {
		t.Errorf("awaiting_restore to deleting: %v", err)
	}
}

func TestOnlyARowThatShouldHaveAStackAwaitsARestore(t *testing.T) {
	s, url := openWithURL(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	site := siteOnlyProject(t, s, f, "site")
	if _, err := s.MarkAwaitingRestore(ctx, site.Ref, "no namespace"); !errors.Is(err, store.ErrInvalidTransition) {
		t.Errorf("a project without a backend = %v, want ErrInvalidTransition", err)
	}

	removing := healthyProject(t, s, f, "removing")
	if _, _, err := s.RemoveBackend(ctx, f.actor, removing.Ref, true); err != nil {
		t.Fatalf("RemoveBackend: %v", err)
	}
	if _, err := s.MarkAwaitingRestore(ctx, removing.Ref, "no namespace"); err != nil {
		t.Fatalf("a removal without its stack: %v", err)
	}
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	var keep *bool
	if err := conn.QueryRow(ctx, "select backend_removal_copy from projects where ref = $1", removing.Ref).Scan(&keep); err != nil {
		t.Fatalf("read the row: %v", err)
	}
	if keep != nil {
		t.Errorf("backend_removal_copy = %v, want the removal dropped", *keep)
	}
}

func TestFinishRestoreIntoMakesTheRestoredBackendTheNextOne(t *testing.T) {
	s, url := openWithURL(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "app")
	if _, err := s.CreateFunctionBundle(ctx, f.actor, project.Ref, store.FunctionBundle{
		Slug: "hello", Name: "hello", Body: eszipBody("one"),
	}); err != nil {
		t.Fatalf("deploy a function: %v", err)
	}
	if _, err := s.EnsureSyncToken(ctx, project.Ref, store.SyncTokenDigest("sbsync_old")); err != nil {
		t.Fatalf("keep a sync token: %v", err)
	}
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, "update projects set auth_revision = 4, auth_applied_revision = 1 where ref = $1", project.Ref); err != nil {
		t.Fatalf("move the auth revision: %v", err)
	}

	restored := store.RestoreInto{Generation: 2, From: project.Ref + " at latest", SyncTokenDigest: store.SyncTokenDigest("sbsync_new")}
	if _, err := s.FinishRestoreInto(ctx, project.Ref, restored); !errors.Is(err, store.ErrInvalidTransition) {
		t.Fatalf("a finish on a healthy project = %v, want ErrInvalidTransition", err)
	}
	if _, err := s.MarkAwaitingRestore(ctx, project.Ref, "no namespace"); err != nil {
		t.Fatalf("MarkAwaitingRestore: %v", err)
	}
	if _, err := s.FinishRestoreInto(ctx, project.Ref, store.RestoreInto{Generation: 1, SyncTokenDigest: "x"}); !errors.Is(err, store.ErrInvalidInput) {
		t.Fatalf("a finish into the same generation = %v, want ErrInvalidInput", err)
	}

	finished, err := s.FinishRestoreInto(ctx, project.Ref, restored)
	if err != nil {
		t.Fatalf("FinishRestoreInto: %v", err)
	}
	if finished.Status != store.ProjectCreating || finished.BackendGeneration != 2 || finished.BackendRequestedAt == nil {
		t.Errorf("finished = %s, generation %d, requested %v, want creating, 2, now", finished.Status, finished.BackendGeneration, finished.BackendRequestedAt)
	}
	var authApplied int
	if err := conn.QueryRow(ctx, "select auth_applied_revision from projects where ref = $1", project.Ref).Scan(&authApplied); err != nil {
		t.Fatalf("read the row: %v", err)
	}
	if authApplied != 4 {
		t.Errorf("auth_applied_revision = %d, want 4: the install rendered the settings", authApplied)
	}
	if digest, err := s.SyncTokenHash(ctx, project.Ref); err != nil || digest != store.SyncTokenDigest("sbsync_new") {
		t.Errorf("the sync token = %q, %v, want the restored namespace's", digest, err)
	}
	functions, err := s.FunctionsForProject(ctx, project.Ref)
	if err != nil || len(functions) != 1 || functions[0].Status != store.FunctionActive {
		t.Errorf("the functions = %+v, %v, want the one deployed, still active", functions, err)
	}
	if details := auditActions(t, s, f)["project.restored"]; details["into"] != project.Ref || details["from"] != restored.From {
		t.Errorf("the audit event = %v, want the restore into %s", details, project.Ref)
	}
}

func TestARestoreIntoAProjectWithoutABackendHoldsItsQuota(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 1)
	site := siteOnlyProject(t, s, f, "site")

	waiting, err := s.AwaitRestore(ctx, site.Ref)
	if err != nil {
		t.Fatalf("AwaitRestore: %v", err)
	}
	if waiting.Status != store.ProjectAwaitingRestore {
		t.Fatalf("waiting = %s, want awaiting_restore", waiting.Status)
	}
	if _, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{OrganizationID: f.org.ID, Name: "other", Region: "eu-west"}); !errors.Is(err, store.ErrQuotaExceeded) {
		t.Errorf("a second backend = %v, want ErrQuotaExceeded: the restore holds the only one", err)
	}

	back, err := s.CancelAwaitRestore(ctx, site.Ref)
	if err != nil || back.Status != store.ProjectNoBackend {
		t.Fatalf("CancelAwaitRestore = %s, %v, want no_backend", back.Status, err)
	}
	healthyProject(t, s, f, "other")
	if _, err := s.AwaitRestore(ctx, site.Ref); !errors.Is(err, store.ErrQuotaExceeded) {
		t.Errorf("a restore past the quota = %v, want ErrQuotaExceeded", err)
	}
}

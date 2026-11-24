package store

import (
	"context"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5/pgxpool"

	"sibilla/internal/pgtest"
)

// TestMigrationBumpsEveryProjectNotDeleted is item 6 of the brief: the
// migration that adds the sites tables makes every project that is not deleted
// take the new auth default, a project still creating included, so nothing is
// left pending afterwards and the reconciler applies it on its next pass.
func TestMigrationBumpsEveryProjectNotDeleted(t *testing.T) {
	ctx := context.Background()
	url := pgtest.New(t)

	// The database as it was before this migration: everything up to 0005.
	all, err := loadMigrations(migrationFiles, "migrations")
	if err != nil {
		t.Fatalf("load the migrations: %v", err)
	}
	before := fstest.MapFS{}
	for _, m := range all {
		if m.version > 5 {
			continue
		}
		before["migrations/"+m.name] = &fstest.MapFile{Data: []byte(m.sql)}
	}
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if err := (&Store{pool: pool}).migrateFS(ctx, before, "migrations"); err != nil {
		pool.Close()
		t.Fatalf("apply the migrations before the sites one: %v", err)
	}
	old := &Store{pool: pool}
	user, err := old.CreateUser(ctx, SystemActor, "migration@example.com")
	if err != nil {
		pool.Close()
		t.Fatalf("create the user: %v", err)
	}
	org, err := old.CreateOrganization(ctx, Actor{UserID: user.ID}, CreateOrganizationParams{
		Slug: "migration", Name: "Migration", OwnerID: user.ID, MaxProjects: 10,
	})
	if err != nil {
		pool.Close()
		t.Fatalf("create the organization: %v", err)
	}

	// A project of each status, with the revision the reconciler had applied.
	statuses := map[string]ProjectStatus{
		"aaaaaaaaaaaaaaaaaaaa": ProjectCreating,
		"bbbbbbbbbbbbbbbbbbbb": ProjectHealthy,
		"cccccccccccccccccccc": ProjectDeleting,
		"dddddddddddddddddddd": ProjectDeleted,
	}
	for ref, status := range statuses {
		if _, err := pool.Exec(ctx,
			`insert into projects (ref, organization_id, name, region, status, deleted_at, auth_revision, auth_applied_revision)
			 values ($1, $2, 'site', 'local', $3, case when $3 = 'deleted' then now() end, 1, 1)`,
			ref, org.ID, status); err != nil {
			pool.Close()
			t.Fatalf("insert %s: %v", ref, err)
		}
	}
	pool.Close()

	s := openStore(t, url)
	for ref, status := range statuses {
		settings, err := s.ProjectAuthSettings(ctx, ref)
		if err != nil {
			t.Fatalf("read the settings of %s: %v", ref, err)
		}
		if status == ProjectDeleted {
			if settings.Revision != 1 {
				t.Errorf("the deleted project moved to revision %d, want 1", settings.Revision)
			}
			continue
		}
		if settings.Revision != 2 || settings.AppliedRevision != 1 || !settings.Pending() {
			t.Errorf("%s is at revision %d applied %d, want 2 and 1, pending",
				ref, settings.Revision, settings.AppliedRevision)
		}
	}
}

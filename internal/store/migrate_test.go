package store

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5/pgxpool"

	"sibilla/internal/pgtest"
)

// migrationsFrom builds an in-memory migration set for the migrator tests.
func migrationsFrom(files map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for name, body := range files {
		fsys["migrations/"+name] = &fstest.MapFile{Data: []byte(body)}
	}
	return fsys
}

func openStore(t *testing.T, url string) *Store {
	t.Helper()

	s, err := Open(context.Background(), url)
	if err != nil {
		t.Fatalf("open the store: %v", err)
	}
	t.Cleanup(s.Close)
	return s
}

// openUnmigrated is a store on a database where nothing has been applied yet,
// so a test can drive the migrator itself from an empty schema.
func openUnmigrated(t *testing.T) *Store {
	t.Helper()

	pool, err := pgxpool.New(context.Background(), pgtest.New(t))
	if err != nil {
		t.Fatalf("connect to the test database: %v", err)
	}
	t.Cleanup(pool.Close)
	return &Store{pool: pool}
}

func TestMigratorAppliesTheEmbeddedMigrations(t *testing.T) {
	s := openStore(t, pgtest.New(t))

	var applied int
	if err := s.pool.QueryRow(context.Background(), "select count(*) from schema_migrations").Scan(&applied); err != nil {
		t.Fatalf("count the applied migrations: %v", err)
	}
	expected, err := loadMigrations(migrationFiles, "migrations")
	if err != nil {
		t.Fatalf("load the migrations: %v", err)
	}
	if applied != len(expected) {
		t.Errorf("applied = %d, want %d", applied, len(expected))
	}
}

func TestMigratorAppliesTwiceWithoutChanges(t *testing.T) {
	url := pgtest.New(t)
	openStore(t, url)
	// A second process starting against the same database finds nothing to do.
	openStore(t, url)

	s := openStore(t, url)
	var applied int
	if err := s.pool.QueryRow(context.Background(), "select count(*) from schema_migrations").Scan(&applied); err != nil {
		t.Fatalf("count the applied migrations: %v", err)
	}
	expected, err := loadMigrations(migrationFiles, "migrations")
	if err != nil {
		t.Fatalf("load the migrations: %v", err)
	}
	if applied != len(expected) {
		t.Errorf("applied = %d after three opens, want %d", applied, len(expected))
	}
}

func TestMigratorRefusesAChangedAppliedFile(t *testing.T) {
	s := openUnmigrated(t)

	original := migrationsFrom(map[string]string{
		"0001_one.sql": "create table one (id int primary key)",
	})
	if err := s.migrateFS(context.Background(), original, "migrations"); err != nil {
		t.Fatalf("apply the first version: %v", err)
	}

	changed := migrationsFrom(map[string]string{
		"0001_one.sql": "create table one (id int primary key, extra text)",
	})
	err := s.migrateFS(context.Background(), changed, "migrations")
	var changedErr *ErrMigrationChanged
	if !errors.As(err, &changedErr) {
		t.Fatalf("err = %v, want ErrMigrationChanged", err)
	}
	if changedErr.Name != "0001_one.sql" {
		t.Errorf("the error names %q, want 0001_one.sql", changedErr.Name)
	}
}

func TestMigratorAppliesNewFilesInOrder(t *testing.T) {
	s := openUnmigrated(t)

	files := migrationsFrom(map[string]string{
		"0002_second.sql": "create table second (id int primary key)",
		"0001_first.sql":  "create table first (id int primary key)",
	})
	if err := s.migrateFS(context.Background(), files, "migrations"); err != nil {
		t.Fatalf("apply the migrations: %v", err)
	}

	ctx := context.Background()
	var order []int
	rows, err := s.pool.Query(ctx, "select version from schema_migrations order by version")
	if err != nil {
		t.Fatalf("read the applied migrations: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var version int
		if err := rows.Scan(&version); err != nil {
			t.Fatalf("read the applied migrations: %v", err)
		}
		order = append(order, version)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read the applied migrations: %v", err)
	}
	if len(order) != 2 || order[0] != 1 || order[1] != 2 {
		t.Errorf("applied in order %v, want [1 2]", order)
	}
}

func TestMigratorAppliesEachFileInItsOwnTransaction(t *testing.T) {
	s := openUnmigrated(t)

	files := migrationsFrom(map[string]string{
		"0001_one.sql":    "create table one (id int primary key)",
		"0002_broken.sql": "create table two (id int primary key); this is not sql",
	})
	if err := s.migrateFS(context.Background(), files, "migrations"); err == nil {
		t.Fatal("the broken migration was applied")
	}

	ctx := context.Background()
	var applied int
	if err := s.pool.QueryRow(ctx, "select count(*) from schema_migrations where version = 1").Scan(&applied); err != nil {
		t.Fatalf("count the applied migrations: %v", err)
	}
	if applied != 1 {
		t.Errorf("version 1 applied = %d, want 1: a failed file took the one before it with it", applied)
	}
	var exists bool
	if err := s.pool.QueryRow(ctx,
		"select exists (select 1 from information_schema.tables where table_name = 'two')").Scan(&exists); err != nil {
		t.Fatalf("look for the table: %v", err)
	}
	if exists {
		t.Error("table two exists: the failed migration was not rolled back")
	}
}

func TestTwoMigratorsAtOnceApplyEachFileOnce(t *testing.T) {
	url := pgtest.New(t)

	first := openStore(t, url)
	// Drop what the first open applied, so the race is over the real files.
	if _, err := first.pool.Exec(context.Background(), "drop schema public cascade; create schema public"); err != nil {
		t.Fatalf("reset the schema: %v", err)
	}

	const racers = 4
	var wg sync.WaitGroup
	errs := make([]error, racers)
	start := make(chan struct{})
	for i := range racers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			store, err := Open(context.Background(), url)
			if err != nil {
				errs[i] = err
				return
			}
			store.Close()
		}(i)
	}
	close(start)
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("migrator %d: %v", i, err)
		}
	}

	var applied int
	if err := first.pool.QueryRow(context.Background(), "select count(*) from schema_migrations").Scan(&applied); err != nil {
		t.Fatalf("count the applied migrations: %v", err)
	}
	expected, err := loadMigrations(migrationFiles, "migrations")
	if err != nil {
		t.Fatalf("load the migrations: %v", err)
	}
	if applied != len(expected) {
		t.Errorf("applied = %d, want %d: two migrators both applied a file", applied, len(expected))
	}
}

func TestMigratorRefusesABadlyNamedFile(t *testing.T) {
	s := openUnmigrated(t)

	files := migrationsFrom(map[string]string{"not-a-migration.sql": "select 1"})
	if err := s.migrateFS(context.Background(), files, "migrations"); err == nil {
		t.Fatal("a badly named migration was accepted")
	}
}

// TestSiteServesOnlyOnceEveryMigrationIsApplied is the upgrade's order: a new
// sites server reaches the database before the new API has migrated it, and
// must not be ready then.
func TestSiteServesOnlyOnceEveryMigrationIsApplied(t *testing.T) {
	ctx := context.Background()
	if err := openUnmigrated(t).SiteServes(ctx); err == nil {
		t.Error("a database with no migrations serves sites")
	}

	s := openStore(t, pgtest.New(t))
	if err := s.SiteServes(ctx); err != nil {
		t.Fatalf("a migrated database does not serve sites: %v", err)
	}

	newest, err := latestMigration()
	if err != nil {
		t.Fatalf("read the newest migration: %v", err)
	}
	if _, err := s.pool.Exec(ctx, "delete from schema_migrations where version = $1", newest); err != nil {
		t.Fatalf("forget the newest migration: %v", err)
	}
	if err := s.SiteServes(ctx); err == nil {
		t.Error("a database one migration behind serves sites")
	}

	// A newer API has migrated further than this binary knows: what this one
	// reads is there.
	if _, err := s.pool.Exec(ctx,
		"insert into schema_migrations (version, name, checksum) values ($1, 'newer', ''), ($2, 'newest', '')",
		newest, newest+1); err != nil {
		t.Fatalf("record a newer migration: %v", err)
	}
	if err := s.SiteServes(ctx); err != nil {
		t.Errorf("a database ahead of this binary does not serve sites: %v", err)
	}
}

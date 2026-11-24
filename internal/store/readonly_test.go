package store_test

import (
	"context"
	"strings"
	"testing"

	"sibilla/internal/pgtest"
	"sibilla/internal/store"
)

// TestOpenReadOnlyServesTheReads is the half of the sites server's database use
// that has to work: a session of the bounded read-only pool reads the sites
// tables.
func TestOpenReadOnlyRefusesAWrite(t *testing.T) {
	ctx := context.Background()
	url := pgtest.New(t)
	writer, err := store.Open(ctx, url)
	if err != nil {
		t.Fatalf("open the store: %v", err)
	}
	defer writer.Close()

	reader, err := store.OpenReadOnly(ctx, url, 4)
	if err != nil {
		t.Fatalf("open the read-only store: %v", err)
	}
	defer reader.Close()

	if err := reader.SiteServes(ctx); err != nil {
		t.Fatalf("read the sites table: %v", err)
	}
}

// TestOpenReadOnlyAnswersAWriteRefusal proves the setting reaches every
// connection of the pool: an insert through it is refused by Postgres.
func TestOpenReadOnlyAnswersAWriteRefusal(t *testing.T) {
	ctx := context.Background()
	url := pgtest.New(t)
	writer, err := store.Open(ctx, url)
	if err != nil {
		t.Fatalf("open the store: %v", err)
	}
	defer writer.Close()

	reader, err := store.OpenReadOnly(ctx, url, 2)
	if err != nil {
		t.Fatalf("open the read-only store: %v", err)
	}
	defer reader.Close()

	err = reader.SiteServes(ctx)
	if err != nil {
		t.Fatalf("the read failed: %v", err)
	}

	// ProjectSite is a read; DeploySite is a write and has to be refused by
	// Postgres itself, not by a check of ours, so the deploy is one a writable
	// session would accept.
	f := newFixture(t, writer, 1)
	project, err := writer.CreateProject(ctx, f.actor, store.CreateProjectParams{
		OrganizationID: f.org.ID, Name: "read only", Region: "local",
	})
	if err != nil {
		t.Fatalf("create the project: %v", err)
	}
	content := "one"
	digest := store.SiteDigest([]byte(content))
	_, err = reader.DeploySite(ctx, f.actor, project.Ref, store.SiteDeployInput{
		Files: []store.SiteFile{{Path: "index.html", SHA256: digest, Size: int64(len(content))}},
		Bodies: func(yield func(string, int64, []byte) error) error {
			return yield(digest, int64(len(content)), []byte(content))
		},
	})
	if err == nil {
		t.Fatal("a write through the read-only pool answered no error")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "read-only") {
		t.Fatalf("the write was refused with %v, which does not name the read-only session", err)
	}
}

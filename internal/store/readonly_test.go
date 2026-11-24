package store_test

import (
	"context"
	"strings"
	"testing"

	"sibilla/internal/pgtest"
	"sibilla/internal/store"
)

// TestOpenReadOnlyIsReadOnly is what the sites server relies on: its pool reads
// the sites tables, and Postgres itself refuses a write through it.
func TestOpenReadOnlyIsReadOnly(t *testing.T) {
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

	if err := reader.SiteServes(ctx); err != nil {
		t.Fatalf("the read the sites server needs failed: %v", err)
	}

	// DeploySite is a write, and the deploy it is given is one a writable
	// session would accept: the refusal has to come from Postgres.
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

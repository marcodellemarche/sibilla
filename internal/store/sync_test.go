package store_test

// The sync token of a project: drawn once, kept as a hash, and resolved to its
// own project only.

import (
	"context"
	"errors"
	"testing"

	"sibilla/internal/store"
)

// TestSyncTokenSticksToItsProject covers the token's whole life: it is stored
// once and never rotates, it answers its own ref, and another ref, an unknown
// token and a deleted project are all the same not-found.
func TestSyncTokenSticksToItsProject(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	first := healthyProject(t, s, f, "sync-first")
	second := healthyProject(t, s, f, "sync-second")

	token, digest, err := store.NewSyncToken()
	if err != nil {
		t.Fatalf("draw a sync token: %v", err)
	}
	if want := "sbsync_"; token[:len(want)] != want {
		t.Errorf("the token %q does not start with %q: an access token must never be mistaken for one", token, want)
	}
	if got, err := s.EnsureSyncToken(ctx, first.Ref, digest); err != nil || got != digest {
		t.Fatalf("EnsureSyncToken = (%q, %v), want the digest back", got, err)
	}

	// A second write does not rotate what is stored: the sidecar of a project
	// reinstalling keeps the token its Secret has.
	rotated, other, err := store.NewSyncToken()
	if err != nil {
		t.Fatalf("draw another token: %v", err)
	}
	if got, err := s.EnsureSyncToken(ctx, first.Ref, other); err != nil || got != digest {
		t.Fatalf("a second EnsureSyncToken = (%q, %v), want the first digest %q", got, err, digest)
	}

	// The token resolves its own project.
	project, err := s.SyncTokenProject(ctx, token, first.Ref)
	if err != nil || project.Ref != first.Ref {
		t.Fatalf("the token on its own project = (%q, %v)", project.Ref, err)
	}

	// Another project's ref is not found, and so is an unknown one.
	if _, err := s.SyncTokenProject(ctx, token, second.Ref); err == nil || !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the token on another project answered %v, want ErrNotFound", err)
	}
	if _, err := s.SyncTokenProject(ctx, token, "cccccccccccccccccccc"); err == nil || !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the token on an unknown ref answered %v, want ErrNotFound", err)
	}
	if _, err := s.SyncTokenProject(ctx, rotated, first.Ref); err == nil || !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a token nobody stored answered %v, want ErrNotFound", err)
	}

	// A deleted project loses its token with it.
	deleteProject(t, s, f.actor, first.Ref)
	if _, err := s.SyncTokenProject(ctx, token, first.Ref); err == nil || !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the token of a deleted project answered %v, want ErrNotFound", err)
	}
}

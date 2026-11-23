//go:build engine

// The auth settings go in through a Helm upgrade against the local
// environment: make engine-test runs it with the rest.
package engine

import (
	"context"
	"testing"
	"time"
)

func TestApplyAuthSettingsAgainstTheLocalEnvironment(t *testing.T) {
	engine := localEngine(t)
	ctx, cancel := context.WithTimeout(context.Background(), localReadyBy+10*time.Minute)
	defer cancel()

	ref, err := NewRef()
	if err != nil {
		t.Fatalf("NewRef: %v", err)
	}
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 6*time.Minute)
		defer stop()
		if err := engine.Delete(cleanup, ref); err != nil {
			t.Errorf("cleanup: delete %s: %v", ref, err)
		}
	})

	own := AuthSettings{SiteURL: engine.PublicURL(ref), URIAllowList: engine.PublicURL(ref)}
	if err := engine.Create(ctx, ref, CreateParams{
		SyncToken: "sbsync_integration_test_token_0000000000000000",
		Auth:      own,
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	waitReady(t, ctx, engine, ref)

	// A project with no release has nothing to change.
	if err := engine.ApplyAuthSettings(ctx, "cccccccccccccccccccc", own); err == nil {
		t.Error("ApplyAuthSettings on a project with no release said nothing")
	}

	want := AuthSettings{
		SiteURL:      "https://app.example.test",
		URIAllowList: "https://app.example.test/**,https://b.example.test/x",
	}
	before := lastRevision(t, engine, ref)
	if err := engine.ApplyAuthSettings(ctx, ref, want); err != nil {
		t.Fatalf("ApplyAuthSettings: %v", err)
	}
	if after := lastRevision(t, engine, ref); after != before+1 {
		t.Errorf("the release went from revision %d to %d, want one more", before, after)
	}
}

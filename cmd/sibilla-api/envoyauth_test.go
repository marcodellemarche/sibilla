package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"sibilla/internal/engine"
)

func TestEnvoyAuthCache(t *testing.T) {
	ctx := context.Background()
	reads := map[string]int{}
	read := func(_ context.Context, ref string) (engine.EnvoyAuth, error) {
		reads[ref]++
		return engine.EnvoyAuth{Username: "supabase", Password: ref}, nil
	}

	t.Run("many requests of a project read the credential once", func(t *testing.T) {
		var cache envoyAuthCache
		for range 200 {
			auth, err := cache.get(ctx, "first", read)
			if err != nil || auth.Password != "first" {
				t.Fatalf("got %+v, %v", auth, err)
			}
		}
		if reads["first"] != 1 {
			t.Errorf("the credential was read %d times, want 1", reads["first"])
		}
	})

	t.Run("a project never gets another's credential", func(t *testing.T) {
		var cache envoyAuthCache
		for _, ref := range []string{"one", "two", "one"} {
			auth, err := cache.get(ctx, ref, read)
			if err != nil || auth.Password != ref {
				t.Errorf("project %s got %+v, %v", ref, auth, err)
			}
		}
	})

	t.Run("an expired credential is read again and the others are dropped", func(t *testing.T) {
		var cache envoyAuthCache
		_, _ = cache.get(ctx, "expired", read)
		_, _ = cache.get(ctx, "abandoned", read)
		for ref, entry := range cache.entries {
			entry.expires = time.Now().Add(-time.Second)
			cache.entries[ref] = entry
		}
		_, _ = cache.get(ctx, "expired", read)
		if reads["expired"] != 2 {
			t.Errorf("the expired credential was read %d times, want 2", reads["expired"])
		}
		if len(cache.entries) != 1 {
			t.Errorf("the cache keeps %d entries, want 1", len(cache.entries))
		}
	})

	t.Run("a failed read is not kept", func(t *testing.T) {
		var cache envoyAuthCache
		failing := func(context.Context, string) (engine.EnvoyAuth, error) {
			return engine.EnvoyAuth{}, errors.New("no credential")
		}
		if _, err := cache.get(ctx, "broken", failing); err == nil {
			t.Error("the read's error was swallowed")
		}
		if auth, err := cache.get(ctx, "broken", read); err != nil || auth.Password != "broken" {
			t.Errorf("after the failure got %+v, %v", auth, err)
		}
	})
}

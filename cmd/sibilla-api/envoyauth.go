package main

import (
	"context"
	"sync"
	"time"

	"sibilla/internal/engine"
)

// envoyAuthTTL bounds how long a rotated credential keeps failing.
const envoyAuthTTL = 30 * time.Second

// envoyAuthCache keeps each project's Envoy credential between requests. One
// Studio page is about 200 requests and the Kubernetes client allows 5 reads a
// second, shared with everything else the API reads.
type envoyAuthCache struct {
	mu      sync.Mutex
	entries map[string]cachedEnvoyAuth
}

type cachedEnvoyAuth struct {
	auth    engine.EnvoyAuth
	expires time.Time
}

// forget drops a project's credential, whose stack is going away.
func (c *envoyAuthCache) forget(ref string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, ref)
}

func (c *envoyAuthCache) get(ctx context.Context, ref string, read func(context.Context, string) (engine.EnvoyAuth, error)) (engine.EnvoyAuth, error) {
	c.mu.Lock()
	entry, ok := c.entries[ref]
	c.mu.Unlock()
	if ok && time.Now().Before(entry.expires) {
		return entry.auth, nil
	}

	auth, err := read(ctx, ref)
	if err != nil {
		return engine.EnvoyAuth{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	for known, old := range c.entries {
		if now.After(old.expires) {
			delete(c.entries, known)
		}
	}
	if c.entries == nil {
		c.entries = make(map[string]cachedEnvoyAuth)
	}
	c.entries[ref] = cachedEnvoyAuth{auth: auth, expires: now.Add(envoyAuthTTL)}
	return auth, nil
}

package main

import (
	"context"
	"time"

	"sibilla/internal/engine"
)

// syncSites brings the sites' own Ingresses in line with the store: one for
// every project that is not going away, which also takes the API host of a
// project with no backend (decision 0026). The project routes call it after a
// create or a delete, and the reconciler on every pass.
func syncSites(ctx context.Context, b backend, eng engineBackend) error {
	return eng.SyncSites(ctx, func(ctx context.Context) ([]engine.Site, error) {
		served, err := b.ServedSites(ctx)
		if err != nil {
			return nil, err
		}
		sites := make([]engine.Site, 0, len(served))
		for _, site := range served {
			sites = append(sites, engine.Site{Ref: site.Ref, NoBackend: site.NoBackend, BackendAdded: site.BackendAdded})
		}
		return sites, nil
	})
}

// syncSitesNow is syncSites after a route's change. A failure is only logged:
// the reconciler's next pass tries again.
func (a *api) syncSitesNow(ctx context.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	if err := syncSites(ctx, a.backend, a.engine); err != nil {
		a.logger.Printf("sync the sites' Ingresses: %v", err)
	}
}

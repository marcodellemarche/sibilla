package main

import (
	"context"
	"fmt"

	"sibilla/internal/store"
)

// recordGenerations tells the store which mail settings and which platform the
// API is running, so the reconciler brings every project behind them forward.
// A generation already recorded changes nothing, which makes a restart a no-op.
func recordGenerations(ctx context.Context, s *store.Store, config Config, eng engineBackend) error {
	if config.SMTPGeneration != "" {
		if _, err := s.SetSMTPGeneration(ctx, config.SMTPGeneration); err != nil {
			return fmt.Errorf("record the mail settings generation: %w", err)
		}
	}
	if _, err := s.SetPlatformGeneration(ctx, eng.PlatformGeneration()); err != nil {
		return fmt.Errorf("record the platform generation: %w", err)
	}
	return nil
}

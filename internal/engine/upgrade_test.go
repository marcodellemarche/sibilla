package engine

import (
	"errors"
	"testing"
	"time"

	"helm.sh/helm/v4/pkg/release"
	"helm.sh/helm/v4/pkg/release/common"
	v1 "helm.sh/helm/v4/pkg/release/v1"
)

func revision(version int, status string, startedAt time.Time) *v1.Release {
	return &v1.Release{Name: "abcdefghijklmnopqrst", Version: version,
		Info: &v1.Info{Status: common.Status(status), LastDeployed: startedAt}}
}

func TestUpgradeDecision(t *testing.T) {
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	ttl := 10 * time.Minute
	old := now.Add(-2 * ttl)
	recent := now.Add(-time.Minute)

	tests := []struct {
		name         string
		history      []release.Releaser
		wantRollback int
		wantErr      error
	}{
		{"deployed", []release.Releaser{revision(2, "deployed", old), revision(1, "superseded", old)}, 0, nil},
		{"abandoned upgrade", []release.Releaser{revision(3, "pending-upgrade", old), revision(2, "deployed", old), revision(1, "superseded", old)}, 2, nil},
		{"upgrade still running", []release.Releaser{revision(2, "pending-upgrade", recent), revision(1, "deployed", old)}, 0, ErrUpgradeInProgress},
		{"abandoned rollback", []release.Releaser{revision(4, "pending-rollback", old), revision(3, "failed", old), revision(2, "superseded", old), revision(1, "superseded", old)}, 2, nil},
		{"failed upgrade", []release.Releaser{revision(2, "failed", recent), revision(1, "deployed", old)}, 1, nil},
		{"failed with nothing earlier", []release.Releaser{revision(1, "failed", old)}, 0, ErrNotDeployed},
		{"never installed", []release.Releaser{revision(1, "pending-install", old)}, 0, ErrNotDeployed},
		{"no release", nil, 0, ErrNotDeployed},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			rollbackTo, err := upgradeDecision(test.history, now, ttl)
			if !errors.Is(err, test.wantErr) || (test.wantErr == nil && err != nil) {
				t.Fatalf("upgradeDecision error = %v, want %v", err, test.wantErr)
			}
			if rollbackTo != test.wantRollback {
				t.Errorf("upgradeDecision rolls back to %d, want %d", rollbackTo, test.wantRollback)
			}
		})
	}
}

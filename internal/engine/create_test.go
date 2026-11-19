package engine

import (
	"errors"
	"testing"

	"helm.sh/helm/v4/pkg/release"
	v1 "helm.sh/helm/v4/pkg/release/v1"
)

func TestLastStatus(t *testing.T) {
	history := []release.Releaser{
		&v1.Release{Name: "abcdefghijklmnopqrst", Version: 2, Info: &v1.Info{Status: "failed"}},
		&v1.Release{Name: "abcdefghijklmnopqrst", Version: 1, Info: &v1.Info{Status: "deployed"}},
	}
	if got := lastStatus(history); got != "failed" {
		t.Errorf("lastStatus = %q, want failed: the newest revision decides", got)
	}

	// The order the storage returns them in is not the order they went in.
	shuffled := []release.Releaser{
		&v1.Release{Name: "abcdefghijklmnopqrst", Version: 3, Info: &v1.Info{Status: "pending-install"}},
		&v1.Release{Name: "abcdefghijklmnopqrst", Version: 1, Info: &v1.Info{Status: "deployed"}},
	}
	if got := lastStatus(shuffled); got != "pending-install" {
		t.Errorf("lastStatus = %q, want pending-install", got)
	}

	if got := lastStatus(nil); got != "" {
		t.Errorf("lastStatus of no release = %q, want empty", got)
	}
}

func TestCreateDecision(t *testing.T) {
	tests := []struct {
		name       string
		status     string
		wantAction createAction
		wantErr    error
	}{
		{"no release at all", "", createInstall, nil},
		{"a deployed release", "deployed", createDone, nil},
		{"an install that never finished", "pending-install", createInstall, ErrInstallInProgress},
		{"an install that failed", "failed", createInstall, ErrInstallFailed},
		{"a release left uninstalled", "uninstalled", createInstall, ErrInstallFailed},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			action, err := createDecision(test.status)
			if test.wantErr == nil && err != nil {
				t.Fatalf("createDecision(%q) = %v, want no error", test.status, err)
			}
			if test.wantErr != nil && !errors.Is(err, test.wantErr) {
				t.Fatalf("createDecision(%q) = %v, want %v", test.status, err, test.wantErr)
			}
			if action != test.wantAction {
				t.Errorf("createDecision(%q) action = %v, want %v", test.status, action, test.wantAction)
			}
		})
	}
}

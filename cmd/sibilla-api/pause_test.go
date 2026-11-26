package main

import (
	"testing"
	"time"
)

// The pause a pod's preStop hook runs, since the images have no sleep: it waits
// the time it is given, and refuses a time that is not one.
func TestPauseWaits(t *testing.T) {
	started := time.Now()
	adminPause([]string{"--for", "200ms"})
	if waited := time.Since(started); waited < 200*time.Millisecond {
		t.Errorf("pause --for 200ms waited %s", waited)
	}
}

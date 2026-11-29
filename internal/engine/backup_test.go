package engine

import (
	"testing"
)

// backupSidecarEnv renders the values of a backend with backups on and answers
// the backup sidecar's environment by name.
func backupSidecarEnv(t *testing.T, generation int) map[string]any {
	t.Helper()
	const ref = "abcdefghijklmnopqrst"
	config := devConfig()
	config.BackupSettings = map[string][]byte{"endpoint": []byte("http://s3.local")}
	config.BackupImage = "sibilla-backup:test"
	values, err := testEngine(t, config).values(ref, generation, testAuthSettings(ref))
	if err != nil {
		t.Fatalf("values: %v", err)
	}
	containers, ok := lookup(t, values, "singleDatabase.pod.spec.containers").([]any)
	if !ok {
		t.Fatal("the database pod has no containers")
	}
	for _, entry := range containers {
		container := entry.(map[string]any)
		if container["name"] != "backup" {
			continue
		}
		env := map[string]any{}
		for _, item := range container["env"].([]any) {
			variable := item.(map[string]any)
			env[variable["name"].(string)] = variable["value"]
		}
		return env
	}
	t.Fatal("the database pod has no backup sidecar")
	return nil
}

// The first backend's pod names no generation, so it renders as it always
// did; a later one names its own, and its sidecar writes to its own archive.
func TestTheSidecarKnowsItsBackend(t *testing.T) {
	for _, generation := range []int{0, 1} {
		if env := backupSidecarEnv(t, generation); env["SIBILLA_BACKEND_GENERATION"] != nil {
			t.Errorf("generation %d: the sidecar has SIBILLA_BACKEND_GENERATION=%v", generation, env["SIBILLA_BACKEND_GENERATION"])
		}
	}
	env := backupSidecarEnv(t, 3)
	if got := env["SIBILLA_BACKEND_GENERATION"]; got != "3" {
		t.Errorf("generation 3: SIBILLA_BACKEND_GENERATION = %v, want \"3\"", got)
	}
	if _, ok := env["SIBILLA_PROJECT_REF"]; !ok {
		t.Error("the sidecar lost SIBILLA_PROJECT_REF")
	}
}

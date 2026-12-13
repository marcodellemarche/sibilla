package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// PlatformDigest is the digest of what the engine renders a project from: the
// values template, the functions main service, the chart and the runtime the
// functions run on. A new one means every project needs a new Helm upgrade.
func (e *Engine) PlatformDigest() string {
	sum := sha256.New()
	// Each part is named and separated, so two parts cannot swap their bytes
	// and leave the same digest.
	for _, part := range []struct{ name, value string }{
		{"values-template", valuesTemplate},
		{"functions-main-service", functionsMainService},
		{"memory-pressure", memoryPressureModule},
		{"chart", e.versions.ProjectChart + "@" + e.versions.ProjectChartSHA256},
		{"edge-runtime", e.versions.EdgeRuntimeImage},
		{"backups", e.backupGeneration()},
		{"default-mail", defaultMailDigest()},
	} {
		fmt.Fprintf(sum, "%s\x00%s\x00", part.name, part.value)
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// PlatformGeneration is what the platform tells the store it is running: the
// API image a project's sidecar runs plus the digest above. Two APIs of the
// same image that render projects differently are two generations.
func (e *Engine) PlatformGeneration() string {
	return strings.TrimSpace(e.config.APIImage) + "@sha256:" + e.PlatformDigest()
}

// backupGeneration is what backups add to a project's rendering: nothing when
// they are off, the sidecar's image when they are on.
func (e *Engine) backupGeneration() string {
	if !e.BackupsOn() {
		return "off"
	}
	sum := sha256.New()
	names := make([]string, 0, len(e.config.BackupSettings))
	for name := range e.config.BackupSettings {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		fmt.Fprintf(sum, "%s\x00%s\x00", name, e.config.BackupSettings[name])
	}
	// The settings' digest moves every project when they change, which is what
	// copies the new ones into its namespace.
	return "on " + e.config.BackupImage + " " + hex.EncodeToString(sum.Sum(nil))
}

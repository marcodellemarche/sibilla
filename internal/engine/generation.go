package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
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

package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"helm.sh/helm/v4/pkg/chart"
	"helm.sh/helm/v4/pkg/chart/loader"

	"sibilla/deploy"
)

// loadChart loads the project chart from the archive embedded in the binary. It
// never reaches the network, and a binary whose archive does not match the
// pinned checksum refuses to install anything.
func (e *Engine) loadChart() (chart.Charter, error) {
	digest := sha256.Sum256(deploy.ProjectChartArchive)
	if got := hex.EncodeToString(digest[:]); got != e.versions.ProjectChartSHA256 {
		return nil, fmt.Errorf("engine: the embedded chart %s has checksum %s, deploy/versions.env pins %s",
			e.versions.ProjectChart, got, e.versions.ProjectChartSHA256)
	}

	loaded, err := loader.LoadArchive(bytes.NewReader(deploy.ProjectChartArchive))
	if err != nil {
		return nil, fmt.Errorf("engine: load the embedded chart %s: %w", e.versions.ProjectChart, err)
	}
	return loaded, nil
}

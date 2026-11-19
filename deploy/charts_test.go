package deploy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"testing"

	"helm.sh/helm/v4/pkg/chart"
	"helm.sh/helm/v4/pkg/chart/loader"
)

// The archive, the checksum and the version are three files that have to agree:
// the engine refuses to install a chart whose checksum is not the pinned one, and
// the release names it builds come from PROJECT_CHART and CHART_VERSION.
func TestProjectChartArchiveMatchesThePins(t *testing.T) {
	versions, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	digest := sha256.Sum256(ProjectChartArchive)
	if got := hex.EncodeToString(digest[:]); got != versions.ProjectChartSHA256 {
		t.Fatalf("deploy/charts/supabase-project.tgz has checksum %s, PROJECT_CHART_SHA256 is %s: run scripts/fetch-project-chart.sh",
			got, versions.ProjectChartSHA256)
	}

	loaded, err := loader.LoadArchive(bytes.NewReader(ProjectChartArchive))
	if err != nil {
		t.Fatalf("load the embedded chart: %v", err)
	}
	accessor, err := chart.NewAccessor(loaded)
	if err != nil {
		t.Fatalf("read the embedded chart: %v", err)
	}
	if got := accessor.Name(); got != versions.ProjectChart {
		t.Errorf("the embedded chart is %q, PROJECT_CHART is %q", got, versions.ProjectChart)
	}
	if got := fmt.Sprint(accessor.MetadataAsMap()["Version"]); got != versions.ChartVersion {
		t.Errorf("the embedded chart is version %q, CHART_VERSION is %q", got, versions.ChartVersion)
	}
}

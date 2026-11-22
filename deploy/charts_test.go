package deploy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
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

	checkChartArchive(t, "deploy/charts/supabase-project.tgz", ProjectChartArchive,
		versions.ProjectChartSHA256, versions.ProjectChart, versions.ChartVersion)
}

// The operator chart ships in the repository for the same reason the project
// chart does: the install runs on a server that must reach no chart repository.
func TestOperatorChartArchiveMatchesThePins(t *testing.T) {
	versions, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	checkChartArchive(t, "deploy/charts/supabase-operator.tgz", OperatorChartArchive,
		versions.OperatorChartSHA256, versions.OperatorChart, versions.ChartVersion)
}

// cert-manager is installed by the scripts, not by the API, so its archive is
// read from disk rather than embedded.
func TestCertManagerChartArchiveMatchesThePins(t *testing.T) {
	versions, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	archive, err := os.ReadFile("charts/cert-manager.tgz")
	if err != nil {
		t.Fatalf("read the cert-manager chart: %v", err)
	}
	checkChartArchive(t, "deploy/charts/cert-manager.tgz", archive,
		versions.CertManagerChartSHA256, "cert-manager", versions.CertManagerChartVersion)
}

// checkChartArchive holds the three files that have to agree for one chart: the
// archive, its pinned checksum and its name and version.
func checkChartArchive(t *testing.T, path string, archive []byte, wantSHA256, wantName, wantVersion string) {
	t.Helper()

	digest := sha256.Sum256(archive)
	if got := hex.EncodeToString(digest[:]); got != wantSHA256 {
		t.Fatalf("%s has checksum %s, the pin is %s: run scripts/fetch-project-chart.sh", path, got, wantSHA256)
	}

	loaded, err := loader.LoadArchive(bytes.NewReader(archive))
	if err != nil {
		t.Fatalf("load %s: %v", path, err)
	}
	accessor, err := chart.NewAccessor(loaded)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if got := accessor.Name(); got != wantName {
		t.Errorf("%s holds chart %q, the pin is %q", path, got, wantName)
	}
	if got := fmt.Sprint(accessor.MetadataAsMap()["Version"]); got != wantVersion {
		t.Errorf("%s holds chart version %q, CHART_VERSION is %q", path, got, wantVersion)
	}
}

package engine

import (
	"strings"
	"testing"

	"sibilla/deploy"
)

func TestLoadChartComesFromTheEmbeddedArchive(t *testing.T) {
	versions, err := deploy.Load()
	if err != nil {
		t.Fatalf("deploy.Load: %v", err)
	}

	loaded, err := (&Engine{versions: versions}).loadChart()
	if err != nil {
		t.Fatalf("loadChart: %v", err)
	}
	if loaded == nil {
		t.Fatal("loadChart returned no chart")
	}
}

// A binary whose archive is not the pinned one must refuse to install, not
// install something else.
func TestLoadChartRefusesAnArchiveThatIsNotThePinnedOne(t *testing.T) {
	versions, err := deploy.Load()
	if err != nil {
		t.Fatalf("deploy.Load: %v", err)
	}
	versions.ProjectChartSHA256 = strings.Repeat("0", 64)

	_, err = (&Engine{versions: versions}).loadChart()
	if err == nil {
		t.Fatal("loadChart accepted an archive whose checksum is not the pinned one")
	}
	if !strings.Contains(err.Error(), versions.ProjectChartSHA256) {
		t.Errorf("the error does not name the pinned checksum: %v", err)
	}
}

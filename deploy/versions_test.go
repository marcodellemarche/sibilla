package deploy

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestLoadSetsEveryKeyTheEngineNeeds(t *testing.T) {
	versions, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	checks := []struct {
		key   string
		value string
	}{
		{"PROJECT_CHART", versions.ProjectChart},
		{"CHART_VERSION", versions.ChartVersion},
		{"PROJECT_CHART_SHA256", versions.ProjectChartSHA256},
		{"OPERATOR_CHART", versions.OperatorChart},
		{"OPERATOR_CHART_SHA256", versions.OperatorChartSHA256},
		{"K3S_IMAGE", versions.K3SImage},
		{"K3S_VERSION", versions.K3SVersion},
		{"K3S_SHA256_AMD64", versions.K3SSHA256AMD64},
		{"K3S_SHA256_ARM64", versions.K3SSHA256ARM64},
		{"HELM_VERSION", versions.HelmVersion},
		{"HELM_TARBALL_SHA256_AMD64", versions.HelmTarballSHA256AMD64},
		{"HELM_SHA256_AMD64", versions.HelmSHA256AMD64},
		{"HELM_TARBALL_SHA256_ARM64", versions.HelmTarballSHA256ARM64},
		{"HELM_SHA256_ARM64", versions.HelmSHA256ARM64},
		{"UBUNTU_IMAGE_URL", versions.UbuntuImageURL},
		{"UBUNTU_IMAGE_SHA256", versions.UbuntuImageSHA256},
		{"QEMU_NIXPKGS", versions.QemuNixpkgs},
		{"QEMU_VERSION", versions.QemuVersion},
	}
	for _, check := range checks {
		if check.value == "" {
			t.Errorf("%s is empty, the engine needs it", check.key)
		}
	}
	if versions.InotifyWanted <= 0 {
		t.Errorf("INOTIFY_WANTED is %d, want a positive number", versions.InotifyWanted)
	}
	if len(versions.PreloadImages) == 0 {
		t.Error("PRELOAD_IMAGES is empty")
	}
	// The frame's stylesheet reads this image's markup, and env-up preloads it,
	// so the two lines have to name the same tag.
	if !slices.Contains(versions.PreloadImages, versions.StudioImage) {
		t.Errorf("STUDIO is %q and PRELOAD_IMAGES holds no such image: %v", versions.StudioImage, versions.PreloadImages)
	}
}

func TestLoadPinsNoMovingTag(t *testing.T) {
	versions, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	images := append([]string{versions.K3SImage, versions.MailpitImage, versions.PlatformPostgresImage, versions.SibillaAPIBuildImage, versions.CliShadowPostgresImage, versions.StudioImage}, versions.PreloadImages...)
	for _, image := range images {
		if image == "latest" || len(image) > 7 && image[len(image)-7:] == ":latest" {
			t.Errorf("image %q uses the latest tag, every version is pinned", image)
		}
	}
	// The CLI's shadow Postgres runs on the e2e host with only the CLI to
	// watch it, but the same rule holds: the digest is the pin.
	if !strings.Contains(versions.CliShadowPostgresImage, "@sha256:") {
		t.Errorf("CLI_SHADOW_POSTGRES_IMAGE %q is not pinned by digest", versions.CliShadowPostgresImage)
	}
	// The runtime base of the API image is pinned by digest: with only a tag the
	// image we ship can change underneath the pin.
	if !strings.Contains(versions.SibillaAPIRuntimeImage, "@sha256:") {
		t.Errorf("SIBILLA_API_RUNTIME_IMAGE %q is not pinned by digest", versions.SibillaAPIRuntimeImage)
	}
	// The Node stage of the console image builds the application, so a moving
	// tag there would ship a build nobody chose.
	if !strings.Contains(versions.SibillaConsoleNodeImage, "@sha256:") {
		t.Errorf("SIBILLA_CONSOLE_NODE_IMAGE %q is not pinned by digest", versions.SibillaConsoleNodeImage)
	}
}

func TestParseReadsAQuotedMultiLineValue(t *testing.T) {
	values, err := parse("A=1\n# comment\nB=\"\n  one\n  two\n\"\nC=x\n")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	want := map[string]string{"A": "1", "B": "\n  one\n  two\n", "C": "x"}
	for key, value := range want {
		if values[key] != value {
			t.Errorf("%s = %q, want %q", key, values[key], value)
		}
	}
}

func TestParseRefusesAnUnclosedQuote(t *testing.T) {
	if _, err := parse("A=\"\nnever closed\n"); err == nil {
		t.Fatal("parse accepted a quote that never closes")
	}
}

func TestProjectPostgresVersionMatchesThePreloadedImage(t *testing.T) {
	versions, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	// The Management API reports this as a project's database version, so it has
	// to be the Postgres the operator really runs: the image the environment
	// preloads.
	want := "supabase/postgres:" + versions.ProjectPostgresVersion
	for _, image := range versions.PreloadImages {
		if image == want {
			return
		}
	}
	t.Errorf("no %s among the preloaded images %v", want, versions.PreloadImages)
}

// TestMcpServerVersionMatchesTheE2ePin keeps the version the suite spawns and
// the one versions.env names the same, so a bump lands in both or neither.
func TestMcpServerVersionMatchesTheE2ePin(t *testing.T) {
	versions, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	contents, err := os.ReadFile(filepath.Join("..", "e2e", "package.json"))
	if err != nil {
		t.Fatalf("read e2e/package.json: %v", err)
	}
	pinned := regexp.MustCompile(`"@supabase/mcp-server-supabase": "([^"]+)"`).FindSubmatch(contents)
	if pinned == nil {
		t.Fatal("e2e/package.json pins no @supabase/mcp-server-supabase")
	}
	if versions.McpServerVersion != string(pinned[1]) {
		t.Fatalf("MCP_SERVER_VERSION is %q, e2e/package.json pins %q: bump the pin in deploy/versions.env",
			versions.McpServerVersion, pinned[1])
	}
}

// TestSupabaseCliVersionMatchesTheE2ePin keeps the CLI sibilla runs and the one
// the suite installs the same, so a bump lands in both or neither.
func TestSupabaseCliVersionMatchesTheE2ePin(t *testing.T) {
	versions, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	contents, err := os.ReadFile(filepath.Join("..", "e2e", "package.json"))
	if err != nil {
		t.Fatalf("read e2e/package.json: %v", err)
	}
	pinned := regexp.MustCompile(`"supabase": "([^"]+)"`).FindSubmatch(contents)
	if pinned == nil {
		t.Fatal("e2e/package.json pins no supabase CLI")
	}
	if versions.SupabaseCliVersion != string(pinned[1]) {
		t.Fatalf("SUPABASE_CLI_VERSION is %q, e2e/package.json pins %q: bump the pin in deploy/versions.env",
			versions.SupabaseCliVersion, pinned[1])
	}
}

// TestSupabaseCliPinsEveryPlatform keeps the four archives we can run the CLI on
// pinned by checksum, so a download is checked before it is unpacked.
func TestSupabaseCliPinsEveryPlatform(t *testing.T) {
	versions, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	for _, platform := range []string{"linux/amd64", "linux/arm64", "darwin/amd64", "darwin/arm64"} {
		checksum := versions.SupabaseCliSHA256[platform]
		if len(checksum) != 64 {
			t.Errorf("SUPABASE_CLI_SHA256 for %s is %q, want a SHA-256", platform, checksum)
		}
	}
}

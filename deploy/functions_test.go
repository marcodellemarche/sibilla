package deploy

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// cliBinary is where the pinned CLI's native binary lives once the e2e suite's
// dependencies are installed. The tag it bundles functions with is compiled into
// it.
func cliBinary(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "e2e", "node_modules", "@supabase"))
	if err != nil {
		t.Fatalf("find the CLI package: %v", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Skipf("the pinned CLI is not installed (%s): run make e2e-deps", root)
	}
	for _, entry := range entries {
		if !regexp.MustCompile(`^cli-linux-`).MatchString(entry.Name()) {
			continue
		}
		binary := filepath.Join(root, entry.Name(), "bin", "supabase")
		if _, err := os.Stat(binary); err == nil {
			return binary
		}
	}
	t.Skipf("no CLI binary under %s: run make e2e-deps", root)
	return ""
}

// edgeRuntimeTagInCLI is the tag of the Edge Runtime image the CLI's own
// Dockerfile names, as it appears in the binary.
var edgeRuntimeTagInCLI = regexp.MustCompile(`supabase/edge-runtime:(v[0-9]+\.[0-9]+\.[0-9]+)`)

// TestEdgeRuntimeImageFollowsTheCLI is the check of decision 0016: bumping the
// CLI pin without bumping the runtime would serve eszips a runtime of another
// version wrote.
func TestEdgeRuntimeImageFollowsTheCLI(t *testing.T) {
	versions, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	binary := cliBinary(t)
	contents, err := os.ReadFile(binary)
	if err != nil {
		t.Fatalf("read the CLI binary %s: %v", binary, err)
	}
	match := edgeRuntimeTagInCLI.FindSubmatch(contents)
	if match == nil {
		t.Fatalf("%s names no supabase/edge-runtime tag: the CLI's bundler image is not where this check expects it", binary)
	}
	bundled := string(match[1])

	pinned := versions.EdgeRuntimeImage
	want := "supabase/edge-runtime:" + bundled
	if pinned != want {
		t.Fatalf("EDGE_RUNTIME_IMAGE is %q, but the pinned CLI bundles functions with %q: bump the pin in deploy/versions.env",
			pinned, bundled)
	}
}

// TestCLIBundlerImageIsTheRuntimeTheCLIBundlesWith keeps the preloaded bundler
// image and the runtime pin on the same version, and pins the bundler by digest.
func TestCLIBundlerImageIsTheRuntimeTheCLIBundlesWith(t *testing.T) {
	versions, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if !regexp.MustCompile(`@sha256:[0-9a-f]{64}$`).MatchString(versions.CliBundlerImage) {
		t.Errorf("CLI_BUNDLER_IMAGE %q is not pinned by digest", versions.CliBundlerImage)
	}
	runtimeTag := versions.EdgeRuntimeImage[strings.LastIndex(versions.EdgeRuntimeImage, ":")+1:]
	if !strings.Contains(versions.CliBundlerImage, "supabase/edge-runtime:"+runtimeTag+"@") {
		t.Errorf("CLI_BUNDLER_IMAGE %q is not the %s the runtime pin names", versions.CliBundlerImage, runtimeTag)
	}
}

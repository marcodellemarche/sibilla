package main

// The /cli/ route: the four binaries, their checksums, and the version the image
// was built from.

import (
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// cliFolder writes a folder of the shape the console's image carries.
func cliFolder(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	return dir
}

func consoleWithCLI(t *testing.T, cliDir string) http.Handler {
	t.Helper()
	fake := newFakeAPI(t, "console@example.com", "a good password")
	srv, err := newServer(newClient(fake.server.URL), newSessionStore(0), log.New(io.Discard, "", 0), nil, testConsoleURL, cliDir)
	if err != nil {
		t.Fatalf("build the console: %v", err)
	}
	return srv.routes()
}

func get(t *testing.T, handler http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func TestCLIRouteServesTheFourBinariesAndTheChecksums(t *testing.T) {
	binaries := map[string]string{
		"sibilla-linux-amd64":  "the linux amd64 binary",
		"sibilla-linux-arm64":  "the linux arm64 binary",
		"sibilla-darwin-amd64": "the darwin amd64 binary",
		"sibilla-darwin-arm64": "the darwin arm64 binary",
	}
	files := map[string]string{"SHA256SUMS": "# sibilla 1.2.3\nabc  sibilla-linux-amd64\n"}
	for name, body := range binaries {
		files[name] = body
	}
	handler := consoleWithCLI(t, cliFolder(t, files))

	for name, body := range binaries {
		rec := get(t, handler, "/cli/"+name)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /cli/%s = %d, want 200", name, rec.Code)
		}
		if rec.Body.String() != body {
			t.Errorf("GET /cli/%s answered %q", name, rec.Body.String())
		}
		if got := rec.Header().Get("Content-Type"); got != "application/octet-stream" {
			t.Errorf("GET /cli/%s has Content-Type %q", name, got)
		}
	}

	rec := get(t, handler, "/cli/SHA256SUMS")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /cli/SHA256SUMS = %d, want 200", rec.Code)
	}
	if !strings.HasPrefix(rec.Body.String(), "# sibilla 1.2.3\n") {
		t.Errorf("the checksums are %q", rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/plain") {
		t.Errorf("the checksums have Content-Type %q", got)
	}
}

// The route takes the four names and nothing else: a path never leaves the
// folder, and a name that is not one of the four is a 404 even when a file of
// that name is there.
func TestCLIRouteRefusesEveryOtherName(t *testing.T) {
	dir := cliFolder(t, map[string]string{
		"sibilla-linux-amd64": "linux amd64",
		"../secret":           "a file outside the folder",
		"sibilla-windows.exe": "not one of the four",
	})
	handler := consoleWithCLI(t, dir)

	for _, path := range []string{
		"/cli/sibilla-windows.exe",
		"/cli/../secret",
		"/cli/%2e%2e%2fsecret",
		"/cli/",
		"/cli/sibilla-linux-amd64/SHA256SUMS",
	} {
		if rec := get(t, handler, path); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, rec.Code)
		}
	}
}

// The version the image was built from reaches a runner in a header, and it is
// the same string the CLI binaries carry: a runner checks the two agree.
func TestEveryAnswerCarriesTheBuildVersion(t *testing.T) {
	handler := consoleWithCLI(t, cliFolder(t, map[string]string{"SHA256SUMS": "# sibilla dev\n"}))
	rec := get(t, handler, "/cli/SHA256SUMS")
	if got := rec.Header().Get("X-Sibilla-Version"); got != version {
		t.Fatalf("X-Sibilla-Version is %q and the binary says %q", got, version)
	}
}

// A console whose image carries no binaries says so, rather than answering an
// empty file a runner would run.
func TestCLIRouteWithoutAFolderIs503(t *testing.T) {
	handler := consoleWithCLI(t, "")
	rec := get(t, handler, "/cli/sibilla-linux-amd64")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "SIBILLA_CLI_DIR") {
		t.Errorf("the refusal does not name SIBILLA_CLI_DIR: %q", rec.Body.String())
	}
}

// A folder that is there and a name that is not one of its files is a 404, not a
// 500: an image of another version is a console to fix, not a broken request.
func TestCLIRouteWithoutTheFileIs404(t *testing.T) {
	handler := consoleWithCLI(t, cliFolder(t, map[string]string{"SHA256SUMS": "# sibilla dev\n"}))
	if rec := get(t, handler, "/cli/sibilla-linux-amd64"); rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

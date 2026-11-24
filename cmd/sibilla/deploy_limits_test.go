package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sibilla/internal/config"
	"sibilla/internal/siterules"
)

func TestDeployRefusesAFolderOverALimit(t *testing.T) {
	long := strings.Repeat("a", 200)
	cases := []struct {
		name  string
		build func(t *testing.T, dir string)
		want  string
	}{
		{"too many files", func(t *testing.T, dir string) {
			for i := range siterules.MaxFiles {
				writeSiteFile(t, filepath.Join(dir, fmt.Sprintf("f%d", i)), nil)
			}
		}, "the folder holds 5001 files, and a deploy can hold at most 5000"},
		{"too many bytes", func(t *testing.T, dir string) {
			for i := range 4 {
				sparse(t, filepath.Join(dir, fmt.Sprintf("f%d", i)), siterules.MaxFile)
			}
		}, "a deploy can be at most 100.0 MiB"},
		{"a path too long", func(t *testing.T, dir string) {
			deep := filepath.Join(dir, long, long, long, long, long)
			if err := os.MkdirAll(deep, 0o755); err != nil {
				t.Fatal(err)
			}
			writeSiteFile(t, filepath.Join(deep, long), nil)
		}, long + ": a path is longer than 1024 bytes"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			h := newSiteHarness(t)
			folder := siteFolderAt(t, map[string]string{"index.html": "x"})
			test.build(t, folder)
			if code := h.run("deploy", folder, "--project", testProjectRef); code != exitFailure {
				t.Fatalf("exit = %d, want 1: %s", code, h.stderr())
			}
			if !strings.Contains(h.stderr(), test.want) {
				t.Errorf("the error does not say %q: %s", test.want, h.stderr())
			}
			if len(h.requestPaths()) != 0 {
				t.Errorf("a refused folder reached the platform: %v", h.requestPaths())
			}
		})
	}
}

func TestDeployRefusesAnArchiveOverTheCompressedLimit(t *testing.T) {
	// Random bytes compress to a little more than themselves, so a folder at the
	// unpacked limit is over the compressed one.
	h := newSiteHarness(t)
	folder := siteFolderAt(t, map[string]string{"index.html": ""})
	body := make([]byte, siterules.MaxFile)
	for i := range siterules.MaxUnpacked / siterules.MaxFile {
		if _, err := rand.Read(body); err != nil {
			t.Fatal(err)
		}
		writeSiteFile(t, filepath.Join(folder, fmt.Sprintf("f%d", i)), body)
	}
	if code := h.run("deploy", folder, "--project", testProjectRef); code != exitFailure {
		t.Fatalf("exit = %d, want 1: %s", code, h.stderr())
	}
	if !strings.Contains(h.stderr(), "even compressed") {
		t.Errorf("the error is not about the compressed body: %s", h.stderr())
	}
	if h.requestsWithBody() != 0 {
		t.Error("an archive over the limit was uploaded")
	}
}

func TestArchiveSaysWhichSideFailed(t *testing.T) {
	// A descriptor that refuses writes stands for a full disk: the folder is fine.
	readOnly, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = readOnly.Close() })
	if _, err := (&boundedWriter{w: readOnly, limit: 10}).Write([]byte("x")); err == nil ||
		!strings.Contains(err.Error(), "cannot write the archive") {
		t.Errorf("a write that failed says %v", err)
	}

	closed, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	_ = closed.Close()
	var reading *folderReadError
	if _, err := (folderReader{closed}).Read(make([]byte, 1)); !errors.As(err, &reading) {
		t.Errorf("a read that failed is %T, want a *folderReadError", err)
	}
}

func TestRollbackThatMayHaveHappenedSaysSo(t *testing.T) {
	cases := []struct {
		name     string
		rollback http.HandlerFunc
		want     string
	}{
		{"a 5xx", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }, "502"},
		{"a connection that breaks", func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, "broke before it answered"},
		{"no answer", func(_ http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
		}, "did not answer in time"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			h := newSiteHarness(t)
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/rollback") {
					test.rollback(w, r)
					return
				}
				h.serve(w, r)
			}))
			t.Cleanup(server.Close)
			h.usePlatform(server)
			h.tuneClient = func(client *config.Client) { client.Timeout = time.Second }

			if code := h.run("rollback", "--project", testProjectRef); code != exitFailure {
				t.Fatalf("exit = %d, want 1: %s", code, h.stderr())
			}
			for _, want := range []string{test.want, "the rollback may have happened"} {
				if !strings.Contains(h.stderr(), want) {
					t.Errorf("the error does not say %q: %s", want, h.stderr())
				}
			}
		})
	}
}

func writeSiteFile(t *testing.T, path string, body []byte) {
	t.Helper()
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
}

// sparse makes a file of a size without writing it.
func sparse(t *testing.T, path string, size int64) {
	t.Helper()
	writeSiteFile(t, path, nil)
	if err := os.Truncate(path, size); err != nil {
		t.Fatal(err)
	}
}

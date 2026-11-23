package supabasecli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// release is a gzip of a tar with the named files in it.
func release(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var tarred bytes.Buffer
	writer := tar.NewWriter(&tarred)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	for _, name := range names {
		header := &tar.Header{Name: name, Mode: 0o755, Size: int64(len(files[name]))}
		if err := writer.WriteHeader(header); err != nil {
			t.Fatalf("write the header: %v", err)
		}
		if _, err := writer.Write(files[name]); err != nil {
			t.Fatalf("write the file: %v", err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close the tar: %v", err)
	}
	var compressed bytes.Buffer
	gzipWriter := gzip.NewWriter(&compressed)
	if _, err := gzipWriter.Write(tarred.Bytes()); err != nil {
		t.Fatalf("gzip: %v", err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatalf("close the gzip: %v", err)
	}
	return compressed.Bytes()
}

func checksumOf(contents []byte) string {
	sum := sha256.Sum256(contents)
	return hex.EncodeToString(sum[:])
}

// finder is a finder whose cache is a temporary directory and whose download is
// the given handler.
func finder(t *testing.T, archive []byte, handler http.HandlerFunc) (*Finder, string) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv(Env, "")

	f := &Finder{
		Pins: Pins{
			Version:   "3.2.0",
			Checksums: map[string]string{"linux/amd64": checksumOf(archive)},
		},
		GOOS:   "linux",
		Arch:   "amd64",
		Getenv: os.Getenv,
		Client: server.Client(),
	}
	// The release URL is the real one; the test's own server stands in for it.
	f.Client.Transport = rewriteTo(server.URL)
	return f, cache
}

// rewriteTo sends every request to the test server, so the finder keeps building
// the release URL it builds in production.
func rewriteTo(base string) http.RoundTripper {
	return roundTripFunc(func(request *http.Request) (*http.Response, error) {
		rewritten := request.Clone(request.Context())
		rewritten.URL.Scheme = "http"
		rewritten.URL.Host = strings.TrimPrefix(base, "http://")
		return http.DefaultTransport.RoundTrip(rewritten)
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) { return f(request) }

func TestAGoodDownloadIsCheckedAndKept(t *testing.T) {
	archive := release(t, map[string][]byte{"supabase": []byte("the binary")})
	var requests int
	f, cache := finder(t, archive, func(w http.ResponseWriter, r *http.Request) {
		requests++
		if !strings.Contains(r.URL.Path, "/v3.2.0/supabase_3.2.0_linux_amd64.tar.gz") {
			t.Errorf("the finder asked for %s", r.URL.Path)
		}
		_, _ = w.Write(archive)
	})

	path, err := f.Path()
	if err != nil {
		t.Fatalf("Path: %v", err)
	}
	want := filepath.Join(cache, "sibilla", "supabase-cli", "3.2.0-linux-amd64", "supabase")
	if path != want {
		t.Fatalf("Path = %q, want %q", path, want)
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the binary: %v", err)
	}
	if string(contents) != "the binary" {
		t.Fatalf("the binary is %q", contents)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("the binary is %o, not executable", info.Mode().Perm())
	}

	// A second run does not download again.
	if _, err := f.Path(); err != nil {
		t.Fatalf("Path: %v", err)
	}
	if requests != 1 {
		t.Fatalf("the finder downloaded %d times, want once", requests)
	}
}

func TestAWrongChecksumIsNotUnpacked(t *testing.T) {
	archive := release(t, map[string][]byte{"supabase": []byte("the binary")})
	f, cache := finder(t, archive, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("something else"))
	})

	_, err := f.Path()
	if err == nil {
		t.Fatal("a wrong checksum was accepted")
	}
	var wrong ErrChecksum
	if !errors.As(err, &wrong) {
		t.Fatalf("the error is %T, want ErrChecksum", err)
	}
	if wrong.Want != checksumOf(archive) {
		t.Fatalf("the error says the pin is %q", wrong.Want)
	}
	if _, err := os.Stat(filepath.Join(cache, "sibilla", "supabase-cli", "3.2.0-linux-amd64", "supabase")); !os.IsNotExist(err) {
		t.Fatal("a binary was written from an archive that failed its checksum")
	}
}

func TestATruncatedDownloadIsAnError(t *testing.T) {
	archive := release(t, map[string][]byte{"supabase": []byte("the binary")})
	f, _ := finder(t, archive, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000")
		_, _ = w.Write(archive[:10])
	})
	if _, err := f.Path(); err == nil {
		t.Fatal("a truncated download was accepted")
	}
}

func TestAnArchiveWithAnotherFileIsRefused(t *testing.T) {
	archive := release(t, map[string][]byte{"supabase": []byte("x"), "README.md": []byte("y")})
	f, _ := finder(t, archive, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(archive)
	})
	_, err := f.Path()
	if err == nil {
		t.Fatal("an archive with a second file was accepted")
	}
	var extractErr ErrExtract
	if !errors.As(err, &extractErr) {
		t.Fatalf("the error is %T, want ErrExtract", err)
	}
}

func TestAnOversizedBinaryIsRefused(t *testing.T) {
	big := make([]byte, maxBinary+1)
	archive := release(t, map[string][]byte{"supabase": big})
	f, _ := finder(t, archive, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(archive)
	})
	_, err := f.Path()
	if err == nil {
		t.Fatal("an oversized binary was accepted")
	}
	var extractErr ErrExtract
	if !errors.As(err, &extractErr) {
		t.Fatalf("the error is %T, want ErrExtract", err)
	}
}

func TestAnArchiveWithNoBinaryIsRefused(t *testing.T) {
	archive := release(t, map[string][]byte{"README.md": []byte("y")})
	f, _ := finder(t, archive, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(archive)
	})
	if _, err := f.Path(); err == nil {
		t.Fatal("an archive with no binary was accepted")
	}
}

func TestAFailedDownloadIsAnError(t *testing.T) {
	archive := release(t, map[string][]byte{"supabase": []byte("x")})
	f, _ := finder(t, archive, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	_, err := f.Path()
	if err == nil {
		t.Fatal("a 404 was accepted")
	}
	var download ErrDownload
	if !errors.As(err, &download) {
		t.Fatalf("the error is %T, want ErrDownload", err)
	}
}

func TestAPlatformWithNoPin(t *testing.T) {
	f := &Finder{Pins: Pins{Version: "3.2.0", Checksums: map[string]string{}}, GOOS: "plan9", Arch: "mips", Getenv: os.Getenv}
	_, err := f.Path()
	var noPin ErrNoPin
	if !errors.As(err, &noPin) {
		t.Fatalf("the error is %T, want ErrNoPin", err)
	}
}

// fakeBinary writes a script whose --version prints the given line.
func fakeBinary(t *testing.T, dir, printed string) string {
	t.Helper()
	path := filepath.Join(dir, "supabase")
	script := "#!/bin/sh\necho " + printed + "\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write the fake binary: %v", err)
	}
	return path
}

func TestTheChosenBinaryMustBeThePin(t *testing.T) {
	dir := t.TempDir()
	good := fakeBinary(t, dir, "3.2.0")
	f := &Finder{
		Pins: Pins{Version: "3.2.0", Checksums: map[string]string{"linux/amd64": strings.Repeat("a", 64)}},
		GOOS: "linux",
		Arch: "amd64",
		Getenv: func(name string) string {
			if name == Env {
				return good
			}
			return ""
		},
	}
	path, err := f.Path()
	if err != nil {
		t.Fatalf("Path: %v", err)
	}
	if path != good {
		t.Fatalf("Path = %q, want %q", path, good)
	}

	other := filepath.Join(t.TempDir(), "supabase")
	if err := os.WriteFile(other, []byte("#!/bin/sh\necho 3.1.0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.Getenv = func(string) string { return other }
	_, err = f.Path()
	var wrongVersion ErrVersion
	if !errors.As(err, &wrongVersion) {
		t.Fatalf("the error is %T, want ErrVersion", err)
	}
	if wrongVersion.Got != "3.1.0" || wrongVersion.Want != "3.2.0" {
		t.Fatalf("the error names %q and %q", wrongVersion.Got, wrongVersion.Want)
	}
}

func TestTheChosenBinaryThatIsNotThere(t *testing.T) {
	f := &Finder{
		Pins:   Pins{Version: "3.2.0", Checksums: map[string]string{"linux/amd64": strings.Repeat("a", 64)}},
		GOOS:   "linux",
		Arch:   "amd64",
		Getenv: func(string) string { return filepath.Join(t.TempDir(), "nothing") },
	}
	if _, err := f.Path(); err == nil {
		t.Fatal("a path that is not there was accepted")
	}
}

func TestReleaseURLIsThePinnedOne(t *testing.T) {
	got := ReleaseURL("3.2.0", "linux", "arm64")
	want := "https://github.com/supabase/cli/releases/download/v3.2.0/supabase_3.2.0_linux_arm64.tar.gz"
	if got != want {
		t.Fatalf("ReleaseURL = %q, want %q", got, want)
	}
}

func TestCacheDirFollowsXDG(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", "/tmp/cache")
	dir, err := CacheDir("3.2.0", "darwin", "arm64")
	if err != nil {
		t.Fatalf("CacheDir: %v", err)
	}
	if dir != filepath.Join("/tmp/cache", "sibilla", "supabase-cli", "3.2.0-darwin-arm64") {
		t.Fatalf("CacheDir = %q", dir)
	}
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("HOME", "/tmp/home")
	dir, err = CacheDir("3.2.0", "linux", "amd64")
	if err != nil {
		t.Fatalf("CacheDir: %v", err)
	}
	if dir != filepath.Join("/tmp/home", ".cache", "sibilla", "supabase-cli", "3.2.0-linux-amd64") {
		t.Fatalf("CacheDir = %q", dir)
	}
}

func TestTwoFirstRunsAtOnceDoNotBreakEachOther(t *testing.T) {
	archive := release(t, map[string][]byte{"supabase": []byte("the binary")})
	f, cache := finder(t, archive, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(archive)
	})
	done := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			_, err := f.Path()
			done <- err
		}()
	}
	for i := 0; i < 2; i++ {
		if err := <-done; err != nil {
			t.Fatalf("a concurrent first run failed: %v", err)
		}
	}
	path := filepath.Join(cache, "sibilla", "supabase-cli", "3.2.0-linux-amd64", "supabase")
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the binary: %v", err)
	}
	if string(contents) != "the binary" {
		t.Fatalf("the binary is %q", contents)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			t.Errorf("a temporary file was left behind: %s", entry.Name())
		}
	}
}

func TestTheChosenBinaryIsLookedAtBeforeThePin(t *testing.T) {
	// A platform this build has no archive for: the way out is the variable, so
	// it has to work there.
	dir := t.TempDir()
	chosen := fakeBinary(t, dir, "3.2.0")
	f := &Finder{
		Pins:   Pins{Version: "3.2.0", Checksums: map[string]string{}},
		GOOS:   "plan9",
		Arch:   "mips",
		Getenv: func(string) string { return chosen },
	}
	path, err := f.Path()
	if err != nil {
		t.Fatalf("Path: %v", err)
	}
	if path != chosen {
		t.Fatalf("Path = %q, want %q", path, chosen)
	}
}

func TestABareNameIsMadeAbsoluteAndNeverLookedUpInPATH(t *testing.T) {
	dir := t.TempDir()
	fakeBinary(t, dir, "3.2.0")
	// The binary is in the working directory only, and PATH is not what finds
	// it: the name is made absolute against the working directory.
	working, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(working) })

	f := &Finder{
		Pins: Pins{Version: "3.2.0", Checksums: map[string]string{"linux/amd64": strings.Repeat("a", 64)}},
		GOOS: "linux",
		Arch: "amd64",
		Getenv: func(name string) string {
			if name == Env {
				return "supabase"
			}
			return ""
		},
	}
	path, err := f.Path()
	if err != nil {
		t.Fatalf("Path: %v", err)
	}
	if !filepath.IsAbs(path) {
		t.Fatalf("Path = %q, which is not absolute", path)
	}
	if path != filepath.Join(dir, "supabase") {
		t.Fatalf("Path = %q, want the working directory's own", path)
	}

	// A name that is not in the working directory is not found through PATH.
	f.Getenv = func(name string) string {
		if name == Env {
			return "definitely-not-here"
		}
		return ""
	}
	if _, err := f.Path(); err == nil {
		t.Fatal("a bare name was found through PATH")
	}
}

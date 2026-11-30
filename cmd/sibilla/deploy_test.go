package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"sibilla/internal/config"
	"sibilla/internal/siterules"
)

// siteHarness is one run against a fake platform that keeps the deploys a real
// one would: the CLI's own requests, their bodies, and the answer each route
// gives.
type siteHarness struct {
	*harness

	mu       sync.Mutex
	requests []recordedRequest
	deploys  []recordedDeploy
	live     int
	// refusals overrides an answer by route, so a test can make the platform say
	// no.
	refusals map[string]siteRefusal
	// delays slows one route down, by "METHOD /path".
	delays map[string]time.Duration
	// redirects answers a route with a 307 to a path of the same server, and
	// redirectTo with a 307 to an address of another one.
	redirects  map[string]string
	redirectTo map[string]string
	// slowReads and slowEvery make the server read a body in pieces, so the
	// transfer itself takes a while with bytes moving all along.
	slowReads  int
	slowEvery  time.Duration
	readSlowly int
	// stallUploads makes the server stop reading a body and never answer, until
	// stalled is closed at the end of the test.
	stallUploads bool
	stalled      chan struct{}
	// domains are the project's custom domains, in the order they were added.
	domains []string
	// apps is the fake platform's side of apps: image deploys, variables,
	// pull credentials and logs.
	apps fakeApps
}

type recordedRequest struct {
	method string
	path   string
	header http.Header
	body   []byte
}

type recordedDeploy struct {
	number int
	files  int
	bytes  int64
	// image is set for a deploy of an image, with its state and how many reads
	// it takes to settle.
	image  string
	state  string
	reason string
	polls  int
}

// siteRefusal is the answer a route gives instead of its own: a message of ours,
// or raw bytes for a server that is not this platform.
type siteRefusal struct {
	status  int
	message string
	raw     string
}

const testProjectRef = "kxwqnbrmtzvphlgdacfe"

// newSiteHarness is a signed-in run against a fake platform with one healthy
// project.
func newSiteHarness(t *testing.T) *siteHarness {
	t.Helper()
	h := &siteHarness{
		harness:    newHarness(t),
		refusals:   map[string]siteRefusal{},
		delays:     map[string]time.Duration{},
		redirects:  map[string]string{},
		redirectTo: map[string]string{},
	}
	h.signIn()

	server := httptest.NewTLSServer(http.HandlerFunc(h.serve))
	t.Cleanup(server.Close)
	h.usePlatform(server)
	return h
}

// serve is the fake platform: the project list, the site, its deploys and its
// rollbacks.
func (h *siteHarness) serve(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	slow, every, stall := h.slowReads, h.slowEvery, h.stallUploads
	// Only the upload is read this way: the two reads before it answer at once,
	// so a stall here is the body's and nothing else's.
	if strings.HasSuffix(r.URL.Path, "/deploys") {
		if slow > 0 {
			h.readSlowly++
		}
	} else {
		slow, every, stall = 0, 0, false
	}
	h.mu.Unlock()

	var body []byte
	switch {
	case stall:
		// Read nothing and answer nothing: the client has bytes left to send and
		// no one to take them. The handler leaves when the test is over, so the
		// server can close.
		<-h.stalled
		return
	case slow > 0:
		chunk := make([]byte, slow)
		for {
			n, err := r.Body.Read(chunk)
			body = append(body, chunk[:n]...)
			if err != nil {
				break
			}
			time.Sleep(every)
		}
	default:
		body, _ = io.ReadAll(r.Body)
	}
	h.mu.Lock()
	h.requests = append(h.requests, recordedRequest{method: r.Method, path: r.URL.Path, header: r.Header.Clone(), body: body})
	key := r.Method + " " + r.URL.Path
	refusal, refused := h.refusals[key]
	delay := h.delays[key]
	h.mu.Unlock()

	if target, redirected := h.redirectTo[key]; redirected {
		w.Header().Set("Location", target)
		w.WriteHeader(http.StatusTemporaryRedirect)
		return
	}
	if target, redirected := h.redirects[key]; redirected {
		w.Header().Set("Location", target)
		w.WriteHeader(http.StatusTemporaryRedirect)
		return
	}
	if refused {
		if refusal.raw != "" {
			w.WriteHeader(refusal.status)
			_, _ = w.Write([]byte(refusal.raw))
			return
		}
		writeJSONAnswer(w, refusal.status, map[string]string{"message": refusal.message})
		return
	}
	if delay > 0 {
		time.Sleep(delay)
	}

	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/projects":
		writeJSONAnswer(w, http.StatusOK, []map[string]string{
			{"ref": testProjectRef, "name": "notes", "status": "ACTIVE_HEALTHY"},
		})
	case r.Method == http.MethodGet && r.URL.Path == "/platform/projects/"+testProjectRef+"/site":
		h.mu.Lock()
		live := h.live
		h.mu.Unlock()
		answer := map[string]any{"url": "https://" + testProjectRef + ".site.sibilla.localhost", "live": nil, "pending": nil, "deploys": h.renderDeploys()}
		if live > 0 {
			answer["live"] = live
		}
		if pending := h.pendingDeploy(); pending > 0 {
			answer["pending"] = pending
		}
		writeJSONAnswer(w, http.StatusOK, answer)
	case r.Method == http.MethodPost && r.URL.Path == "/platform/projects/"+testProjectRef+"/site/deploys" &&
		r.Header.Get("Content-Type") == "application/json":
		h.serveImageDeploy(w, body)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/platform/projects/"+testProjectRef+"/site/deploys/"):
		h.serveDeploy(w, strings.TrimPrefix(r.URL.Path, "/platform/projects/"+testProjectRef+"/site/deploys/"))
	case strings.HasPrefix(r.URL.Path, "/platform/projects/"+testProjectRef+"/app/"):
		h.serveApp(w, r, body)
	case r.Method == http.MethodPost && r.URL.Path == "/platform/projects/"+testProjectRef+"/site/deploys":
		if r.Header.Get("Content-Type") != "application/gzip" {
			writeJSONAnswer(w, http.StatusUnsupportedMediaType, map[string]string{"message": "the deploy must be sent as a gzipped tar"})
			return
		}
		files, size, err := readArchive(body)
		if err != nil {
			writeJSONAnswer(w, http.StatusBadRequest, map[string]string{"message": err.Error()})
			return
		}
		h.mu.Lock()
		h.deploys = append(h.deploys, recordedDeploy{number: len(h.deploys) + 1, files: files, bytes: size})
		h.live = len(h.deploys)
		number := h.live
		h.mu.Unlock()
		writeJSONAnswer(w, http.StatusCreated, map[string]any{
			"url":    "https://" + testProjectRef + ".site.sibilla.localhost",
			"number": number, "files": files, "bytes": size, "live": true,
		})
	case r.Method == http.MethodPost && r.URL.Path == "/platform/projects/"+testProjectRef+"/site/rollback":
		var request struct {
			Number *int `json:"number"`
		}
		_ = json.Unmarshal(body, &request)
		h.mu.Lock()
		defer h.mu.Unlock()
		target := h.live - 1
		if request.Number != nil {
			target = *request.Number
		}
		if len(h.deploys) == 0 {
			writeJSONAnswer(w, http.StatusConflict, map[string]string{"message": "nothing is live yet"})
			return
		}
		if target < 1 || target > len(h.deploys) {
			writeJSONAnswer(w, http.StatusNotFound, map[string]string{"message": "deploy " + strconv.Itoa(target) + " does not exist"})
			return
		}
		if h.deploys[target-1].image != "" {
			h.replacePending(target)
			deploy := &h.deploys[target-1]
			deploy.state, deploy.reason, deploy.polls = "pending", "", 0
			answer := h.renderDeploy(*deploy)
			answer["url"] = "https://" + testProjectRef + ".site.sibilla.localhost"
			writeJSONAnswer(w, http.StatusAccepted, answer)
			return
		}
		h.live = target
		writeJSONAnswer(w, http.StatusOK, map[string]any{
			"url":    "https://" + testProjectRef + ".site.sibilla.localhost",
			"number": target, "files": h.deploys[target-1].files, "bytes": h.deploys[target-1].bytes, "live": true,
		})
	case strings.HasPrefix(r.URL.Path, "/platform/projects/"+testProjectRef+"/site/domains"):
		h.serveDomains(w, r, body)
	default:
		writeJSONAnswer(w, http.StatusUnauthorized, map[string]string{"message": "not this route"})
	}
}

// serveDomains is the fake platform's custom domains: every one is waiting for
// its certificate.
func (h *siteHarness) serveDomains(w http.ResponseWriter, r *http.Request, body []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	render := func(host string) map[string]any {
		return map[string]any{
			"host": host, "url": "https://" + host, "state": "waiting", "reason": "waiting for the certificate",
			"created_at": "2026-11-27T10:00:00Z",
			"dns":        map[string]string{"type": "CNAME", "name": host, "value": testProjectRef + ".site.sibilla.localhost"},
		}
	}
	base := "/platform/projects/" + testProjectRef + "/site/domains"
	switch {
	case r.Method == http.MethodGet && r.URL.Path == base:
		list := []any{}
		for _, host := range h.domains {
			list = append(list, render(host))
		}
		writeJSONAnswer(w, http.StatusOK, map[string]any{"domains": list})
	case r.Method == http.MethodPost && r.URL.Path == base:
		var request struct {
			Host string `json:"host"`
		}
		_ = json.Unmarshal(body, &request)
		if slices.Contains(h.domains, request.Host) {
			writeJSONAnswer(w, http.StatusConflict, map[string]string{"message": request.Host + " is a domain of this project already"})
			return
		}
		h.domains = append(h.domains, request.Host)
		writeJSONAnswer(w, http.StatusCreated, render(request.Host))
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, base+"/"):
		host := strings.TrimPrefix(r.URL.Path, base+"/")
		index := slices.Index(h.domains, host)
		if index < 0 {
			writeJSONAnswer(w, http.StatusNotFound, map[string]string{"message": host + " is not a domain of this project"})
			return
		}
		h.domains = slices.Delete(h.domains, index, index+1)
		w.WriteHeader(http.StatusNoContent)
	default:
		writeJSONAnswer(w, http.StatusMethodNotAllowed, map[string]string{"message": "not this method"})
	}
}

func writeJSONAnswer(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// readArchive reads the gzipped tar the CLI sent and answers its files and their
// bytes.
func readArchive(body []byte) (int, int64, error) {
	unpacked, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		return 0, 0, err
	}
	reader := tar.NewReader(unpacked)
	var files int
	var size int64
	for {
		header, err := reader.Next()
		if err == io.EOF {
			return files, size, nil
		}
		if err != nil {
			return 0, 0, err
		}
		files++
		size += header.Size
	}
}

// requestsWithBody counts the requests that carried a body, which is what a
// refusal before the upload must not send.
func (h *siteHarness) requestsWithBody() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	count := 0
	for _, request := range h.requests {
		if len(request.body) > 0 {
			count++
		}
	}
	return count
}

func (h *siteHarness) requestPaths() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	paths := make([]string, 0, len(h.requests))
	for _, request := range h.requests {
		paths = append(paths, request.method+" "+request.path)
	}
	return paths
}

// siteFolderAt writes a built folder and answers its path.
func siteFolderAt(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	return dir
}

// linkAt links a directory to a project the way the official CLI does: a
// supabase/ folder with a config.toml and a link in .temp.
func linkAt(t *testing.T, dir, ref string) {
	t.Helper()
	supabase := filepath.Join(dir, "supabase")
	if err := os.MkdirAll(filepath.Join(supabase, ".temp"), 0o755); err != nil {
		t.Fatalf("create the supabase folder: %v", err)
	}
	if err := os.WriteFile(filepath.Join(supabase, "config.toml"), []byte("project_id = \"x\"\n"), 0o644); err != nil {
		t.Fatalf("write config.toml: %v", err)
	}
	if err := os.WriteFile(filepath.Join(supabase, ".temp", "project-ref"), []byte(ref), 0o644); err != nil {
		t.Fatalf("write the link: %v", err)
	}
}

func TestDeployUploadsTheFolderAndPrintsWhereItIsLive(t *testing.T) {
	h := newSiteHarness(t)
	folder := siteFolderAt(t, map[string]string{
		"index.html":     "<!doctype html><h1>home</h1>",
		"assets/app.js":  "console.log(1)",
		"assets/app.css": "body{}",
	})

	if code := h.run("deploy", folder, "--project", "notes"); code != exitOK {
		t.Fatalf("exit = %d, want 0: %s", code, h.stderr())
	}
	if !strings.Contains(h.stderr(), "deploying notes") {
		t.Fatalf("the step line is missing: %q", h.stderr())
	}
	want := "notes (deploy 1) is live at https://" + testProjectRef + ".site.sibilla.localhost"
	if !strings.Contains(h.stderr(), want) {
		t.Fatalf("stderr is %q, want %q", h.stderr(), want)
	}
	if h.stdout() != "" {
		t.Fatalf("stdout is %q, want nothing", h.stdout())
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.deploys) != 1 {
		t.Fatalf("the platform got %d deploys, want one", len(h.deploys))
	}
	if h.deploys[0].files != 3 {
		t.Fatalf("the deploy holds %d files, want 3", h.deploys[0].files)
	}
	if h.deploys[0].bytes != int64(len("<!doctype html><h1>home</h1>")+len("console.log(1)")+len("body{}")) {
		t.Fatalf("the deploy is %d bytes", h.deploys[0].bytes)
	}
}

func TestDeploySendsTheArchiveThePlatformAccepts(t *testing.T) {
	h := newSiteHarness(t)
	folder := siteFolderAt(t, map[string]string{
		"index.html":          "<!doctype html><h1>home</h1>",
		"assets/app.js":       "console.log(1)",
		"città/page.html":     "non-ASCII",
		".well-known/x.txt":   "well known",
		"deep/a/b/c/leaf.txt": "deep",
	})
	if code := h.run("deploy", folder, "--project", testProjectRef); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}

	body := h.uploadBody(t)
	files, size, err := readArchive(body)
	if err != nil {
		t.Fatalf("the upload is not a gzipped tar: %v", err)
	}
	if files != 5 {
		t.Fatalf("the archive holds %d files, want 5", files)
	}

	// Every path of the archive is one the platform's own rules accept, and
	// there are exactly the folder's files.
	unpacked, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("the upload is not gzipped: %v", err)
	}
	reader := tar.NewReader(unpacked)
	seen := map[string]bool{}
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("read the archive: %v", err)
		}
		if header.Typeflag != tar.TypeReg {
			t.Fatalf("%s is not a regular file", header.Name)
		}
		if header.Mode != 0o644 {
			t.Errorf("%s has mode %o, want 0644", header.Name, header.Mode)
		}
		cleaned, err := siterules.Clean(header.Name)
		if err != nil {
			t.Errorf("the platform would refuse %q: %v", header.Name, err)
		}
		if cleaned != header.Name {
			t.Errorf("%q is stored as %q", header.Name, cleaned)
		}
		if seen[header.Name] {
			t.Errorf("%q is in the archive twice", header.Name)
		}
		seen[header.Name] = true
	}
	for _, want := range []string{"index.html", "assets/app.js", "città/page.html", ".well-known/x.txt", "deep/a/b/c/leaf.txt"} {
		if !seen[want] {
			t.Errorf("the archive does not hold %q", want)
		}
	}
	if size == 0 {
		t.Error("the archive holds no bytes")
	}
}

func (h *siteHarness) uploadBody(t *testing.T) []byte {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, request := range h.requests {
		if request.method == http.MethodPost && strings.HasSuffix(request.path, "/deploys") {
			return request.body
		}
	}
	t.Fatal("no upload reached the platform")
	return nil
}

func TestDeployOfTheSameFolderTwiceIsTheSameBytes(t *testing.T) {
	h := newSiteHarness(t)
	folder := siteFolderAt(t, map[string]string{
		"index.html":    "<!doctype html><h1>home</h1>",
		"assets/app.js": "console.log(1)",
	})
	// What a rebuild changes in the files and not in their content: the second
	// archive has to ignore it.
	rebuilds := []struct {
		changed time.Time
		mode    os.FileMode
	}{
		{time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), 0o644},
		{time.Date(2026, 6, 7, 8, 9, 10, 0, time.UTC), 0o755},
	}
	for _, rebuild := range rebuilds {
		for _, name := range []string{"index.html", "assets/app.js"} {
			path := filepath.Join(folder, filepath.FromSlash(name))
			if err := os.Chtimes(path, rebuild.changed, rebuild.changed); err != nil {
				t.Fatalf("set the times of %s: %v", name, err)
			}
			if err := os.Chmod(path, rebuild.mode); err != nil {
				t.Fatalf("set the mode of %s: %v", name, err)
			}
		}
		if code := h.run("deploy", folder, "--project", testProjectRef); code != exitOK {
			t.Fatalf("exit = %d: %s", code, h.stderr())
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var bodies [][]byte
	for _, request := range h.requests {
		if request.method == http.MethodPost && strings.HasSuffix(request.path, "/deploys") {
			bodies = append(bodies, request.body)
		}
	}
	if len(bodies) != 2 {
		t.Fatalf("%d uploads, want two", len(bodies))
	}
	if !bytes.Equal(bodies[0], bodies[1]) {
		t.Fatalf("the two archives differ: %d and %d bytes", len(bodies[0]), len(bodies[1]))
	}
}

func TestDeployRefusesBeforeTheUpload(t *testing.T) {
	cases := []struct {
		name   string
		files  map[string]string
		want   string
		broken func(t *testing.T, dir string)
	}{
		{
			name:  "a dot file",
			files: map[string]string{"index.html": "x", ".env": "SECRET=1"},
			want:  ".env",
		},
		{
			name:  "a dot file below the root",
			files: map[string]string{"index.html": "x", "assets/.gitignore": "*"},
			want:  "assets/.gitignore",
		},
		{
			name:  "no index.html",
			files: map[string]string{"home.html": "x"},
			want:  "index.html is missing",
		},
		{
			name:  "the platform's own folder",
			files: map[string]string{"index.html": "x", "_sibilla/enter": "x"},
			want:  "_sibilla",
		},
		{
			name:  "a symlink",
			files: map[string]string{"index.html": "x"},
			want:  "link",
			broken: func(t *testing.T, dir string) {
				t.Helper()
				if err := os.Symlink("/etc/passwd", filepath.Join(dir, "link")); err != nil {
					t.Fatalf("make the symlink: %v", err)
				}
			},
		},
		{
			name:  "a FIFO",
			files: map[string]string{"index.html": "x"},
			want:  "pipe",
			broken: func(t *testing.T, dir string) {
				t.Helper()
				if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o644); err != nil {
					t.Fatalf("make the FIFO: %v", err)
				}
			},
		},
		{
			name:  "a name with a backslash",
			files: map[string]string{"index.html": "x", `assets\a.js`: "x"},
			want:  `assets\a.js`,
		},
		{
			// The control character is stripped from the message, so the path is
			// named without it and the rule says why.
			name:  "a name with a control character",
			files: map[string]string{"index.html": "x", "a\x01b.js": "x"},
			want:  "cannot hold a control character",
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			h := newSiteHarness(t)
			dir := siteFolderAt(t, test.files)
			if test.broken != nil {
				test.broken(t, dir)
			}
			done := make(chan int, 1)
			go func() { done <- h.run("deploy", dir, "--project", testProjectRef) }()
			var code int
			select {
			case code = <-done:
			case <-time.After(30 * time.Second):
				t.Fatal("deploy hung on the folder")
			}
			if code != exitFailure {
				t.Fatalf("exit = %d, want 1: %s", code, h.stderr())
			}
			if h.stdout() != "" {
				t.Errorf("stdout is %q, want nothing", h.stdout())
			}
			if !strings.Contains(h.stderr(), test.want) {
				t.Errorf("the error does not name %q: %s", test.want, h.stderr())
			}
			// Nothing at all reaches the platform: not the upload, and not the
			// project list either.
			if paths := h.requestPaths(); len(paths) != 0 {
				t.Errorf("a refused folder still reached the platform: %v", paths)
			}
		})
	}
}

func TestDeployRefusesEveryPathInOneError(t *testing.T) {
	h := newSiteHarness(t)
	files := map[string]string{"index.html": "x"}
	for _, name := range []string{".env", ".git", "assets/.DS-Store-other", "_sibilla/x"} {
		files[name] = "x"
	}
	folder := siteFolderAt(t, files)
	if code := h.run("deploy", folder, "--project", testProjectRef); code != exitFailure {
		t.Fatalf("exit = %d, want 1", code)
	}
	// A folder is named once, as the folder, not by its files.
	for _, name := range []string{".env", ".git", "assets/.DS-Store-other", "_sibilla"} {
		if !strings.Contains(h.stderr(), name) {
			t.Errorf("the error does not name %s: %s", name, h.stderr())
		}
	}
	if strings.Contains(h.stderr(), "_sibilla/x") {
		t.Errorf("the error walks the platform's own folder: %s", h.stderr())
	}
}

func TestDeployLeavesTheMacFilesOutInSilence(t *testing.T) {
	h := newSiteHarness(t)
	folder := siteFolderAt(t, map[string]string{
		"index.html":       "x",
		".DS_Store":        "finder",
		"assets/.DS_Store": "finder",
		"assets/._app.js":  "resource fork",
		"assets/app.js":    "console.log(1)",
	})
	if code := h.run("deploy", folder, "--project", testProjectRef); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	files, _, err := readArchive(h.uploadBody(t))
	if err != nil {
		t.Fatalf("read the archive: %v", err)
	}
	if files != 2 {
		t.Fatalf("the archive holds %d files, want index.html and app.js", files)
	}
}

func TestDeployOfAnEmptyFolderIsAnErrorAboutIndexHTML(t *testing.T) {
	h := newSiteHarness(t)
	folder := t.TempDir()
	if code := h.run("deploy", folder, "--project", testProjectRef); code != exitFailure {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(h.stderr(), "index.html is missing") {
		t.Fatalf("the error is %q", h.stderr())
	}
}

func TestDeployRefusesAFileAsTheFolder(t *testing.T) {
	h := newSiteHarness(t)
	file := filepath.Join(t.TempDir(), "index.html")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatalf("write the file: %v", err)
	}
	if code := h.run("deploy", file, "--project", testProjectRef); code != exitFailure {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(h.stderr(), "built folder") {
		t.Fatalf("the error does not say to pass the built folder: %s", h.stderr())
	}
}

func TestDeployTakesASymlinkedFolder(t *testing.T) {
	h := newSiteHarness(t)
	real := siteFolderAt(t, map[string]string{"index.html": "x"})
	link := filepath.Join(t.TempDir(), "dist")
	if err := os.Symlink(real, link); err != nil {
		t.Fatalf("make the symlink: %v", err)
	}
	if code := h.run("deploy", link, "--project", testProjectRef); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
}

func TestDeployAsksTheSiteFirstAndStopsOnARefusal(t *testing.T) {
	cases := []struct {
		name    string
		refusal siteRefusal
		want    string
	}{
		{"a project that is not ready", siteRefusal{status: http.StatusConflict, message: "project " + testProjectRef + " is COMING_UP, its site cannot be changed"}, "the project notes (" + testProjectRef + ") is not ready yet"},
		{"a token that is not valid", siteRefusal{status: http.StatusUnauthorized, message: "invalid token"}, "refused the access token"},
		{"a platform without site deploys", siteRefusal{status: http.StatusNotFound, raw: "404 page not found"}, "has no site deploys"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			h := newSiteHarness(t)
			h.refusals["GET /platform/projects/"+testProjectRef+"/site"] = test.refusal
			folder := siteFolderAt(t, map[string]string{"index.html": "x"})
			if code := h.run("deploy", folder, "--project", testProjectRef); code != exitFailure {
				t.Fatalf("exit = %d, want 1: %s", code, h.stderr())
			}
			if !strings.Contains(h.stderr(), test.want) {
				t.Fatalf("the error does not say %q: %s", test.want, h.stderr())
			}
			if h.requestsWithBody() != 0 {
				t.Errorf("the refused deploy sent a body: %v", h.requestPaths())
			}
		})
	}
}

func TestDeployShowsThePlatformsOwnRefusal(t *testing.T) {
	h := newSiteHarness(t)
	h.refusals["POST /platform/projects/"+testProjectRef+"/site/deploys"] =
		siteRefusal{status: http.StatusRequestEntityTooLarge, message: "the upload is over the 100 MiB limit"}
	folder := siteFolderAt(t, map[string]string{"index.html": "x"})
	if code := h.run("deploy", folder, "--project", testProjectRef); code != exitFailure {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(h.stderr(), "the upload is over the 100 MiB limit") {
		t.Fatalf("the error is not the platform's: %s", h.stderr())
	}
	if strings.Contains(h.stderr(), "not a Sibilla platform") || strings.Contains(h.stderr(), "did not answer as") {
		t.Fatalf("a 413 was read as a wrong address: %s", h.stderr())
	}
}

func TestDeployUnderJSONPrintsOneDocumentAndNoStep(t *testing.T) {
	h := newSiteHarness(t)
	folder := siteFolderAt(t, map[string]string{"index.html": "x"})
	if code := h.run("deploy", folder, "--project", testProjectRef, "--json"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	var answer struct {
		Project struct {
			Name string `json:"name"`
			Ref  string `json:"ref"`
		} `json:"project"`
		Number int    `json:"number"`
		URL    string `json:"url"`
		Files  int    `json:"files"`
		Bytes  int64  `json:"bytes"`
	}
	decoder := json.NewDecoder(strings.NewReader(h.stdout()))
	if err := decoder.Decode(&answer); err != nil {
		t.Fatalf("stdout is not one document: %v (%q)", err, h.stdout())
	}
	if _, err := decoder.Token(); err != io.EOF {
		t.Fatalf("stdout holds more than one document: %q", h.stdout())
	}
	if answer.Project.Name != "notes" || answer.Project.Ref != testProjectRef {
		t.Errorf("the project is %+v", answer.Project)
	}
	if answer.Number != 1 || answer.Files != 1 || answer.Bytes != 1 {
		t.Errorf("the deploy is %+v", answer)
	}
	if answer.URL != "https://"+testProjectRef+".site.sibilla.localhost" {
		t.Errorf("the url is %q", answer.URL)
	}
	if strings.Contains(h.stderr(), "deploying") {
		t.Errorf("--json printed a step line: %q", h.stderr())
	}
}

func TestDeployUnderJSONPrintsOneErrorDocument(t *testing.T) {
	h := newSiteHarness(t)
	folder := siteFolderAt(t, map[string]string{".env": "x", "index.html": "x"})
	if code := h.run("deploy", folder, "--project", testProjectRef, "--json"); code != exitFailure {
		t.Fatalf("exit = %d, want 1", code)
	}
	if h.stdout() != "" {
		t.Errorf("stdout is %q, want nothing", h.stdout())
	}
	var answer struct {
		Error struct {
			Message string `json:"message"`
			Hint    string `json:"hint"`
		} `json:"error"`
	}
	decoder := json.NewDecoder(strings.NewReader(h.stderr()))
	if err := decoder.Decode(&answer); err != nil {
		t.Fatalf("stderr is not one document: %v (%q)", err, h.stderr())
	}
	if _, err := decoder.Token(); err != io.EOF {
		t.Fatalf("stderr holds more than one document: %q", h.stderr())
	}
	if !strings.Contains(answer.Error.Message, ".env") {
		t.Errorf("the message does not name the path: %q", answer.Error.Message)
	}
}

func TestDeployCleansControlCharactersOutOfThePlatformsMessage(t *testing.T) {
	h := newSiteHarness(t)
	h.refusals["POST /platform/projects/"+testProjectRef+"/site/deploys"] =
		siteRefusal{status: http.StatusBadRequest, message: "the archive is broken\x1b[2J"}
	folder := siteFolderAt(t, map[string]string{"index.html": "x"})
	if code := h.run("deploy", folder, "--project", testProjectRef, "--json"); code != exitFailure {
		t.Fatalf("exit = %d, want 1", code)
	}
	if strings.Contains(h.stderr(), "\x1b") {
		t.Fatalf("the escape sequence reached the terminal: %q", h.stderr())
	}
}

func TestDeployUploadsPastTheOrdinaryRequestTimeout(t *testing.T) {
	// The server reads the body slowly, so the transfer itself takes longer than
	// the ordinary timeout and longer than the stall limit, with bytes moving the
	// whole time: only the progress of the body can let it through.
	h := newSiteHarness(t)
	h.tuneClient = func(client *config.Client) {
		client.Timeout = 500 * time.Millisecond
		client.Stall = time.Second
		client.Answer = 10 * time.Second
	}
	// Random bytes do not compress, so the archive really is megabytes and the
	// transfer really takes a while: read in pieces of 64 KiB every 10 ms, over
	// two seconds, past both limits and never still.
	body := make([]byte, 16<<20)
	if _, err := rand.Read(body); err != nil {
		t.Fatalf("make the body: %v", err)
	}
	folder := siteFolderAt(t, map[string]string{"index.html": string(body)})
	h.slowReads = 64 << 10
	h.slowEvery = 10 * time.Millisecond

	if code := h.run("deploy", folder, "--project", testProjectRef); code != exitOK {
		t.Fatalf("exit = %d, want 0: %s", code, h.stderr())
	}
	if h.readSlowly != 1 {
		t.Fatalf("the server read %d bodies slowly, want the upload", h.readSlowly)
	}
}

func TestDeployFailsOnAnUploadThatStopsMoving(t *testing.T) {
	// The server stops reading the body and never answers. The body is larger than
	// the socket buffers, so the client really has bytes left to send and the only
	// way out is the stall limit.
	h := newSiteHarness(t)
	h.stalled = make(chan struct{})
	t.Cleanup(func() { close(h.stalled) })
	h.tuneClient = func(client *config.Client) {
		client.Timeout = 5 * time.Second
		client.Stall = 80 * time.Millisecond
		client.Answer = 5 * time.Second
	}
	// Random bytes do not compress, so the archive really is megabytes and cannot
	// fit in the socket buffers: the client has more to send and no one to take it.
	body := make([]byte, 16<<20)
	if _, err := rand.Read(body); err != nil {
		t.Fatalf("make the body: %v", err)
	}
	folder := siteFolderAt(t, map[string]string{"index.html": string(body)})
	h.stallUploads = true

	started := time.Now()
	if code := h.run("deploy", folder, "--project", testProjectRef); code != exitFailure {
		t.Fatalf("exit = %d, want 1: %s", code, h.stderr())
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("a stalled upload took %s to fail", elapsed)
	}
	if !strings.Contains(h.stderr(), "made no progress") {
		t.Fatalf("the error is not about a stalled upload: %s", h.stderr())
	}
}

func TestDeployFailsWhenTheAnswerNeverComes(t *testing.T) {
	h := newSiteHarness(t)
	h.tuneClient = func(client *config.Client) {
		client.Stall = 60 * time.Millisecond
		client.Answer = 120 * time.Millisecond
	}
	h.delays["POST /platform/projects/"+testProjectRef+"/site/deploys"] = 2 * time.Second
	folder := siteFolderAt(t, map[string]string{"index.html": "x"})
	started := time.Now()
	if code := h.run("deploy", folder, "--project", testProjectRef); code != exitFailure {
		t.Fatalf("exit = %d, want 1: %s", code, h.stderr())
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("the upload waited %s for an answer that never came", elapsed)
	}
	if !strings.Contains(h.stderr(), "may be live") {
		t.Fatalf("the error does not say the deploy may be live: %s", h.stderr())
	}
}

func TestARedirectIsNotFollowedAndDoesNotSeeTheToken(t *testing.T) {
	// A second server records whether a redirect carried anything at all to it,
	// so a client that follows one is caught even when it sends no body.
	var reached int
	var tokenSeen string
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached++
		tokenSeen = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(other.Close)

	cases := []struct {
		name string
		// route is the request whose answer is a redirect.
		route string
		run   func(h *siteHarness) int
	}{
		{"the site read", "GET /platform/projects/" + testProjectRef + "/site", func(h *siteHarness) int {
			return h.run("deploy", siteFolderAt(t, map[string]string{"index.html": "x"}), "--project", testProjectRef)
		}},
		{"the deploy", "POST /platform/projects/" + testProjectRef + "/site/deploys", func(h *siteHarness) int {
			return h.run("deploy", siteFolderAt(t, map[string]string{"index.html": "x"}), "--project", testProjectRef)
		}},
		{"the rollback", "POST /platform/projects/" + testProjectRef + "/site/rollback", func(h *siteHarness) int {
			return h.run("rollback", "1", "--project", testProjectRef)
		}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			reached, tokenSeen = 0, ""
			h := newSiteHarness(t)
			h.redirectTo = map[string]string{test.route: other.URL + "/elsewhere"}

			if code := test.run(h); code != exitFailure {
				t.Fatalf("exit = %d, want 1: %s", code, h.stderr())
			}
			if reached != 0 {
				t.Fatalf("the redirect reached the other server %d times", reached)
			}
			if tokenSeen != "" {
				t.Fatalf("the token reached the redirect's target: %q", tokenSeen)
			}
			if !strings.Contains(h.stderr(), "redirect") {
				t.Fatalf("the error does not say the platform answered a redirect: %s", h.stderr())
			}
		})
	}
}

func TestDeployRefusesAnUnlinkedDirectory(t *testing.T) {
	h := newSiteHarness(t)
	dir := t.TempDir()
	folder := siteFolderAt(t, map[string]string{"index.html": "x"})
	h.workdir = dir
	if code := h.run("deploy", folder); code != exitFailure {
		t.Fatalf("exit = %d, want 1: %s", code, h.stderr())
	}
	if !strings.Contains(h.stderr(), "sibilla link") || !strings.Contains(h.stderr(), "--project") {
		t.Fatalf("the hint names neither sibilla link nor --project: %s", h.stderr())
	}
	if h.requestsWithBody() != 0 {
		t.Error("an unlinked deploy sent a body")
	}
}

func TestDeployOfALinkedRefThatIsNotYoursNamesIt(t *testing.T) {
	h := newSiteHarness(t)
	dir := t.TempDir()
	linkAt(t, dir, "pmvbcrkztlqshdawgxfe")
	folder := siteFolderAt(t, map[string]string{"index.html": "x"})
	h.workdir = dir
	if code := h.run("deploy", folder); code != exitFailure {
		t.Fatalf("exit = %d, want 1: %s", code, h.stderr())
	}
	for _, want := range []string{"pmvbcrkztlqshdawgxfe", filepath.Join(dir, "supabase", ".temp", "project-ref"), "sibilla.localhost"} {
		if !strings.Contains(h.stderr(), want) {
			t.Errorf("the error does not name %q: %s", want, h.stderr())
		}
	}
}

func TestDeployUsesTheLinkedProject(t *testing.T) {
	h := newSiteHarness(t)
	dir := t.TempDir()
	linkAt(t, dir, testProjectRef)
	folder := siteFolderAt(t, map[string]string{"index.html": "x"})
	h.workdir = filepath.Join(dir, "nested", "deeper")
	if err := os.MkdirAll(h.workdir, 0o755); err != nil {
		t.Fatalf("create the nested directory: %v", err)
	}
	if code := h.run("deploy", folder); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	if !strings.Contains(h.stderr(), "notes (deploy 1) is live") {
		t.Fatalf("stderr is %q", h.stderr())
	}
	if h.stdout() != "" {
		t.Fatalf("stdout is %q, want nothing", h.stdout())
	}
}

func TestRollbackMovesTheLiveDeploy(t *testing.T) {
	h := newSiteHarness(t)
	folder := siteFolderAt(t, map[string]string{"index.html": "x"})
	for range 2 {
		if code := h.run("deploy", folder, "--project", testProjectRef); code != exitOK {
			t.Fatalf("exit = %d: %s", code, h.stderr())
		}
	}
	h.out.Reset()
	h.errOut.Reset()

	if code := h.run("rollback", "--project", testProjectRef); code != exitOK {
		t.Fatalf("exit = %d, want 0: %s", code, h.stderr())
	}
	want := "notes (deploy 1) is live at https://" + testProjectRef + ".site.sibilla.localhost"
	if !strings.Contains(h.stdout(), want) {
		t.Fatalf("stdout is %q, want %q", h.stdout(), want)
	}

	if code := h.run("rollback", "2", "--project", testProjectRef); code != exitOK {
		t.Fatalf("rolling forward exited %d: %s", code, h.stderr())
	}
	if !strings.Contains(h.stdout(), "deploy 2") {
		t.Fatalf("rolling forward printed %q", h.stdout())
	}
}

func TestRollbackShowsThePlatformsRefusalWithAHint(t *testing.T) {
	h := newSiteHarness(t)
	h.refusals["POST /platform/projects/"+testProjectRef+"/site/rollback"] =
		siteRefusal{status: http.StatusConflict, message: "nothing is live yet"}
	if code := h.run("rollback", "--project", testProjectRef); code != exitFailure {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(h.stderr(), "nothing is live yet") {
		t.Fatalf("the refusal is not shown: %s", h.stderr())
	}
	if !strings.Contains(h.stderr(), "sibilla deploy") {
		t.Fatalf("the hint names no way out: %s", h.stderr())
	}
}

func TestRollbackNamesTheConsoleForADeployThatIsNotThere(t *testing.T) {
	h := newSiteHarness(t)
	folder := siteFolderAt(t, map[string]string{"index.html": "x"})
	if code := h.run("deploy", folder, "--project", testProjectRef); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	h.out.Reset()
	h.errOut.Reset()
	if code := h.run("rollback", "9", "--project", testProjectRef); code != exitFailure {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(h.stderr(), "deploy 9 does not exist") {
		t.Fatalf("the refusal is not shown: %s", h.stderr())
	}
	// The platform the harness signed in to, the console under it, and the
	// project's own page: a full address a person can open.
	want := "see the project's deploys on https://console.sibilla.localhost:18443/projects/" + testProjectRef + "/site"
	if !strings.Contains(h.stderr(), want) {
		t.Fatalf("the hint does not read %q: %s", want, h.stderr())
	}
}

func TestRollbackUnderJSONPrintsOneDocument(t *testing.T) {
	h := newSiteHarness(t)
	folder := siteFolderAt(t, map[string]string{"index.html": "x"})
	for range 2 {
		if code := h.run("deploy", folder, "--project", testProjectRef); code != exitOK {
			t.Fatalf("exit = %d: %s", code, h.stderr())
		}
	}
	h.out.Reset()
	h.errOut.Reset()
	if code := h.run("rollback", "1", "--project", testProjectRef, "--json"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	var answer struct {
		Project struct {
			Ref string `json:"ref"`
		} `json:"project"`
		Number int    `json:"number"`
		URL    string `json:"url"`
	}
	if err := json.Unmarshal([]byte(h.stdout()), &answer); err != nil {
		t.Fatalf("stdout is not one document: %v (%q)", err, h.stdout())
	}
	if answer.Number != 1 || answer.Project.Ref != testProjectRef {
		t.Fatalf("the answer is %+v", answer)
	}
	if h.stdout() != strings.TrimSuffix(h.stdout(), "\n")+"\n" || strings.Count(h.stdout(), "\n") != 1 {
		t.Fatalf("stdout is not one line: %q", h.stdout())
	}
}

func TestRollbackNumbersAreWholeFromOne(t *testing.T) {
	for _, arg := range []string{"0", "-1", "one", "1.5", "+2", " 2"} {
		t.Run(arg, func(t *testing.T) {
			h := newSiteHarness(t)
			if code := h.run("rollback", arg, "--project", testProjectRef); code != exitUsage {
				t.Fatalf("exit = %d, want 2: %s", code, h.stderr())
			}
			if len(h.requests) != 0 {
				t.Errorf("a wrong number still reached the platform: %v", h.requestPaths())
			}
		})
	}
}

func TestDeployAndRollbackRoutingAndHelp(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want int
	}{
		{"deploy --help", []string{"deploy", "--help"}, exitOK},
		{"deploy -h", []string{"deploy", "-h"}, exitOK},
		{"rollback --help", []string{"rollback", "--help"}, exitOK},
		{"rollback -h", []string{"rollback", "-h"}, exitOK},
		{"deploy with no folder", []string{"deploy"}, exitUsage},
		{"deploy with two folders", []string{"deploy", "a", "b"}, exitUsage},
		{"deploy with an unknown flag", []string{"deploy", "a", "--nope"}, exitUsage},
		{"rollback with two numbers", []string{"rollback", "1", "2"}, exitUsage},
		{"rollback with an unknown flag", []string{"rollback", "--nope"}, exitUsage},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			h := newSiteHarness(t)
			if code := h.run(test.args...); code != test.want {
				t.Fatalf("exit = %d, want %d: %s", code, test.want, h.stderr())
			}
			if test.want == exitOK {
				for _, want := range []string{"sibilla deploy", "sibilla rollback"} {
					if !strings.Contains(h.stdout(), want) {
						t.Errorf("the help does not name %q: %s", want, h.stdout())
					}
				}
				if h.execCalls != 0 {
					t.Error("the help ran the official CLI")
				}
			}
		})
	}
}

func TestDeploySignedOut(t *testing.T) {
	h := newHarness(t)
	if code := h.run("deploy", "."); code != exitFailure {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(h.stderr(), "not signed in") {
		t.Fatalf("the error is %q", h.stderr())
	}
}

func TestDeployLeavesNoTemporaryFileBehind(t *testing.T) {
	// A temporary directory of this test's own: the API's tests make files with
	// the same prefix in the shared one, in parallel with this package.
	os.Setenv("TMPDIR", t.TempDir())
	t.Cleanup(func() { os.Unsetenv("TMPDIR") })

	h := newSiteHarness(t)
	folder := siteFolderAt(t, map[string]string{"index.html": "x"})
	if code := h.run("deploy", folder, "--project", testProjectRef); code != exitOK {
		t.Fatalf("a successful deploy exited %d: %s", code, h.stderr())
	}

	refused := siteFolderAt(t, map[string]string{"index.html": "x", ".env": "x"})
	if code := h.run("deploy", refused, "--project", testProjectRef); code != exitFailure {
		t.Fatalf("a refused deploy exited %d", code)
	}

	h.refusals["POST /platform/projects/"+testProjectRef+"/site/deploys"] =
		siteRefusal{status: http.StatusInternalServerError, raw: `{"message":"boom"}`}
	if code := h.run("deploy", folder, "--project", testProjectRef); code != exitFailure {
		t.Fatalf("a failed upload exited %d", code)
	}

	if left := siteTemporaries(t); len(left) != 0 {
		t.Fatalf("the CLI left temporary files behind: %v", left)
	}
}

// siteTemporaries lists the CLI's own temporary files.
func siteTemporaries(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(os.TempDir())
	if err != nil {
		t.Fatalf("read the temporary directory: %v", err)
	}
	var found []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "sibilla-site-") {
			found = append(found, entry.Name())
		}
	}
	return found
}

func TestLinkedProjectSearch(t *testing.T) {
	cases := []struct {
		name string
		// build lays the tree out and answers where the run stands.
		build func(t *testing.T, root string) string
		want  string
		// refusal, when it is set, is what the message must say.
		refusal string
	}{
		{
			name: "the working directory itself",
			build: func(t *testing.T, root string) string {
				linkAt(t, root, "aaaaaaaaaaaaaaaaaaaa")
				return root
			},
			want: "aaaaaaaaaaaaaaaaaaaa",
		},
		{
			name: "a parent, from a directory with nothing in it",
			build: func(t *testing.T, root string) string {
				linkAt(t, root, "bbbbbbbbbbbbbbbbbbbb")
				deep := filepath.Join(root, "app", "src", "pages")
				if err := os.MkdirAll(deep, 0o755); err != nil {
					t.Fatalf("create the nested directories: %v", err)
				}
				return deep
			},
			want: "bbbbbbbbbbbbbbbbbbbb",
		},
		{
			name: "a parent with a supabase folder and no configuration",
			build: func(t *testing.T, root string) string {
				linkAt(t, root, "cccccccccccccccccccc")
				child := filepath.Join(root, "app")
				if err := os.MkdirAll(filepath.Join(child, "supabase", "migrations"), 0o755); err != nil {
					t.Fatalf("create the child: %v", err)
				}
				return child
			},
			want: "cccccccccccccccccccc",
		},
		{
			name: "a nested app with its own configuration and no link stops the search",
			build: func(t *testing.T, root string) string {
				linkAt(t, root, "dddddddddddddddddddd")
				child := filepath.Join(root, "app")
				if err := os.MkdirAll(filepath.Join(child, "supabase"), 0o755); err != nil {
					t.Fatalf("create the child: %v", err)
				}
				if err := os.WriteFile(filepath.Join(child, "supabase", "config.toml"), []byte("x=1\n"), 0o644); err != nil {
					t.Fatalf("write the child's config: %v", err)
				}
				return child
			},
			refusal: "is a project of its own and is not linked",
		},
		{
			name: "the nearest link wins",
			build: func(t *testing.T, root string) string {
				linkAt(t, root, "eeeeeeeeeeeeeeeeeeee")
				child := filepath.Join(root, "app")
				linkAt(t, child, "ffffffffffffffffffff")
				return child
			},
			want: "ffffffffffffffffffff",
		},
		{
			name: "no link anywhere",
			build: func(t *testing.T, root string) string {
				deep := filepath.Join(root, "a", "b")
				if err := os.MkdirAll(deep, 0o755); err != nil {
					t.Fatalf("create the directories: %v", err)
				}
				return deep
			},
			refusal: "not linked to a project",
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			where := test.build(t, root)
			linked, err := findLinkedProject(where)
			if test.refusal != "" {
				if err == nil {
					t.Fatalf("%s is linked to %s", where, linked.Ref)
				}
				if !strings.Contains(err.Error(), test.refusal) {
					t.Fatalf("the error is %q, want %q", err.Error(), test.refusal)
				}
				return
			}
			if err != nil {
				t.Fatalf("%s: %v", where, err)
			}
			if linked.Ref != test.want {
				t.Fatalf("%s is linked to %q, want %q", where, linked.Ref, test.want)
			}
			if !strings.HasSuffix(linked.File, filepath.Join("supabase", ".temp", "project-ref")) {
				t.Errorf("the link came from %q", linked.File)
			}
		})
	}
}

func TestArchiveRefusesAFileThatChangesWhileItIsRead(t *testing.T) {
	// The folder is checked first and written afterwards, so a build still
	// running can change a file in between: the archive's headers would then
	// disagree with its content.
	cases := []struct {
		name   string
		change func(t *testing.T, path string)
	}{
		{"shrank", func(t *testing.T, path string) {
			if err := os.Truncate(path, 2); err != nil {
				t.Fatalf("truncate the file: %v", err)
			}
		}},
		{"grew", func(t *testing.T, path string) {
			if err := os.WriteFile(path, bytes.Repeat([]byte("y"), 64), 0o644); err != nil {
				t.Fatalf("grow the file: %v", err)
			}
		}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			folder := siteFolderAt(t, map[string]string{"index.html": "x", "assets.js": "0123456789"})
			files, err := scanSiteFolder(folder)
			if err != nil {
				t.Fatalf("scan the folder: %v", err)
			}
			test.change(t, filepath.Join(folder, "assets.js"))
			archive, _, err := files.archive()
			if archive != nil {
				archive.Close()
			}
			if err == nil {
				t.Fatal("an archive of a file that changed was written")
			}
			if !strings.Contains(err.Error(), "assets.js") {
				t.Fatalf("the error does not name the file: %v", err)
			}
		})
	}
}

func TestDeployRefusesMoreThanTenPathsAndCountsTheRest(t *testing.T) {
	h := newSiteHarness(t)
	files := map[string]string{"index.html": "x"}
	// Names that sort the way they are numbered, so "the first ten" is clear.
	for i := range 14 {
		files[fmt.Sprintf(".hidden%02d", i)] = "x"
	}
	folder := siteFolderAt(t, files)
	if code := h.run("deploy", folder, "--project", testProjectRef); code != exitFailure {
		t.Fatalf("exit = %d, want 1", code)
	}
	message := h.stderr()
	if !strings.Contains(message, "the folder holds 14 paths a deploy cannot take") {
		t.Fatalf("the error does not count the paths: %s", message)
	}
	if !strings.Contains(message, ".hidden09") {
		t.Errorf("the tenth path is missing: %s", message)
	}
	if strings.Contains(message, ".hidden10") {
		t.Errorf("the error lists an eleventh path: %s", message)
	}
	if !strings.Contains(message, ", and 4 more") {
		t.Errorf("the error does not say how many more: %s", message)
	}
	if paths := h.requestPaths(); len(paths) != 0 {
		t.Errorf("a refused folder still reached the platform: %v", paths)
	}
}

func TestDeployRefusesAnUnreadableFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file of mode 0000")
	}
	h := newSiteHarness(t)
	folder := siteFolderAt(t, map[string]string{"index.html": "x", "secret.txt": "x"})
	if err := os.Chmod(filepath.Join(folder, "secret.txt"), 0o000); err != nil {
		t.Fatalf("make the file unreadable: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(folder, "secret.txt"), 0o644) })

	if code := h.run("deploy", folder, "--project", testProjectRef); code != exitFailure {
		t.Fatalf("exit = %d, want 1: %s", code, h.stderr())
	}
	if !strings.Contains(h.stderr(), "secret.txt") {
		t.Fatalf("the error does not name the file: %s", h.stderr())
	}
	if !strings.Contains(h.stderr(), "cannot read") {
		t.Fatalf("the error does not say the file could not be read: %s", h.stderr())
	}
}

// The scan and the archive are two passes, so a file can become something else in
// between: a symlink to a file outside the folder, or a FIFO that would block.
func TestArchiveRefusesAPathThatChangedAfterTheScan(t *testing.T) {
	cases := []struct {
		name   string
		says   string
		change func(t *testing.T, path string)
	}{
		// A symlink to a file of exactly the scanned size, so the size check
		// cannot be what catches it: only the refusal to follow one can.
		{"a symlink", "only regular files", func(t *testing.T, path string) {
			t.Helper()
			other := filepath.Join(t.TempDir(), "elsewhere")
			if err := os.WriteFile(other, []byte("console.log(1)"), 0o644); err != nil {
				t.Fatalf("write the other file: %v", err)
			}
			if err := os.Remove(path); err != nil {
				t.Fatalf("remove the file: %v", err)
			}
			if err := os.Symlink(other, path); err != nil {
				t.Fatalf("make the symlink: %v", err)
			}
		}},
		{"a FIFO", "only regular files", func(t *testing.T, path string) {
			t.Helper()
			if err := os.Remove(path); err != nil {
				t.Fatalf("remove the file: %v", err)
			}
			if err := syscall.Mkfifo(path, 0o644); err != nil {
				t.Fatalf("make the FIFO: %v", err)
			}
		}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			folder := siteFolderAt(t, map[string]string{"index.html": "x", "app.js": "console.log(1)"})
			files, err := scanSiteFolder(folder)
			if err != nil {
				t.Fatalf("scan the folder: %v", err)
			}
			test.change(t, filepath.Join(folder, "app.js"))

			done := make(chan error, 1)
			go func() {
				archive, _, err := files.archive()
				if archive != nil {
					archive.Close()
				}
				done <- err
			}()
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("an archive of a path that changed was written")
				}
				if !strings.Contains(err.Error(), "app.js") {
					t.Fatalf("the error does not name the file: %v", err)
				}
				if !strings.Contains(err.Error(), test.says) {
					t.Fatalf("the error is %q, want it to say %q", err.Error(), test.says)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the archive hung on the path that changed")
			}
		})
	}
}

// A FIFO the scan itself meets is refused without being opened, so the run does
// not wait on a writer that will never come.
func TestDeployRefusesAFIFOTheScanMeets(t *testing.T) {
	h := newSiteHarness(t)
	folder := siteFolderAt(t, map[string]string{"index.html": "x"})
	if err := syscall.Mkfifo(filepath.Join(folder, "pipe"), 0o644); err != nil {
		t.Fatalf("make the FIFO: %v", err)
	}
	done := make(chan int, 1)
	go func() { done <- h.run("deploy", folder, "--project", testProjectRef) }()
	select {
	case code := <-done:
		if code != exitFailure {
			t.Fatalf("exit = %d, want 1: %s", code, h.stderr())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("deploy hung on a FIFO")
	}
	if !strings.Contains(h.stderr(), "pipe") {
		t.Fatalf("the error does not name the FIFO: %s", h.stderr())
	}
}

// A dot folder is one entry, not its whole tree: .git holds thousands of files.
func TestDeployNamesADotFolderOnce(t *testing.T) {
	h := newSiteHarness(t)
	files := map[string]string{"index.html": "x"}
	for i := range 50 {
		files[fmt.Sprintf(".git/objects/%02d/abcdef", i)] = "x"
	}
	folder := siteFolderAt(t, files)
	if code := h.run("deploy", folder, "--project", testProjectRef); code != exitFailure {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(h.stderr(), "the folder holds 1 path a deploy cannot take: .git:") {
		t.Fatalf("the error does not name the folder once: %s", h.stderr())
	}
}

// A folder named like the Finder's leftovers is not one of them: only a regular
// file of that name is left out in silence.
func TestDeployRefusesAMacNameThatIsNotAFile(t *testing.T) {
	h := newSiteHarness(t)
	folder := siteFolderAt(t, map[string]string{"index.html": "x", ".DS_Store/inside.txt": "x"})
	if code := h.run("deploy", folder, "--project", testProjectRef); code != exitFailure {
		t.Fatalf("exit = %d, want 1: %s", code, h.stderr())
	}
	if !strings.Contains(h.stderr(), ".DS_Store") {
		t.Fatalf("the error does not name the folder: %s", h.stderr())
	}
}

// A file over its own limit is one entry of the list, not the end of it: the
// person fixes the folder once.
func TestDeployListsAFileOverItsLimitWithTheRest(t *testing.T) {
	h := newSiteHarness(t)
	folder := siteFolderAt(t, map[string]string{"index.html": "x", ".env": "x"})
	big := filepath.Join(folder, "big.bin")
	if err := os.WriteFile(big, nil, 0o644); err != nil {
		t.Fatalf("create the big file: %v", err)
	}
	if err := os.Truncate(big, siterules.MaxFile+1); err != nil {
		t.Fatalf("grow the big file: %v", err)
	}
	t.Cleanup(func() { _ = os.Truncate(big, 0) })

	if code := h.run("deploy", folder, "--project", testProjectRef); code != exitFailure {
		t.Fatalf("exit = %d, want 1: %s", code, h.stderr())
	}
	for _, want := range []string{"big.bin", "25.0 MiB", ".env"} {
		if !strings.Contains(h.stderr(), want) {
			t.Errorf("the error does not name %q: %s", want, h.stderr())
		}
	}
	if !strings.Contains(h.stderr(), "2 paths") {
		t.Errorf("the error does not count both: %s", h.stderr())
	}
}

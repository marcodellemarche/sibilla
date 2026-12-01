package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"sibilla/internal/clientaddr"
	"sibilla/internal/store"
)

// fakeSiteStore is the site server's view of a project's site, in memory: one
// deploy's files, and an error a test can make it answer with.
type fakeSiteStore struct {
	project string
	deploy  int
	// kind is the live deploy's kind, files when empty.
	kind  string
	files map[string]string
	// liveError, fileError and bodyError make the store fail the way a broken
	// database does.
	liveError error
	fileError error
	bodyError error
	// reads counts the bodies read, so a test can prove one request reads one
	// deploy and that a large file is not fetched in pieces of 32 KiB.
	reads int
	// liveReads counts the live lookups.
	liveReads int
	// domains maps a custom host to its project, and domainError fails the
	// lookup of one.
	domains     map[string]string
	domainError error
	// statuses is the status of each project the store knows.
	statuses map[string]store.ProjectStatus
}

func (f *fakeSiteStore) ProjectByRef(_ context.Context, ref string) (store.Project, error) {
	status, ok := f.statuses[ref]
	if !ok {
		return store.Project{}, fmt.Errorf("%w: %s", store.ErrNotFound, ref)
	}
	return store.Project{Ref: ref, Status: status}, nil
}

func (f *fakeSiteStore) SiteDomainProject(_ context.Context, host string) (string, error) {
	if f.domainError != nil {
		return "", f.domainError
	}
	ref, ok := f.domains[host]
	if !ok {
		return "", fmt.Errorf("%w: %s", store.ErrNotFound, host)
	}
	return ref, nil
}

func newFakeSiteStore(ref string, deploy int, files map[string]string) *fakeSiteStore {
	return &fakeSiteStore{project: ref, deploy: deploy, files: files}
}

func (f *fakeSiteStore) SiteServes(context.Context) error { return f.liveError }

func (f *fakeSiteStore) LiveSiteFor(_ context.Context, ref string) (store.LiveSite, error) {
	f.liveReads++
	if f.liveError != nil {
		return store.LiveSite{}, f.liveError
	}
	if ref != f.project {
		return store.LiveSite{}, fmt.Errorf("%w: %s", store.ErrNotFound, ref)
	}
	return store.LiveSite{ProjectRef: f.project, Deploy: f.deploy, Kind: f.kind}, nil
}

func (f *fakeSiteStore) SiteFileAt(_ context.Context, _ string, _ int, path string) (store.SiteFile, error) {
	if f.fileError != nil {
		return store.SiteFile{}, f.fileError
	}
	content, ok := f.files[path]
	if !ok {
		return store.SiteFile{}, fmt.Errorf("%w: %q", store.ErrNotFound, path)
	}
	return store.SiteFile{Path: path, SHA256: store.SiteDigest([]byte(content)), Size: int64(len(content))}, nil
}

func (f *fakeSiteStore) SiteBodyAt(_ context.Context, _ string, sha string, offset, length int64) ([]byte, error) {
	f.reads++
	if f.bodyError != nil {
		return nil, f.bodyError
	}
	for _, content := range f.files {
		if store.SiteDigest([]byte(content)) != sha {
			continue
		}
		body := []byte(content)
		if offset >= int64(len(body)) {
			return nil, nil
		}
		end := offset + length
		if end > int64(len(body)) {
			end = int64(len(body))
		}
		return body[offset:end], nil
	}
	return nil, fmt.Errorf("%w: %s", store.ErrNotFound, sha)
}

// siteRequest builds a request for a project's site.
func siteRequest(ref, path, accept string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "http://"+ref+".site."+testProjectDomain+path, nil)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	return req
}

func newTestSitesHandler(s siteStore) http.Handler {
	return newSitesHandler(s, testProjectDomain, clientaddr.Trusted{clientaddr.PodNetwork}, log.New(discardWriter{}, "", 0))
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }

const testSiteRef = "aaaaaaaaaaaaaaaaaaaa"

// siteAnswers runs one request and answers the recorder.
func siteAnswers(t *testing.T, handler http.Handler, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestSiteServesTheFileItself(t *testing.T) {
	files := map[string]string{
		"index.html":  "<h1>home</h1>",
		"assets/a.js": "console.log(1)",
	}
	handler := newTestSitesHandler(newFakeSiteStore(testSiteRef, 1, files))

	rec := siteAnswers(t, handler, siteRequest(testSiteRef, "/assets/a.js", "*/*"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != files["assets/a.js"] {
		t.Errorf("body = %q", rec.Body.String())
	}
	if want := "text/javascript; charset=utf-8"; rec.Header().Get("Content-Type") != want {
		t.Errorf("Content-Type = %q, want %q", rec.Header().Get("Content-Type"), want)
	}
	if want := `"` + store.SiteDigest([]byte(files["assets/a.js"])) + `"`; rec.Header().Get("ETag") != want {
		t.Errorf("ETag = %q, want %q", rec.Header().Get("ETag"), want)
	}
	if want := "public, max-age=0, must-revalidate"; rec.Header().Get("Cache-Control") != want {
		t.Errorf("Cache-Control = %q, want %q", rec.Header().Get("Cache-Control"), want)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("X-Content-Type-Options is not nosniff")
	}
	if rec.Header().Get("Content-Length") != fmt.Sprint(len(files["assets/a.js"])) {
		t.Errorf("Content-Length = %q", rec.Header().Get("Content-Length"))
	}
}

// TestSiteLookup is the whole table of decision 0020: what each path answers
// with, and what it never answers with.
func TestSiteLookup(t *testing.T) {
	files := map[string]string{
		"index.html":            "<h1>home</h1>",
		"about.html":            "<h1>about</h1>",
		"docs/index.html":       "<h1>docs</h1>",
		"404.html":              "<h1>gone</h1>",
		"assets/app.js":         "console.log(1)",
		"città.html":            "<h1>città</h1>",
		"my page.html":          "<h1>a page</h1>",
		".well-known/x.txt":     "well known",
		"_sibilla/enter":        "not yours",
		"spa/only/index.html":   "<h1>spa</h1>",
		"spa/only/nested/a.txt": "nested",
	}
	handler := newTestSitesHandler(newFakeSiteStore(testSiteRef, 1, files))

	cases := []struct {
		name     string
		path     string
		accept   string
		status   int
		body     string
		location string
		// platform404 says the answer is the platform's own page, not the
		// deploy's 404.html.
		platform404 bool
	}{
		{name: "the root is the index", path: "/", status: 200, body: files["index.html"]},
		{name: "the index by name", path: "/index.html", status: 200, body: files["index.html"]},
		{name: "a file", path: "/assets/app.js", status: 200, body: files["assets/app.js"]},
		{name: "a .html file without its extension", path: "/about", status: 200, body: files["about.html"]},
		{name: "a directory redirects to its slash", path: "/docs", status: 308, location: "/docs/"},
		{name: "a directory with its slash is its index", path: "/docs/", status: 200, body: files["docs/index.html"]},
		{name: "a path with a space", path: "/my%20page.html", status: 200, body: files["my page.html"]},
		{name: "a path with a non-ASCII letter", path: "/citt%C3%A0.html", status: 200, body: files["città.html"]},
		{name: ".well-known is served", path: "/.well-known/x.txt", status: 200, body: "well known"},
		{name: "the deploy's own 404", path: "/nothing-here", status: 404, body: files["404.html"]},
		// A path that names no file of the deploy gets the platform's own
		// page, never the deploy's: the deploy's 404.html is served only when
		// the path itself is there and says so.
		// The deploy's own 404.html comes before the single-page fallback, so
		// a site that ships one answers its own page for both.
		{name: "a navigation gets the deploy's own 404", path: "/app/settings", accept: "text/html", status: 404, body: files["404.html"]},
		{name: "a script gets the deploy's own 404", path: "/app/missing.js", accept: "*/*", status: 404, body: files["404.html"]},
		// A path under .well-known is served when it is there, and is a plain
		// 404 when it is not: it never becomes the app's shell nor the deploy's
		// own page.
		{name: ".well-known never falls back", path: "/.well-known/missing", accept: "text/html", status: 404, platform404: true},
		{name: ".well-known never falls back for a script either", path: "/.well-known/missing", accept: "*/*", status: 404, platform404: true},
		{name: "the reserved folder is not served", path: "/_sibilla/enter", status: 404, platform404: true},
		{name: "the reserved folder does not fall back", path: "/_sibilla/enter", accept: "text/html", status: 404, platform404: true},
		{name: "an encoded slash finds nothing", path: "/assets%2fapp.js", status: 404, platform404: true},
		{name: "a NUL finds nothing", path: "/index.html%00", status: 404, platform404: true},
		{name: "bytes that are not UTF-8 find nothing", path: "/caf%e9", accept: "text/html", status: 404, platform404: true},
		{name: "climbing out finds nothing", path: "/../index.html", status: 404, platform404: true},
		{name: "a path with no trailing slash and a file inside", path: "/spa/only", status: 308, location: "/spa/only/"},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			rec := siteAnswers(t, handler, siteRequest(testSiteRef, one.path, one.accept))
			if rec.Code != one.status {
				t.Fatalf("%s answered %d, want %d: %s", one.path, rec.Code, one.status, rec.Body.String())
			}
			if one.location != "" {
				if got := rec.Header().Get("Location"); got != one.location {
					t.Errorf("Location = %q, want %q", got, one.location)
				}
				return
			}
			if one.platform404 {
				if !strings.Contains(rec.Body.String(), "Not found") || rec.Body.String() == files["404.html"] {
					t.Errorf("%s answered %q, want the platform's own page", one.path, rec.Body.String())
				}
				return
			}
			if rec.Body.String() != one.body {
				t.Errorf("body = %q, want %q", rec.Body.String(), one.body)
			}
		})
	}
}

func TestSiteLookupWithoutA404Page(t *testing.T) {
	files := map[string]string{"index.html": "<h1>home</h1>"}
	handler := newTestSitesHandler(newFakeSiteStore(testSiteRef, 1, files))

	// A navigation falls back to the shell, a script does not.
	rec := siteAnswers(t, handler, siteRequest(testSiteRef, "/app/settings", "text/html"))
	if rec.Code != http.StatusOK || rec.Body.String() != files["index.html"] {
		t.Fatalf("a navigation answered %d %q, want the shell", rec.Code, rec.Body.String())
	}

	rec = siteAnswers(t, handler, siteRequest(testSiteRef, "/missing.js", "*/*"))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Not found") {
		t.Errorf("the platform's own 404 page is missing: %q", rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("our own 404 is cacheable: %q", rec.Header().Get("Cache-Control"))
	}
}

func TestSiteRedirectCannotLeaveTheHost(t *testing.T) {
	files := map[string]string{"index.html": "<h1>home</h1>", "docs/index.html": "<h1>docs</h1>"}
	handler := newTestSitesHandler(newFakeSiteStore(testSiteRef, 1, files))

	for _, path := range []string{"//evil.example/..", "//evil.example/docs", "/%2f%2fevil.example/.."} {
		rec := siteAnswers(t, handler, siteRequest(testSiteRef, path, "*/*"))
		location := rec.Header().Get("Location")
		if strings.Contains(location, "evil.example") {
			t.Errorf("%s redirected to %q", path, location)
		}
	}
}

func TestSiteRedirectKeepsTheQuery(t *testing.T) {
	files := map[string]string{"index.html": "<h1>home</h1>", "docs/index.html": "<h1>docs</h1>"}
	handler := newTestSitesHandler(newFakeSiteStore(testSiteRef, 1, files))

	rec := siteAnswers(t, handler, siteRequest(testSiteRef, "/docs?page=2&x=1", "*/*"))
	if rec.Code != http.StatusPermanentRedirect {
		t.Fatalf("status = %d, want 308", rec.Code)
	}
	if got := rec.Header().Get("Location"); got != "/docs/?page=2&x=1" {
		t.Errorf("Location = %q, want the query kept", got)
	}
}

func TestSiteRefusesAnythingButGetAndHead(t *testing.T) {
	handler := newTestSitesHandler(newFakeSiteStore(testSiteRef, 1, map[string]string{"index.html": "hi"}))
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		req := siteRequest(testSiteRef, "/index.html", "*/*")
		req.Method = method
		rec := siteAnswers(t, handler, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s answered %d, want 405", method, rec.Code)
		}
		if allow := rec.Header().Get("Allow"); allow != "GET, HEAD" {
			t.Errorf("%s answered Allow %q", method, allow)
		}
	}
}

func TestSiteHEADAnswersTheHeadersAndNoBody(t *testing.T) {
	handler := newTestSitesHandler(newFakeSiteStore(testSiteRef, 1, map[string]string{"index.html": "<h1>home</h1>"}))
	req := siteRequest(testSiteRef, "/", "*/*")
	req.Method = http.MethodHead
	rec := siteAnswers(t, handler, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("a HEAD answered a body: %q", rec.Body.String())
	}
	if rec.Header().Get("Content-Length") == "" {
		t.Error("a HEAD carries no Content-Length")
	}
}

func TestSiteAnswers304(t *testing.T) {
	files := map[string]string{"index.html": "<h1>home</h1>"}
	handler := newTestSitesHandler(newFakeSiteStore(testSiteRef, 1, files))

	first := siteAnswers(t, handler, siteRequest(testSiteRef, "/", "*/*"))
	etag := first.Header().Get("ETag")

	req := siteRequest(testSiteRef, "/", "*/*")
	req.Header.Set("If-None-Match", etag)
	rec := siteAnswers(t, handler, req)
	if rec.Code != http.StatusNotModified {
		t.Fatalf("status = %d, want 304", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("a 304 answered a body: %q", rec.Body.String())
	}
}

func TestSiteHonoursARange(t *testing.T) {
	content := strings.Repeat("0123456789", 100)
	handler := newTestSitesHandler(newFakeSiteStore(testSiteRef, 1, map[string]string{"index.html": content}))

	req := siteRequest(testSiteRef, "/", "*/*")
	req.Header.Set("Range", "bytes=10-19")
	rec := siteAnswers(t, handler, req)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("status = %d, want 206: %s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != "0123456789" {
		t.Errorf("body = %q, want the ten bytes asked for", rec.Body.String())
	}
	if got := rec.Header().Get("Content-Range"); got != "bytes 10-19/1000" {
		t.Errorf("Content-Range = %q", got)
	}
}

func TestSiteServesALargeFileInChunks(t *testing.T) {
	content := strings.Repeat("abcdefgh", 512<<10)
	sites := newFakeSiteStore(testSiteRef, 1, map[string]string{"big.txt": content})
	handler := newTestSitesHandler(sites)

	rec := siteAnswers(t, handler, siteRequest(testSiteRef, "/big.txt", "*/*"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if rec.Body.Len() != len(content) {
		t.Fatalf("body is %d bytes, want %d", rec.Body.Len(), len(content))
	}
	// io.Copy asks 32 KiB at a time; the reader keeps a 256 KiB chunk, so the
	// queries are the chunks and not the copies.
	if want := len(content) / chunkSize; sites.reads > want+2 {
		t.Errorf("the body was read in %d queries, want about %d (one per %d KiB chunk)",
			sites.reads, want, chunkSize>>10)
	}
}

func TestSiteReadsOneDeployPerRequest(t *testing.T) {
	sites := newFakeSiteStore(testSiteRef, 1, map[string]string{"index.html": "hi"})
	handler := newTestSitesHandler(sites)

	siteAnswers(t, handler, siteRequest(testSiteRef, "/", "*/*"))
	if sites.liveReads != 1 {
		t.Errorf("one request read the live pointer %d times, want once", sites.liveReads)
	}
}

func TestSiteOfAProjectWithNothing(t *testing.T) {
	sites := newFakeSiteStore("bbbbbbbbbbbbbbbbbbbb", 1, nil)
	sites.liveError = fmt.Errorf("%w: nothing here", store.ErrNotFound)
	handler := newTestSitesHandler(sites)

	// The same answer for a project that does not exist, one with no live
	// deploy and one that is going away: the store cannot tell them apart.
	rec := siteAnswers(t, handler, siteRequest("cccccccccccccccccccc", "/", "*/*"))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "no site at this address") {
		t.Errorf("the page says %q", rec.Body.String())
	}
	if rec.Header().Get("Content-Type") != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q", rec.Header().Get("Content-Type"))
	}
}

func TestSiteHealth(t *testing.T) {
	sites := newFakeSiteStore(testSiteRef, 1, nil)
	handler := newTestSitesHandler(sites)

	rec := siteAnswers(t, handler, httptest.NewRequest(http.MethodGet, "http://api."+testProjectDomain+"/healthz", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "ok" {
		t.Fatalf("health answered %d %q", rec.Code, rec.Body.String())
	}

	sites.liveError = fmt.Errorf("the table is not there")
	rec = siteAnswers(t, handler, httptest.NewRequest(http.MethodGet, "http://api."+testProjectDomain+"/healthz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("an unreadable table answered %d, want 503", rec.Code)
	}
}

func TestSiteContentTypes(t *testing.T) {
	cases := map[string]string{
		"a.html":        "text/html; charset=utf-8",
		"a.css":         "text/css; charset=utf-8",
		"a.js":          "text/javascript; charset=utf-8",
		"a.mjs":         "text/javascript; charset=utf-8",
		"a.json":        "application/json",
		"a.map":         "application/json",
		"a.webmanifest": "application/manifest+json",
		"a.txt":         "text/plain; charset=utf-8",
		"a.svg":         "image/svg+xml",
		"a.png":         "image/png",
		"a.woff2":       "font/woff2",
		"a.wasm":        "application/wasm",
		"a.mp4":         "video/mp4",
		"a.unknownext":  "application/octet-stream",
		"noext":         "application/octet-stream",
		"A.HTML":        "text/html; charset=utf-8",
	}
	for name, want := range cases {
		if got := siteContentType(name); got != want {
			t.Errorf("siteContentType(%q) = %q, want %q", name, got, want)
		}
	}
}

// TestSiteRedirectIsEscaped is item 8: a folder whose name holds a character a
// URL gives a meaning to must redirect to that folder, not to another address.
func TestSiteRedirectIsEscaped(t *testing.T) {
	folders := []string{"a?b", "a#b", "50% off", "with space", "città"}
	files := map[string]string{"index.html": "<h1>home</h1>"}
	for _, folder := range folders {
		files[folder+"/index.html"] = "<h1>" + folder + "</h1>"
	}
	handler := newTestSitesHandler(newFakeSiteStore(testSiteRef, 1, files))

	for _, folder := range folders {
		rec := siteAnswers(t, handler, siteRequest(testSiteRef, "/"+url.PathEscape(folder), "*/*"))
		if rec.Code != http.StatusPermanentRedirect {
			t.Fatalf("%q answered %d, want 308", folder, rec.Code)
		}
		location := rec.Header().Get("Location")
		// The location names the folder, and it is a path: a `?` or a `#` in
		// it is escaped, so a browser asks for the folder and not for another
		// address.
		want := "/" + url.PathEscape(folder) + "/"
		if location != want {
			t.Errorf("%q redirected to %q, want %q", folder, location, want)
		}
		// And following it serves the folder's own index.
		followed := siteAnswers(t, handler, siteRequest(testSiteRef, location, "*/*"))
		if followed.Code != http.StatusOK || followed.Body.String() != "<h1>"+folder+"</h1>" {
			t.Errorf("following %q answered %d %q", location, followed.Code, followed.Body.String())
		}
	}
}

// TestSiteRedirectIsRevalidated is item 9: a browser keeps a 308 for good, so
// the redirect carries the headers a file does and a later deploy is not stuck
// behind it.
func TestSiteRedirectIsRevalidated(t *testing.T) {
	files := map[string]string{"index.html": "<h1>home</h1>", "docs/index.html": "<h1>docs</h1>"}
	handler := newTestSitesHandler(newFakeSiteStore(testSiteRef, 1, files))

	rec := siteAnswers(t, handler, siteRequest(testSiteRef, "/docs", "*/*"))
	if rec.Code != http.StatusPermanentRedirect {
		t.Fatalf("status = %d, want 308", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=0, must-revalidate" {
		t.Errorf("Cache-Control = %q, want the one a file carries", got)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("X-Content-Type-Options is not nosniff")
	}
}

// TestSite404IsAlwaysWhole is item 11: the deploy's own 404.html is a whole 404,
// never a 304 of it and never a range of it.
func TestSite404IsAlwaysWhole(t *testing.T) {
	files := map[string]string{"index.html": "<h1>home</h1>", "404.html": "<h1>gone</h1>"}
	handler := newTestSitesHandler(newFakeSiteStore(testSiteRef, 1, files))

	// A 404 carries no ETag, so nothing can revalidate it; a range a browser
	// might still send must not turn it into a 206 either.
	first := siteAnswers(t, handler, siteRequest(testSiteRef, "/missing", "*/*"))
	if etag := first.Header().Get("ETag"); etag != "" {
		t.Fatalf("the 404 carries an ETag %q, which a browser could revalidate it with", etag)
	}

	req := siteRequest(testSiteRef, "/missing", "*/*")
	req.Header.Set("If-None-Match", `"`+store.SiteDigest([]byte(files["404.html"]))+`"`)
	req.Header.Set("Range", "bytes=0-3")
	rec := siteAnswers(t, handler, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404: a conditional request turned the 404 into something else", rec.Code)
	}
	if rec.Body.String() != files["404.html"] {
		t.Errorf("body = %q, want the whole 404.html", rec.Body.String())
	}
}

// TestSiteHealthOnlyOnItsPath is item 13: a host that is not a site's answers
// the probe and nothing else, so a stray record does not make the server look
// like it serves something there.
func TestSiteHealthOnlyOnItsPath(t *testing.T) {
	handler := newTestSitesHandler(newFakeSiteStore(testSiteRef, 1, map[string]string{"index.html": "hi"}))

	for _, path := range []string{"/", "/index.html", "/anything"} {
		rec := siteAnswers(t, handler, httptest.NewRequest(http.MethodGet, "http://api."+testProjectDomain+path, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s on a host that is not a site's answered %d, want 404", path, rec.Code)
		}
	}
	rec := siteAnswers(t, handler, httptest.NewRequest(http.MethodGet, "http://api."+testProjectDomain+"/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("GET /healthz answered %d, want 200", rec.Code)
	}
}

// TestSiteServesAProjectThatIsUpgrading is item 6: only a project that is going
// away or gone is a 404, so an upgrade does not take a site down.
func TestSiteServesAProjectThatIsUpgrading(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	ctx := context.Background()
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")

	rec := uploadSite(t, handler, created.Ref, token, "application/gzip", tarOf(t, tarEntry{path: "index.html", body: "hi"}))
	if rec.Code != http.StatusCreated {
		t.Fatalf("the deploy answered %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := s.SetProjectStatus(ctx, store.SystemActor, created.Ref, store.ProjectUpgrading); err != nil {
		t.Fatalf("move to upgrading: %v", err)
	}

	site, err := s.LiveSiteFor(ctx, created.Ref)
	if err != nil {
		t.Fatalf("an upgrading project is not served: %v", err)
	}
	if site.Deploy != 1 {
		t.Errorf("deploy = %d, want 1", site.Deploy)
	}
}

// A custom domain serves the project's site the way its own host does, read
// from the store on each request, so a domain added a moment ago works at once.
func TestSiteServesACustomDomain(t *testing.T) {
	files := map[string]string{"index.html": "<h1>home</h1>", "about.html": "<h1>about</h1>"}
	sites := newFakeSiteStore(testSiteRef, 1, files)
	handler := newTestSitesHandler(sites)

	custom := func(host, path string) *http.Request {
		req := httptest.NewRequest(http.MethodGet, "http://"+host+path, nil)
		req.Header.Set("Accept", "text/html")
		return req
	}
	if rec := siteAnswers(t, handler, custom("App.Example.com:18443", "/about")); rec.Code != http.StatusNotFound {
		t.Fatalf("a host nobody has answered %d, want 404", rec.Code)
	}

	sites.domains = map[string]string{"app.example.com": testSiteRef}
	for _, host := range []string{"app.example.com", "App.Example.com:18443", "app.example.com."} {
		rec := siteAnswers(t, handler, custom(host, "/about"))
		if rec.Code != http.StatusOK || rec.Body.String() != files["about.html"] {
			t.Errorf("%s/about answered %d %q, want the page", host, rec.Code, rec.Body.String())
		}
	}
	// The rest of the lookup is the same: the single-page fallback, the 404 of
	// a script that finds nothing, the platform's own folder.
	if rec := siteAnswers(t, handler, custom("app.example.com", "/some/route")); rec.Code != http.StatusOK || rec.Body.String() != files["index.html"] {
		t.Errorf("a navigation answered %d %q, want the app's shell", rec.Code, rec.Body.String())
	}
	script := httptest.NewRequest(http.MethodGet, "http://app.example.com/missing.js", nil)
	if rec := siteAnswers(t, handler, script); rec.Code != http.StatusNotFound {
		t.Errorf("a missing script answered %d, want 404", rec.Code)
	}
	if rec := siteAnswers(t, handler, custom("app.example.com", "/_sibilla/x")); rec.Code != http.StatusNotFound {
		t.Errorf("the platform's folder answered %d, want 404", rec.Code)
	}
}

// A host under the platform's domain is never looked up as a custom domain, so
// a stray row could not make api.<domain> serve a site; an address is never one
// either, which keeps the probe off the database.
func TestSiteDoesNotLookUpThePlatformsHosts(t *testing.T) {
	sites := newFakeSiteStore(testSiteRef, 1, map[string]string{"index.html": "<h1>home</h1>"})
	sites.domains = map[string]string{"api." + testProjectDomain: testSiteRef, "10.42.0.7": testSiteRef}
	handler := newTestSitesHandler(sites)
	for _, host := range []string{"api." + testProjectDomain, "10.42.0.7:8080"} {
		rec := siteAnswers(t, handler, httptest.NewRequest(http.MethodGet, "http://"+host+"/", nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s answered %d, want the platform's 404", host, rec.Code)
		}
	}
	rec := siteAnswers(t, handler, httptest.NewRequest(http.MethodGet, "http://10.42.0.7:8080/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("the probe on the pod's address answered %d, want 200", rec.Code)
	}
}

func TestSiteOfACustomDomainWhenTheStoreFails(t *testing.T) {
	sites := newFakeSiteStore(testSiteRef, 1, map[string]string{"index.html": "<h1>home</h1>"})
	sites.domainError = fmt.Errorf("the database is away")
	handler := newTestSitesHandler(sites)
	rec := siteAnswers(t, handler, httptest.NewRequest(http.MethodGet, "http://app.example.com/", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("an unreadable store answered %d, want 503", rec.Code)
	}
}

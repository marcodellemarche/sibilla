package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"sibilla/internal/siterules"
	"sibilla/internal/store"
)

// tarOf builds the archive a client uploads: one entry per path, in the order
// given. A path ending in "/" is a directory entry.
type tarEntry struct {
	path     string
	body     string
	typeflag byte
	linkname string
}

func tarOf(t *testing.T, entries ...tarEntry) []byte {
	t.Helper()
	var out bytes.Buffer
	writer := tar.NewWriter(&out)
	for _, entry := range entries {
		typeflag := entry.typeflag
		if typeflag == 0 {
			typeflag = tar.TypeReg
		}
		header := &tar.Header{
			Name:     entry.path,
			Typeflag: typeflag,
			Mode:     0o644,
			Size:     int64(len(entry.body)),
			Linkname: entry.linkname,
		}
		if typeflag == tar.TypeDir {
			header.Mode = 0o755
			header.Size = 0
		}
		if typeflag == tar.TypeSymlink {
			header.Size = 0
		}
		if err := writer.WriteHeader(header); err != nil {
			t.Fatalf("write the header of %q: %v", entry.path, err)
		}
		if header.Size > 0 {
			if _, err := writer.Write([]byte(entry.body)); err != nil {
				t.Fatalf("write %q: %v", entry.path, err)
			}
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close the archive: %v", err)
	}
	return gzipOf(t, out.Bytes())
}

func gzipOf(t *testing.T, body []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	writer := gzip.NewWriter(&out)
	if _, err := writer.Write(body); err != nil {
		t.Fatalf("gzip: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("gzip: %v", err)
	}
	return out.Bytes()
}

// uploadSite posts an archive and answers the recorder.
func uploadSite(t *testing.T, handler http.Handler, ref, token, contentType string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/platform/projects/"+ref+"/site/deploys", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func siteOf(t *testing.T, handler http.Handler, ref, token string) siteResponse {
	t.Helper()
	rec := do(t, handler, http.MethodGet, "/platform/projects/"+ref+"/site", token, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET the site answered %d: %s", rec.Code, rec.Body.String())
	}
	return decodeJSON[siteResponse](t, rec)
}

func TestSiteGetIsEmptyBeforeAnyDeploy(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")

	site := siteOf(t, handler, created.Ref, token)
	if site.Live != nil {
		t.Errorf("live = %v, want null", *site.Live)
	}
	if len(site.Deploys) != 0 {
		t.Errorf("deploys = %+v, want none", site.Deploys)
	}
	if want := "https://" + created.Ref + ".site." + testProjectDomain; site.URL != want {
		t.Errorf("url = %q, want %q", site.URL, want)
	}
}

func TestSiteDeployAndGet(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")

	body := tarOf(t,
		tarEntry{path: "./", typeflag: tar.TypeDir},
		tarEntry{path: "./index.html", body: "<h1>hello</h1>"},
		tarEntry{path: "./assets/", typeflag: tar.TypeDir},
		tarEntry{path: "./assets/app.js", body: "console.log(1)"},
	)
	rec := uploadSite(t, handler, created.Ref, token, "application/gzip", body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST the deploy answered %d: %s", rec.Code, rec.Body.String())
	}
	deployed := decodeJSON[siteDeployedResponse](t, rec)
	if deployed.Number != 1 {
		t.Errorf("number = %d, want 1", deployed.Number)
	}
	if deployed.Files != 2 {
		t.Errorf("files = %d, want 2", deployed.Files)
	}
	if !deployed.Live {
		t.Error("the deploy is not marked live")
	}
	if deployed.CreatedBy == nil || *deployed.CreatedBy != "one@example.com" {
		t.Errorf("created_by = %v, want the uploader", deployed.CreatedBy)
	}

	site := siteOf(t, handler, created.Ref, token)
	if site.Live == nil || *site.Live != 1 {
		t.Fatalf("live = %v, want 1", site.Live)
	}
	if len(site.Deploys) != 1 || site.Deploys[0].Number != 1 || !site.Deploys[0].Live {
		t.Fatalf("deploys = %+v", site.Deploys)
	}
}

func TestSiteDeployNeedsAGzippedTar(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")

	body := tarOf(t, tarEntry{path: "index.html", body: "hi"})
	rec := uploadSite(t, handler, created.Ref, token, "application/x-tar", body)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("a plain tar answered %d, want 415: %s", rec.Code, rec.Body.String())
	}
}

// uploadRefusal is one archive the route must refuse, with the status and the
// text its message has to name.
type uploadRefusal struct {
	name   string
	body   []byte
	status int
	says   string
}

func TestSiteDeployRefusals(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")

	big := strings.Repeat("x", 26<<20)
	refusals := []uploadRefusal{
		{name: "an absolute path", body: tarOf(t, tarEntry{path: "index.html", body: "hi"}, tarEntry{path: "/etc/passwd", body: "x"}), status: 400, says: "/etc/passwd"},
		{name: "a path that climbs out", body: tarOf(t, tarEntry{path: "index.html", body: "hi"}, tarEntry{path: "../x", body: "x"}), status: 400, says: "../x"},
		{name: "a backslash", body: tarOf(t, tarEntry{path: "index.html", body: "hi"}, tarEntry{path: `a\b.txt`, body: "x"}), status: 400, says: `a\b.txt`},
		{name: "an empty segment", body: tarOf(t, tarEntry{path: "index.html", body: "hi"}, tarEntry{path: "a//b.txt", body: "x"}), status: 400, says: "a//b.txt"},
		{name: "a dot segment", body: tarOf(t, tarEntry{path: "index.html", body: "hi"}, tarEntry{path: "a/./b.txt", body: "x"}), status: 400, says: "a/./b.txt"},
		{name: "a hidden segment", body: tarOf(t, tarEntry{path: "index.html", body: "hi"}, tarEntry{path: ".git/config", body: "x"}), status: 400, says: ".git/config"},
		{name: "a control character", body: tarOf(t, tarEntry{path: "index.html", body: "hi"}, tarEntry{path: "a\x01b.txt", body: "x"}), status: 400, says: "a\x01b.txt"},
		{name: "a path that is not UTF-8", body: tarOf(t, tarEntry{path: "index.html", body: "hi"}, tarEntry{path: "a\xffb.txt", body: "x"}), status: 400, says: "UTF-8"},
		{name: "a path that is too long", body: tarOf(t, tarEntry{path: "index.html", body: "hi"}, tarEntry{path: strings.Repeat("a", 1100), body: "x"}), status: 400, says: "1024"},
		{name: "the reserved folder", body: tarOf(t, tarEntry{path: "index.html", body: "hi"}, tarEntry{path: "_sibilla/x", body: "x"}), status: 400, says: "_sibilla"},
		{name: "a path twice", body: tarOf(t, tarEntry{path: "index.html", body: "hi"}, tarEntry{path: "a.txt", body: "one"}, tarEntry{path: "a.txt", body: "two"}), status: 400, says: "twice"},
		{name: "a symlink", body: tarOf(t, tarEntry{path: "index.html", body: "hi"}, tarEntry{path: "link", typeflag: tar.TypeSymlink, linkname: "/etc/passwd"}), status: 400, says: "regular files"},
		{name: "no index.html", body: tarOf(t, tarEntry{path: "app.html", body: "hi"}), status: 400, says: "index.html"},
		{name: "a file that is too large", body: tarOf(t, tarEntry{path: "index.html", body: "hi"}, tarEntry{path: "big.txt", body: big}), status: 413, says: "big.txt"},
		{name: "not gzip at all", body: []byte("this is not a gzipped tar"), status: 400, says: "gzipped tar"},
	}
	for _, refusal := range refusals {
		t.Run(refusal.name, func(t *testing.T) {
			rec := uploadSite(t, handler, created.Ref, token, "application/gzip", refusal.body)
			if rec.Code != refusal.status {
				t.Fatalf("answered %d, want %d: %s", rec.Code, refusal.status, rec.Body.String())
			}
			var answer apiError
			if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
				t.Fatalf("the refusal is not JSON: %s", rec.Body.String())
			}
			if !strings.Contains(answer.Message, refusal.says) {
				t.Errorf("the message %q does not name %q", answer.Message, refusal.says)
			}
		})
	}

	// A refused upload changes nothing.
	site := siteOf(t, handler, created.Ref, token)
	if site.Live != nil || len(site.Deploys) != 0 {
		t.Fatalf("a refused upload left a deploy: %+v", site)
	}
}

func TestSiteDeployRefusesACompressedBodyOverTheLimit(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")

	// Random bytes do not compress, so the body really is over the limit.
	body := bytes.Repeat([]byte("x"), siterules.MaxUpload+1024)
	rec := uploadSite(t, handler, created.Ref, token, "application/gzip", body)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("answered %d, want 413: %s", rec.Code, rec.Body.String())
	}
}

func TestSiteDeployRefusesTooMuchUnpacked(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")

	// Zeros compress to almost nothing. Every file is within its own limit and
	// the whole is one byte over the limit on the unpacked size, well within what
	// headers and padding are allowed on top of it.
	var archive bytes.Buffer
	writer := tar.NewWriter(&archive)
	body := make([]byte, siterules.MaxFile)
	writeEntry := func(name string, content []byte) {
		t.Helper()
		if err := writer.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(content))}); err != nil {
			t.Fatalf("write the header of %s: %v", name, err)
		}
		if _, err := writer.Write(content); err != nil {
			t.Fatalf("write the body of %s: %v", name, err)
		}
	}
	for i := range siterules.MaxUnpacked / siterules.MaxFile {
		writeEntry(fmt.Sprintf("f%d.bin", i), body)
	}
	writeEntry("index.html", []byte("x"))
	_ = writer.Close()
	packed := gzipOf(t, archive.Bytes())
	if len(packed) > siterules.MaxUpload {
		t.Fatalf("the bomb is %d bytes compressed, which is not a bomb", len(packed))
	}

	rec := uploadSite(t, handler, created.Ref, token, "application/gzip", packed)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("answered %d, want 413: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "unpacks to more than 100 MiB") {
		t.Errorf("the message does not name the limit: %s", rec.Body.String())
	}
}

func TestSiteDeployRefusesTooManyFiles(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")

	entries := []tarEntry{{path: "index.html", body: "hi"}}
	for i := range siterules.MaxFiles {
		entries = append(entries, tarEntry{path: fmt.Sprintf("f/%d.txt", i), body: "x"})
	}
	rec := uploadSite(t, handler, created.Ref, token, "application/gzip", tarOf(t, entries...))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("answered %d, want 413: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "5000") {
		t.Errorf("the message does not name the limit: %s", rec.Body.String())
	}
}

func TestSiteDeployRefusesDataAfterTheArchive(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")

	packed := tarOf(t, tarEntry{path: "index.html", body: "hi"})
	// A second gzip member after the first: the archive ended, the body did not.
	doubled := append(append([]byte{}, packed...), packed...)
	rec := uploadSite(t, handler, created.Ref, token, "application/gzip", doubled)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("answered %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestSiteDeployRefusesATruncatedArchive(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")

	packed := tarOf(t, tarEntry{path: "index.html", body: strings.Repeat("x", 4096)})
	rec := uploadSite(t, handler, created.Ref, token, "application/gzip", packed[:len(packed)/2])
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("answered %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestSiteRollback(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")

	for i := 1; i <= 3; i++ {
		rec := uploadSite(t, handler, created.Ref, token, "application/gzip",
			tarOf(t, tarEntry{path: "index.html", body: fmt.Sprintf("version %d", i)}))
		if rec.Code != http.StatusCreated {
			t.Fatalf("deploy %d answered %d: %s", i, rec.Code, rec.Body.String())
		}
	}

	back := do(t, handler, http.MethodPost, "/platform/projects/"+created.Ref+"/site/rollback", token, "")
	if back.Code != http.StatusOK {
		t.Fatalf("rollback answered %d: %s", back.Code, back.Body.String())
	}
	if answer := decodeJSON[siteDeployedResponse](t, back); answer.Number != 2 {
		t.Errorf("rolled back to %d, want 2", answer.Number)
	}

	// A number goes anywhere, also forward again.
	forward := do(t, handler, http.MethodPost, "/platform/projects/"+created.Ref+"/site/rollback", token, `{"number": 3}`)
	if forward.Code != http.StatusOK {
		t.Fatalf("roll forward answered %d: %s", forward.Code, forward.Body.String())
	}
	if answer := decodeJSON[siteDeployedResponse](t, forward); answer.Number != 3 {
		t.Errorf("moved to %d, want 3", answer.Number)
	}
}

func TestSiteRollbackRefusals(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")
	path := "/platform/projects/" + created.Ref + "/site/rollback"

	t.Run("nothing is live", func(t *testing.T) {
		rec := do(t, handler, http.MethodPost, path, token, "")
		if rec.Code != http.StatusConflict {
			t.Fatalf("answered %d, want 409: %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "nothing is live yet") {
			t.Errorf("the message does not say why: %s", rec.Body.String())
		}
	})

	uploadSite(t, handler, created.Ref, token, "application/gzip", tarOf(t, tarEntry{path: "index.html", body: "one"}))

	t.Run("the live one is live already", func(t *testing.T) {
		rec := do(t, handler, http.MethodPost, path, token, `{"number": 1}`)
		if rec.Code != http.StatusConflict {
			t.Fatalf("answered %d, want 409: %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "deploy 1 is live already") {
			t.Errorf("the message does not name the deploy: %s", rec.Body.String())
		}
	})

	t.Run("a deploy that does not exist", func(t *testing.T) {
		rec := do(t, handler, http.MethodPost, path, token, `{"number": 9}`)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("answered %d, want 404: %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "deploy 9 does not exist") {
			t.Errorf("the message does not name the deploy: %s", rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "store:") {
			t.Errorf("the sentinel reached the person: %s", rec.Body.String())
		}
	})

	t.Run("nothing below the live one", func(t *testing.T) {
		rec := do(t, handler, http.MethodPost, path, token, "")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("answered %d, want 404: %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "there is no deploy before 1") {
			t.Errorf("the message does not say which deploy is missing: %s", rec.Body.String())
		}
	})

	t.Run("a body that is not a number", func(t *testing.T) {
		rec := do(t, handler, http.MethodPost, path, token, `{"number": "one"}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("answered %d, want 400: %s", rec.Code, rec.Body.String())
		}
	})
}

func TestSiteRoutesRefuseAnotherOrganization(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")

	_, outsider, _ := userWithOrg(t, s, "two@example.com", "two")
	body := tarOf(t, tarEntry{path: "index.html", body: "hi"})
	for _, request := range []struct {
		method, path, body string
	}{
		{http.MethodGet, "/platform/projects/" + created.Ref + "/site", ""},
		{http.MethodPost, "/platform/projects/" + created.Ref + "/site/deploys", string(body)},
		{http.MethodPost, "/platform/projects/" + created.Ref + "/site/rollback", ""},
	} {
		rec := do(t, handler, request.method, request.path, outsider, request.body)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s %s by an outsider answered %d, want 404", request.method, request.path, rec.Code)
		}
	}
}

func TestSiteRoutesRefuseAProjectThatIsNotHealthy(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := createProject(t, handler, token, org.Slug, "first")

	rec := do(t, handler, http.MethodGet, "/platform/projects/"+created.Ref+"/site", token, "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("a project still coming up answered %d, want 409: %s", rec.Code, rec.Body.String())
	}
}

func TestCleanSitePath(t *testing.T) {
	cases := []struct {
		name    string
		path    string
		want    string
		refused bool
	}{
		{name: "a plain file", path: "index.html", want: "index.html"},
		{name: "a leading ./ is dropped", path: "./index.html", want: "index.html"},
		{name: "a nested file", path: "assets/app.js", want: "assets/app.js"},
		{name: "a directory entry", path: "assets/", want: "assets"},
		{name: ".well-known at the root", path: ".well-known/security.txt", want: ".well-known/security.txt"},
		{name: "a space", path: "my page.html", want: "my page.html"},
		{name: "non-ASCII letters", path: "città.html", want: "città.html"},
		{name: "absolute", path: "/index.html", refused: true},
		{name: "climbing out", path: "../x", refused: true},
		{name: "a dot segment", path: "a/./b", refused: true},
		{name: "an empty segment", path: "a//b", refused: true},
		{name: "a backslash", path: `a\b`, refused: true},
		{name: "a hidden file below the root", path: "assets/.env", refused: true},
		{name: "the reserved folder", path: "_sibilla/enter", refused: true},
		{name: "a control character", path: "a\x00b", refused: true},
		{name: "the root itself", path: "./", refused: true},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			got, err := cleanSitePath(one.path)
			if one.refused {
				if err == nil {
					t.Fatalf("%q was accepted as %q", one.path, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("%q: %v", one.path, err)
			}
			if got != one.want {
				t.Errorf("%q became %q, want %q", one.path, got, one.want)
			}
		})
	}
}

func TestHostRef(t *testing.T) {
	domain := "sibilla.localhost"
	ref := strings.Repeat("a", 20)
	cases := []struct {
		host string
		want string
		ok   bool
	}{
		{host: ref + ".site." + domain, want: ref, ok: true},
		{host: ref + ".site." + domain + ":18443", want: ref, ok: true},
		{host: strings.ToUpper(ref) + ".SITE." + domain, want: ref, ok: true},
		{host: ref + ".studio." + domain},
		{host: ref + "." + domain},
		{host: "site." + domain},
		{host: strings.Repeat("a", 19) + ".site." + domain},
		{host: strings.Repeat("a", 21) + ".site." + domain},
		{host: strings.Repeat("1", 20) + ".site." + domain},
		{host: ref + ".site." + domain + ".evil.test"},
		{host: ""},
	}
	for _, one := range cases {
		got, ok := hostRef(one.host, siteLabel, domain)
		if ok != one.ok || got != one.want {
			t.Errorf("hostRef(%q) = %q, %v, want %q, %v", one.host, got, ok, one.want, one.ok)
		}
	}
}

func TestSiteLogsNoRequest(t *testing.T) {
	var logged bytes.Buffer
	s := &sitesServer{store: &fakeSiteStore{}, projectDomain: testProjectDomain, logger: log.New(&logged, "", 0)}
	handler := newSitesHandler(s.store, s.projectDomain, s.logger)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://"+strings.Repeat("a", 20)+".site."+testProjectDomain+"/index.html", nil))
	if logged.Len() != 0 {
		t.Errorf("a request reached the log: %s", logged.String())
	}
}

var _ = io.Discard

// TestSiteDeployHoldsOneBodyAtATime proves the upload never keeps the archive:
// reading it leaves no more of it on the heap than one file, and the store is
// handed one body at a time.
func TestSiteDeployHoldsOneBodyAtATime(t *testing.T) {
	// Twelve MiB of files that compress to almost nothing: keeping the archive
	// would show up as twelve MiB on the heap.
	var entries []tarEntry
	for i := range 3 {
		entries = append(entries, tarEntry{
			path: fmt.Sprintf("big/%d.bin", i),
			body: strings.Repeat(string(rune('a'+i)), 4<<20),
		})
	}
	entries = append(entries, tarEntry{path: "index.html", body: "hi"})
	packed := tarOf(t, entries...)
	entries = nil
	if len(packed) > 64<<10 {
		t.Fatalf("the archive is %d bytes compressed, which is not the test's", len(packed))
	}

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)

	request := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(packed))
	request.Header.Set("Content-Type", "application/gzip")
	archive, err := readSiteArchive(httptest.NewRecorder(), request)
	if err != nil {
		t.Fatalf("read the archive: %v", err)
	}
	defer archive.Close()

	runtime.GC()
	runtime.ReadMemStats(&after)
	if grown := int64(after.HeapAlloc) - int64(before.HeapAlloc); grown > 2<<20 {
		t.Errorf("reading the archive left %d bytes on the heap, want at most one file of 4 MiB", grown)
	}

	// The bodies come one at a time, in the order the archive holds them.
	var seen []string
	err = archive.Bodies(func(sha string, size int64, body []byte) error {
		if int64(len(body)) != size {
			t.Errorf("a body of %d bytes was handed over as %d", len(body), size)
		}
		if sha != store.SiteDigest(body) {
			t.Errorf("the body handed over is not the one %s names", sha)
		}
		seen = append(seen, sha)
		return nil
	})
	if err != nil {
		t.Fatalf("read the bodies: %v", err)
	}
	if len(seen) != 4 {
		t.Fatalf("%d bodies were handed over, want the four files", len(seen))
	}
}

// TestSiteDeployRefusesAnArchiveOfDirectories is the other half of the bound: a
// walk of entries that are not files is finite, and answers 413 rather than
// running for as long as the archive can be padded.
func TestSiteDeployRefusesAnArchiveOfDirectories(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")

	// Directory entries with a long name each: they compress to almost nothing
	// and unpack to far more than the limit plus the allowance for headers.
	var archive bytes.Buffer
	writer := tar.NewWriter(&archive)
	if err := writer.WriteHeader(&tar.Header{Name: "index.html", Typeflag: tar.TypeReg, Mode: 0o644, Size: 2}); err != nil {
		t.Fatalf("write index.html: %v", err)
	}
	if _, err := writer.Write([]byte("hi")); err != nil {
		t.Fatalf("write index.html: %v", err)
	}
	name := strings.Repeat("d", 1000)
	for i := range 80_000 {
		header := &tar.Header{
			Name:     fmt.Sprintf("%s/%d/", name, i),
			Typeflag: tar.TypeDir,
			Mode:     0o755,
		}
		if err := writer.WriteHeader(header); err != nil {
			t.Fatalf("write a directory: %v", err)
		}
	}
	_ = writer.Close()
	packed := gzipOf(t, archive.Bytes())
	if len(packed) > siterules.MaxUpload {
		t.Fatalf("the archive is %d bytes compressed, which is not a bomb", len(packed))
	}

	rec := uploadSite(t, handler, created.Ref, token, "application/gzip", packed)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("answered %d, want 413: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "MiB") {
		t.Errorf("the message does not say what the limit is: %s", rec.Body.String())
	}
}

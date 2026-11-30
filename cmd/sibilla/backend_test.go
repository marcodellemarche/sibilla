package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"sibilla/internal/config"
)

const (
	siteOnlyRef = "pmvbcrkztlqshdawgxfe"
	backendRef  = testProjectRef
)

// backendPlatform is a fake platform that keeps projects and their statuses the
// way a real one moves them: a create, an add and a removal each change a row.
type backendPlatform struct {
	*harness

	mu            sync.Mutex
	organizations []map[string]string
	projects      []map[string]string
	backups       bool
	// ignoresBackend is a platform older than projects without a backend.
	ignoresBackend bool
	refusals       map[string]siteRefusal
	requests       []recordedRequest
}

func newBackendPlatform(t *testing.T) *backendPlatform {
	t.Helper()
	p := &backendPlatform{
		harness:       newHarness(t),
		organizations: []map[string]string{{"id": "acme", "name": "Acme"}},
		projects: []map[string]string{
			{"ref": backendRef, "name": "notes", "status": "ACTIVE_HEALTHY"},
			{"ref": siteOnlyRef, "name": "landing", "status": "INACTIVE"},
		},
		backups:  true,
		refusals: map[string]siteRefusal{},
	}
	p.signIn()
	server := httptest.NewTLSServer(http.HandlerFunc(p.serve))
	t.Cleanup(server.Close)
	p.usePlatform(server)
	return p
}

func (p *backendPlatform) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.requests = append(p.requests, recordedRequest{method: r.Method, path: r.URL.Path, header: r.Header.Clone(), body: body})
	key := r.Method + " " + r.URL.Path
	if refusal, refused := p.refusals[key]; refused {
		writeJSONAnswer(w, refusal.status, map[string]string{"message": refusal.message})
		return
	}

	switch {
	case key == "GET /v1/organizations":
		writeJSONAnswer(w, http.StatusOK, p.organizations)
	case key == "GET /v1/projects":
		writeJSONAnswer(w, http.StatusOK, p.projects)
	case key == "POST /v1/projects":
		var request map[string]any
		_ = json.Unmarshal(body, &request)
		status := "COMING_UP"
		if request["backend"] == false && !p.ignoresBackend {
			status = "INACTIVE"
		}
		project := map[string]string{"ref": "rtbqwnkzmvlsxhdaepfc", "name": request["name"].(string), "status": status}
		p.projects = append(p.projects, project)
		writeJSONAnswer(w, http.StatusCreated, project)
	case strings.HasSuffix(r.URL.Path, "/backups") && r.Method == http.MethodGet:
		project := p.project(r.URL.Path)
		if project["status"] != "ACTIVE_HEALTHY" {
			writeJSONAnswer(w, http.StatusConflict, map[string]string{"message": "the project is not ready"})
			return
		}
		writeJSONAnswer(w, http.StatusOK, map[string]any{"enabled": p.backups, "reachable": true})
	case strings.HasSuffix(r.URL.Path, "/backend") && r.Method == http.MethodPost:
		project := p.project(r.URL.Path)
		if project["status"] != "INACTIVE" {
			writeJSONAnswer(w, http.StatusConflict, map[string]string{"message": "project " + project["name"] + " (" + project["ref"] + ") is healthy: only a project with no backend can get one"})
			return
		}
		project["status"] = "COMING_UP"
		writeJSONAnswer(w, http.StatusAccepted, project)
	case strings.HasSuffix(r.URL.Path, "/backend") && r.Method == http.MethodDelete:
		project := p.project(r.URL.Path)
		var request struct {
			Name        string `json:"name"`
			WithoutCopy bool   `json:"without_copy"`
		}
		_ = json.Unmarshal(body, &request)
		if request.Name != project["name"] {
			writeJSONAnswer(w, http.StatusBadRequest, map[string]string{"message": "the name does not match"})
			return
		}
		if !p.backups && !request.WithoutCopy {
			writeJSONAnswer(w, http.StatusConflict, map[string]string{"message": "the platform has no backups: send without_copy to remove the backend anyway"})
			return
		}
		project["status"] = "PAUSING"
		writeJSONAnswer(w, http.StatusAccepted, project)
	default:
		writeJSONAnswer(w, http.StatusUnauthorized, map[string]string{"message": "not this route"})
	}
}

// project is the row a /platform/projects/{ref}/... path names. Its caller
// holds the lock.
func (p *backendPlatform) project(path string) map[string]string {
	ref := strings.Split(strings.TrimPrefix(path, "/platform/projects/"), "/")[0]
	for _, project := range p.projects {
		if project["ref"] == ref {
			return project
		}
	}
	p.t.Fatalf("the fake platform has no project %s", ref)
	return nil
}

func (p *backendPlatform) setStatus(ref, status string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, project := range p.projects {
		if project["ref"] == ref {
			project["status"] = status
		}
	}
}

// sent is the body of the one request to a route, and whether there was one.
func (p *backendPlatform) sent(key string) (map[string]any, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, request := range p.requests {
		if request.method+" "+request.path == key {
			var body map[string]any
			if len(request.body) > 0 {
				_ = json.Unmarshal(request.body, &body)
			}
			return body, true
		}
	}
	return nil, false
}

func (p *backendPlatform) requestCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.requests)
}

func TestCreateWithoutABackendPrintsTheRefAndTheSite(t *testing.T) {
	p := newBackendPlatform(t)
	if code := p.run("create", "shop", "--no-backend"); code != exitOK {
		t.Fatalf("create exited %d:\n%s", code, p.stderr())
	}
	body, _ := p.sent("POST /v1/projects")
	if body["backend"] != false || body["organization_slug"] != "acme" || body["name"] != "shop" {
		t.Fatalf("the create sent %v", body)
	}
	for _, want := range []string{
		"shop (rtbqwnkzmvlsxhdaepfc) is created",
		"https://rtbqwnkzmvlsxhdaepfc.site.sibilla.localhost:18443",
		"It has no backend",
		"sibilla backend add --project rtbqwnkzmvlsxhdaepfc",
	} {
		if !strings.Contains(p.stdout(), want) {
			t.Errorf("the output has no %q:\n%s", want, p.stdout())
		}
	}
}

func TestCreateWithABackendSendsTheOfficialBody(t *testing.T) {
	p := newBackendPlatform(t)
	if code := p.run("create", "shop", "--json"); code != exitOK {
		t.Fatalf("create exited %d:\n%s", code, p.stderr())
	}
	body, _ := p.sent("POST /v1/projects")
	if _, sent := body["backend"]; sent {
		t.Fatalf("a create with a backend sent the backend field: %v", body)
	}
	var document map[string]string
	if err := json.Unmarshal([]byte(p.stdout()), &document); err != nil {
		t.Fatalf("the output is not one document: %v\n%s", err, p.stdout())
	}
	want := map[string]string{
		"name": "shop", "ref": "rtbqwnkzmvlsxhdaepfc", "status": "coming up",
		"site": "https://rtbqwnkzmvlsxhdaepfc.site.sibilla.localhost:18443",
		"url":  "https://rtbqwnkzmvlsxhdaepfc.sibilla.localhost:18443",
	}
	for field, value := range want {
		if document[field] != value {
			t.Errorf("%s is %q, want %q", field, document[field], value)
		}
	}
}

func TestCreateNeedsTheOrganizationWhenThereAreSeveral(t *testing.T) {
	p := newBackendPlatform(t)
	p.organizations = append(p.organizations, map[string]string{"id": "globex", "name": "Globex"})
	if code := p.run("create", "shop"); code != exitUsage {
		t.Fatalf("create with two organizations exited %d:\n%s", code, p.stderr())
	}
	if !strings.Contains(p.stderr(), "acme, globex") {
		t.Errorf("the hint does not list the organizations:\n%s", p.stderr())
	}
	if _, sent := p.sent("POST /v1/projects"); sent {
		t.Fatal("a create was sent without an organization")
	}

	if code := p.run("create", "shop", "--org", "Globex"); code != exitOK {
		t.Fatalf("create --org Globex exited %d:\n%s", code, p.stderr())
	}
	if body, _ := p.sent("POST /v1/projects"); body["organization_slug"] != "globex" {
		t.Fatalf("the create named %v", body["organization_slug"])
	}
	if code := p.run("create", "shop", "--org", "initech"); code != exitFailure {
		t.Fatalf("create --org initech exited %d:\n%s", code, p.stderr())
	}
}

func TestCreateOnAPlatformThatInstalledABackendAnyway(t *testing.T) {
	p := newBackendPlatform(t)
	p.ignoresBackend = true
	if code := p.run("create", "shop", "--no-backend"); code != exitFailure {
		t.Fatalf("create exited %d:\n%s", code, p.stderr())
	}
	if !strings.Contains(p.stderr(), "does not know projects without one") {
		t.Errorf("the error does not say the platform is older:\n%s", p.stderr())
	}
}

func TestCreateUsage(t *testing.T) {
	p := newBackendPlatform(t)
	for _, args := range [][]string{{"create"}, {"create", "a", "b"}, {"create", "a", "--backend"}} {
		if code := p.run(args...); code != exitUsage {
			t.Errorf("%v exited %d:\n%s", args, code, p.stderr())
		}
	}
	if p.requestCount() != 0 {
		t.Fatalf("wrong usage sent %d requests", p.requestCount())
	}
	if code := p.run("create", "--help"); code != exitOK || !strings.Contains(p.stdout(), "--no-backend") {
		t.Fatalf("create --help exited %d:\n%s", code, p.stdout())
	}
}

func TestProjectsNameTheSiteOnlyAndTheRemovingStatuses(t *testing.T) {
	p := newBackendPlatform(t)
	p.setStatus(backendRef, "PAUSING")
	if code := p.run("projects", "--json"); code != exitOK {
		t.Fatalf("projects exited %d:\n%s", code, p.stderr())
	}
	var rows []projectRow
	if err := json.Unmarshal([]byte(p.stdout()), &rows); err != nil {
		t.Fatalf("decode: %v", err)
	}
	statuses := map[string]string{}
	for _, row := range rows {
		statuses[row.Ref] = row.Status
	}
	if statuses[siteOnlyRef] != "site only" || statuses[backendRef] != "removing backend" {
		t.Fatalf("the statuses are %v", statuses)
	}
}

func TestLinkOfAProjectWithNoBackendWritesTheLinkItself(t *testing.T) {
	p := newBackendPlatform(t)
	p.workdir = t.TempDir()
	if code := p.run("link", "landing"); code != exitOK {
		t.Fatalf("link exited %d:\n%s", code, p.stderr())
	}
	if p.execCalls != 0 {
		t.Fatalf("link passed %v through", p.execArgv)
	}
	if want := "landing (" + siteOnlyRef + ") is linked; it has no backend, so only sibilla deploy, rollback and domains work here"; !strings.Contains(p.stdout(), want) {
		t.Errorf("the output is not %q:\n%s", want, p.stdout())
	}
	linked, err := findLinkedProject(p.workdir)
	if err != nil || linked.Ref != siteOnlyRef {
		t.Fatalf("the link reads back as %v, %v", linked, err)
	}

	// A project of its own above the working directory is where the link goes,
	// as the official CLI would put it.
	nested := filepath.Join(p.workdir, "app", "src")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	linkAt(t, filepath.Join(p.workdir, "app"), backendRef)
	p.workdir = nested
	if code := p.run("link", siteOnlyRef); code != exitOK {
		t.Fatalf("link exited %d:\n%s", code, p.stderr())
	}
	contents, err := os.ReadFile(filepath.Join(p.workdir, "..", "supabase", ".temp", "project-ref"))
	if err != nil || string(contents) != siteOnlyRef {
		t.Fatalf("the project's link holds %q, %v", contents, err)
	}

	other := t.TempDir()
	if code := p.run("link", "landing", "--workdir", other, "--password", "unused"); code != exitOK {
		t.Fatalf("link --workdir exited %d:\n%s", code, p.stderr())
	}
	if linked, err := findLinkedProject(other); err != nil || linked.Ref != siteOnlyRef {
		t.Fatalf("--workdir's link reads back as %v, %v", linked, err)
	}
}

func TestLinkOfAProjectWithABackendStillPassesThrough(t *testing.T) {
	p := newBackendPlatform(t)
	if code := p.run("link", "notes"); code != exitOK {
		t.Fatalf("link exited %d:\n%s", code, p.stderr())
	}
	if p.execCalls != 1 || !strings.Contains(strings.Join(p.execArgv, " "), "link --project-ref "+backendRef) {
		t.Fatalf("link ran %v", p.execArgv)
	}
}

func TestBackendSaysWhetherThereIsOne(t *testing.T) {
	p := newBackendPlatform(t)
	if code := p.run("backend", "--project", "landing"); code != exitOK {
		t.Fatalf("backend exited %d:\n%s", code, p.stderr())
	}
	if want := "landing (" + siteOnlyRef + ") has no backend: add one with sibilla backend add"; !strings.Contains(p.stdout(), want) {
		t.Errorf("the output is not %q:\n%s", want, p.stdout())
	}

	p.workdir = t.TempDir()
	linkAt(t, p.workdir, backendRef)
	p.out.Reset()
	if code := p.run("backend", "--json"); code != exitOK {
		t.Fatalf("backend --json exited %d:\n%s", code, p.stderr())
	}
	var document backendDocument
	if err := json.Unmarshal([]byte(p.stdout()), &document); err != nil {
		t.Fatalf("decode: %v\n%s", err, p.stdout())
	}
	if !document.Backend || document.Status != "healthy" || document.Project.Ref != backendRef {
		t.Fatalf("the document is %+v", document)
	}
}

func TestBackendAddAsksForOneAndShowsTheRefusal(t *testing.T) {
	p := newBackendPlatform(t)
	if code := p.run("backend", "add", "--project", "landing"); code != exitOK {
		t.Fatalf("backend add exited %d:\n%s", code, p.stderr())
	}
	if _, sent := p.sent("POST /platform/projects/" + siteOnlyRef + "/backend"); !sent {
		t.Fatal("no add was sent")
	}
	if want := "landing (" + siteOnlyRef + ") is getting a backend: coming up"; !strings.Contains(p.stdout(), want) {
		t.Errorf("the output is not %q:\n%s", want, p.stdout())
	}

	if code := p.run("backend", "add", "--project", "notes"); code != exitFailure {
		t.Fatalf("an add to a project with a backend exited %d", code)
	}
	if !strings.Contains(p.stderr(), "only a project with no backend can get one") {
		t.Errorf("the platform's message is not shown:\n%s", p.stderr())
	}
}

func TestBackendRemoveOffATerminalNeedsTheName(t *testing.T) {
	p := newBackendPlatform(t)
	if code := p.run("backend", "remove", "--project", "notes"); code != exitUsage {
		t.Fatalf("remove without --confirm exited %d:\n%s", code, p.stderr())
	}
	if p.requestCount() != 0 {
		t.Fatalf("remove without --confirm sent %d requests", p.requestCount())
	}

	if code := p.run("backend", "remove", "--project", "notes", "--confirm", "Notes"); code != exitFailure {
		t.Fatalf("remove with the wrong name exited %d:\n%s", code, p.stderr())
	}
	if !strings.Contains(p.stderr(), "nothing was removed") {
		t.Errorf("the error does not say nothing was removed:\n%s", p.stderr())
	}
	if _, sent := p.sent("DELETE /platform/projects/" + backendRef + "/backend"); sent {
		t.Fatal("a removal was sent with the wrong name")
	}
}

func TestBackendRemoveWithBackupsTakesTheFinalCopy(t *testing.T) {
	p := newBackendPlatform(t)
	if code := p.run("backend", "remove", "--project", "notes", "--confirm", "notes"); code != exitOK {
		t.Fatalf("remove exited %d:\n%s", code, p.stderr())
	}
	body, _ := p.sent("DELETE /platform/projects/" + backendRef + "/backend")
	if body["name"] != "notes" || body["without_copy"] != nil {
		t.Fatalf("the removal sent %v", body)
	}
	for _, want := range []string{
		"the backend of notes (" + backendRef + ") is going: removing backend",
		"final copy goes to the platform's backups",
		"The site stays at https://" + backendRef + ".site.sibilla.localhost:18443",
	} {
		if !strings.Contains(p.stdout(), want) {
			t.Errorf("the output has no %q:\n%s", want, p.stdout())
		}
	}

	p.setStatus(backendRef, "ACTIVE_HEALTHY")
	if code := p.run("backend", "remove", "--project", "notes", "--confirm", "notes", "--without-copy"); code != exitFailure {
		t.Fatalf("--without-copy with backups exited %d", code)
	}
	if !strings.Contains(p.stderr(), "always leaves a final copy") {
		t.Errorf("the error is not about the copy:\n%s", p.stderr())
	}
}

func TestBackendRemoveWithoutBackupsNeedsTheFlag(t *testing.T) {
	p := newBackendPlatform(t)
	p.backups = false
	if code := p.run("backend", "remove", "--project", "notes", "--confirm", "notes"); code != exitFailure {
		t.Fatalf("remove without backups exited %d:\n%s", code, p.stderr())
	}
	if !strings.Contains(p.stderr(), "--without-copy") {
		t.Errorf("the hint does not name --without-copy:\n%s", p.stderr())
	}
	if _, sent := p.sent("DELETE /platform/projects/" + backendRef + "/backend"); sent {
		t.Fatal("a removal was sent without the flag")
	}

	if code := p.run("backend", "remove", "--project", "notes", "--confirm", "notes", "--without-copy", "--json"); code != exitOK {
		t.Fatalf("remove --without-copy exited %d:\n%s", code, p.stderr())
	}
	body, _ := p.sent("DELETE /platform/projects/" + backendRef + "/backend")
	if body["without_copy"] != true {
		t.Fatalf("the removal sent %v", body)
	}
	var document struct {
		backendDocument
		FinalCopy bool `json:"final_copy"`
	}
	if err := json.Unmarshal([]byte(p.stdout()), &document); err != nil {
		t.Fatalf("decode: %v\n%s", err, p.stdout())
	}
	if document.FinalCopy || document.Status != "removing backend" {
		t.Fatalf("the document is %+v", document)
	}
}

func TestBackendRemoveOfABackendThatIsNotHealthyLeavesTheCopyToThePlatform(t *testing.T) {
	p := newBackendPlatform(t)
	p.backups = false
	p.setStatus(backendRef, "INIT_FAILED")
	if code := p.run("backend", "remove", "--project", "notes", "--confirm", "notes"); code != exitFailure {
		t.Fatalf("remove exited %d:\n%s", code, p.stderr())
	}
	if _, sent := p.sent("DELETE /platform/projects/" + backendRef + "/backend"); !sent {
		t.Fatal("no removal was sent")
	}
	if !strings.Contains(p.stderr(), "pass --without-copy") {
		t.Errorf("the platform's refusal has no hint:\n%s", p.stderr())
	}
}

func TestBackendRemoveOfAProjectWithNoBackend(t *testing.T) {
	p := newBackendPlatform(t)
	if code := p.run("backend", "remove", "--project", "landing", "--confirm", "landing"); code != exitFailure {
		t.Fatalf("remove exited %d:\n%s", code, p.stderr())
	}
	if !strings.Contains(p.stderr(), "has no backend") {
		t.Errorf("the error is %s", p.stderr())
	}
	if _, sent := p.sent("DELETE /platform/projects/" + siteOnlyRef + "/backend"); sent {
		t.Fatal("a removal was sent")
	}
}

func TestBackendUsage(t *testing.T) {
	p := newBackendPlatform(t)
	for _, args := range [][]string{
		{"backend", "start"},
		{"backend", "add", "more"},
		{"backend", "add", "--confirm", "notes"},
		{"backend", "--without-copy"},
		{"backend", "remove", "--force"},
	} {
		if code := p.run(args...); code != exitUsage {
			t.Errorf("%v exited %d:\n%s", args, code, p.stderr())
		}
	}
	if p.requestCount() != 0 {
		t.Fatalf("wrong usage sent %d requests", p.requestCount())
	}
	if code := p.run("backend", "remove", "--help"); code != exitOK || !strings.Contains(p.stdout(), "--without-copy") {
		t.Fatalf("backend remove --help exited %d:\n%s", code, p.stdout())
	}
}

// The whole life of a project that starts as a site, on the fake platform.
func TestASiteOnlyProjectGetsAndLosesABackend(t *testing.T) {
	p := newBackendPlatform(t)
	p.workdir = t.TempDir()
	steps := []struct {
		args   []string
		before func()
		want   string
	}{
		{args: []string{"create", "shop", "--no-backend"}, want: "is created"},
		{args: []string{"link", "shop"}, want: "is linked; it has no backend"},
		{args: []string{"backend"}, want: "has no backend"},
		{args: []string{"backend", "add"}, want: "is getting a backend: coming up"},
		{args: []string{"backend"}, before: func() { p.setStatus("rtbqwnkzmvlsxhdaepfc", "ACTIVE_HEALTHY") }, want: "has a backend: healthy"},
		{args: []string{"backend", "remove", "--confirm", "shop"}, want: "is going: removing backend"},
		{args: []string{"projects"}, before: func() { p.setStatus("rtbqwnkzmvlsxhdaepfc", "INACTIVE") }, want: "site only"},
	}
	for _, step := range steps {
		if step.before != nil {
			step.before()
		}
		p.out.Reset()
		if code := p.run(step.args...); code != exitOK {
			t.Fatalf("%v exited %d:\n%s", step.args, code, p.stderr())
		}
		if !strings.Contains(p.stdout(), step.want) {
			t.Fatalf("%v printed no %q:\n%s", step.args, step.want, p.stdout())
		}
		t.Logf("sibilla %s\n%s", strings.Join(step.args, " "), p.stdout())
	}
}

func TestAProjectAwaitingARestoreHasAWordOfItsOwn(t *testing.T) {
	if word := statusWord("RESTORING"); word != "waiting for restore" {
		t.Fatalf("RESTORING is %q", word)
	}
	if documentOfBackend(config.Project{Status: "RESTORING"}).Status != "waiting for restore" {
		t.Fatal("the backend document does not say it waits for a restore")
	}
}

package main

import (
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const testDigest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// fakeApps is what the fake platform keeps for apps.
type fakeApps struct {
	// settleAfter is how many reads of a pending deploy it takes to settle,
	// and outcome and outcomeReason how it settles.
	settleAfter   int
	outcome       string
	outcomeReason string
	variables     map[string]string
	registry      map[string]string
	logs          string
	previousLogs  string
}

// renderDeploy is one deploy as the platform answers it. The caller holds h.mu.
func (h *siteHarness) renderDeploy(deploy recordedDeploy) map[string]any {
	answer := map[string]any{
		"number": deploy.number, "created_at": "2026-11-30T10:00:00Z", "created_by": "marco@example.com",
		"files": deploy.files, "bytes": deploy.bytes, "live": deploy.number == h.live,
		"kind": "files", "image": nil, "digest": nil, "port": nil, "memory_mib": nil, "state": "ready", "reason": "",
	}
	if deploy.image != "" {
		answer["kind"], answer["image"], answer["digest"], answer["port"], answer["memory_mib"] = "image", deploy.image, testDigest, 3000, 512
		answer["state"], answer["reason"] = deploy.state, deploy.reason
	}
	return answer
}

// renderDeploys is the history newest first. The caller holds h.mu.
func (h *siteHarness) renderDeploys() []any {
	list := []any{}
	for i := len(h.deploys) - 1; i >= 0; i-- {
		list = append(list, h.renderDeploy(h.deploys[i]))
	}
	return list
}

// pendingDeploy is the number of the deploy on its way, or 0. The caller holds
// h.mu.
func (h *siteHarness) pendingDeploy() int {
	for _, deploy := range h.deploys {
		if deploy.state == "pending" {
			return deploy.number
		}
	}
	return 0
}

// replacePending fails the deploy on its way, the way a newer one does. The
// caller holds h.mu.
func (h *siteHarness) replacePending(by int) {
	for i := range h.deploys {
		if h.deploys[i].state == "pending" {
			h.deploys[i].state = "failed"
			h.deploys[i].reason = "deploy " + strconv.Itoa(by) + " replaced it before it was ready"
		}
	}
}

func (h *siteHarness) serveImageDeploy(w http.ResponseWriter, body []byte) {
	var request map[string]any
	if err := json.Unmarshal(body, &request); err != nil {
		writeJSONAnswer(w, http.StatusBadRequest, map[string]string{"message": "not JSON"})
		return
	}
	image, _ := request["image"].(string)
	if strings.Contains(image, "missing") {
		writeJSONAnswer(w, http.StatusBadRequest, map[string]string{"message": "the registry answered MANIFEST_UNKNOWN for " + image})
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	number := len(h.deploys) + 1
	h.replacePending(number)
	h.deploys = append(h.deploys, recordedDeploy{number: number, image: image, state: "pending"})
	answer := h.renderDeploy(h.deploys[number-1])
	answer["url"] = "https://" + testProjectRef + ".site.sibilla.localhost"
	writeJSONAnswer(w, http.StatusAccepted, answer)
}

func (h *siteHarness) serveDeploy(w http.ResponseWriter, raw string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	number, err := strconv.Atoi(raw)
	if err != nil || number < 1 || number > len(h.deploys) {
		writeJSONAnswer(w, http.StatusNotFound, map[string]string{"message": "deploy " + raw + " does not exist"})
		return
	}
	deploy := &h.deploys[number-1]
	if deploy.state == "pending" {
		deploy.polls++
		if deploy.polls >= h.apps.settleAfter && h.apps.outcome != "" {
			deploy.state, deploy.reason = h.apps.outcome, h.apps.outcomeReason
			if deploy.state == "ready" {
				h.live = number
			}
		}
	}
	writeJSONAnswer(w, http.StatusOK, h.renderDeploy(*deploy))
}

func (h *siteHarness) serveApp(w http.ResponseWriter, r *http.Request, body []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	route := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/platform/projects/"+testProjectRef+"/app")
	if h.apps.variables == nil {
		h.apps.variables = map[string]string{}
	}
	listVariables := func() {
		names := make([]string, 0, len(h.apps.variables))
		for name := range h.apps.variables {
			names = append(names, name)
		}
		slices.Sort(names)
		list := []any{}
		for _, name := range names {
			list = append(list, map[string]string{"name": name, "updated_at": "2026-11-30T10:00:00Z"})
		}
		writeJSONAnswer(w, http.StatusOK, map[string]any{"variables": list})
	}
	switch route {
	case "GET /env":
		listVariables()
	case "PUT /env":
		var request struct {
			Set   map[string]string `json:"set"`
			Unset []string          `json:"unset"`
		}
		if err := json.Unmarshal(body, &request); err != nil {
			writeJSONAnswer(w, http.StatusBadRequest, map[string]string{"message": "not JSON"})
			return
		}
		if _, port := request.Set["PORT"]; port {
			writeJSONAnswer(w, http.StatusBadRequest, map[string]string{"message": "PORT is the platform's"})
			return
		}
		for name, value := range request.Set {
			h.apps.variables[name] = value
		}
		for _, name := range request.Unset {
			delete(h.apps.variables, name)
		}
		listVariables()
	case "GET /registry":
		if h.apps.registry == nil {
			writeJSONAnswer(w, http.StatusNotFound, map[string]string{"message": "the project has no pull credentials"})
			return
		}
		writeJSONAnswer(w, http.StatusOK, map[string]string{"registry": h.apps.registry["registry"], "username": h.apps.registry["username"], "updated_at": "2026-11-30T10:00:00Z"})
	case "PUT /registry":
		var request map[string]string
		_ = json.Unmarshal(body, &request)
		h.apps.registry = request
		writeJSONAnswer(w, http.StatusOK, map[string]string{"registry": request["registry"], "username": request["username"], "updated_at": "2026-11-30T10:00:00Z"})
	case "DELETE /registry":
		if h.apps.registry == nil {
			writeJSONAnswer(w, http.StatusNotFound, map[string]string{"message": "the project has no pull credentials"})
			return
		}
		h.apps.registry = nil
		w.WriteHeader(http.StatusNoContent)
	case "GET /logs":
		logs := h.apps.logs
		if r.URL.Query().Get("previous") == "true" {
			logs = h.apps.previousLogs
		}
		if logs == "" {
			writeJSONAnswer(w, http.StatusNotFound, map[string]string{"message": "the project has no app running"})
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(logs + "tail=" + r.URL.Query().Get("tail") + "\n"))
	default:
		writeJSONAnswer(w, http.StatusMethodNotAllowed, map[string]string{"message": "not this route"})
	}
}

// newAppHarness is a site harness whose image deploys settle on the second read.
func newAppHarness(t *testing.T, outcome, reason string) *siteHarness {
	h := newSiteHarness(t)
	h.apps.settleAfter, h.apps.outcome, h.apps.outcomeReason = 2, outcome, reason
	h.pollEvery = time.Millisecond
	return h
}

// requestBody is the body of the last request to a route.
func (h *siteHarness) requestBody(route string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := len(h.requests) - 1; i >= 0; i-- {
		if h.requests[i].method+" "+h.requests[i].path == route {
			return string(h.requests[i].body)
		}
	}
	return ""
}

func TestDeployImageWaitsUntilItIsLive(t *testing.T) {
	h := newAppHarness(t, "ready", "")
	code := h.run("deploy", "--image", "ghcr.io/me/app:1.4", "--port", "8080", "--memory", "256", "--project", testProjectRef)
	if code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(h.requestBody("POST /platform/projects/"+testProjectRef+"/site/deploys")), &sent); err != nil {
		t.Fatalf("the deploy sent no JSON: %v", err)
	}
	if sent["image"] != "ghcr.io/me/app:1.4" || sent["port"] != float64(8080) || sent["memory_mib"] != float64(256) {
		t.Errorf("the deploy sent %v", sent)
	}
	for _, want := range []string{
		"deploying ghcr.io/me/app:1.4 to notes",
		"deploy 1 of notes is pending: ghcr.io/me/app:1.4 (sha256:0123456789ab)",
		"waiting for deploy 1 to be ready",
		"notes (deploy 1) is live at https://" + testProjectRef + ".site.sibilla.localhost",
	} {
		if !strings.Contains(h.stderr(), want) {
			t.Errorf("stderr is %q, want %q in it", h.stderr(), want)
		}
	}
	if h.stdout() != "" {
		t.Errorf("stdout is %q, want nothing", h.stdout())
	}
}

func TestDeployImageSendsNoDefaultsOfItsOwn(t *testing.T) {
	h := newAppHarness(t, "ready", "")
	if code := h.run("deploy", "--image", "ghcr.io/me/app:1.4", "--project", testProjectRef, "--no-wait"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	if body := h.requestBody("POST /platform/projects/" + testProjectRef + "/site/deploys"); body != `{"image":"ghcr.io/me/app:1.4"}` {
		t.Errorf("the deploy sent %s", body)
	}
}

func TestDeployImageThatFailsExitsOneWithTheReason(t *testing.T) {
	h := newAppHarness(t, "failed", "the app keeps crashing (exit code 1); its last lines:\n\x1b[31mpanic: no DATABASE_URL\x1b[0m\nexit")
	if code := h.run("deploy", "--image", "ghcr.io/me/app:1.5", "--project", testProjectRef); code != exitFailure {
		t.Fatalf("exit = %d, want 1: %s", code, h.stderr())
	}
	for _, want := range []string{
		"deploy 1 of notes failed",
		"error: deploy 1 of notes failed: the app keeps crashing (exit code 1); its last lines:",
		"sibilla app logs --previous",
		"       panic: no DATABASE_URL\n",
	} {
		if !strings.Contains(h.stderr(), want) {
			t.Errorf("stderr is %q, want %q in it", h.stderr(), want)
		}
	}
	if strings.Contains(h.stderr(), "\x1b") {
		t.Errorf("the app's escape codes reached the terminal: %q", h.stderr())
	}
}

func TestDeployImageUnderJSON(t *testing.T) {
	h := newAppHarness(t, "ready", "")
	if code := h.run("deploy", "--image", "ghcr.io/me/app:1.4", "--project", testProjectRef, "--json"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	var document struct {
		Number int    `json:"number"`
		URL    string `json:"url"`
		Kind   string `json:"kind"`
		Image  string `json:"image"`
		Digest string `json:"digest"`
		State  string `json:"state"`
		Live   bool   `json:"live"`
	}
	if err := json.Unmarshal([]byte(h.stdout()), &document); err != nil {
		t.Fatalf("stdout is %q, not one document: %v", h.stdout(), err)
	}
	if document.Number != 1 || document.Kind != "image" || document.State != "ready" || !document.Live || document.Digest != testDigest || document.URL == "" {
		t.Errorf("the document is %+v", document)
	}
	if h.stderr() != "" {
		t.Errorf("stderr is %q, want nothing", h.stderr())
	}

	failing := newAppHarness(t, "failed", "the image cannot be pulled: UNAUTHORIZED")
	if code := failing.run("deploy", "--image", "ghcr.io/me/private:1", "--project", testProjectRef, "--json"); code != exitFailure {
		t.Fatalf("a failed deploy exited %d", code)
	}
	var refusal struct {
		Error struct{ Message string } `json:"error"`
	}
	if err := json.Unmarshal([]byte(failing.stderr()), &refusal); err != nil || !strings.Contains(refusal.Error.Message, "UNAUTHORIZED") {
		t.Errorf("stderr is %q (%v)", failing.stderr(), err)
	}
	if failing.stdout() != "" {
		t.Errorf("stdout is %q, want nothing", failing.stdout())
	}
}

func TestDeployImageNoWaitReturnsThePendingDeploy(t *testing.T) {
	h := newAppHarness(t, "ready", "")
	if code := h.run("deploy", "--image", "ghcr.io/me/app:1.4", "--project", testProjectRef, "--no-wait"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	if !strings.Contains(h.stdout(), "deploy 1 of notes is pending") || !strings.Contains(h.stdout(), "sibilla deploys 1") {
		t.Errorf("stdout is %q", h.stdout())
	}
	for _, path := range h.requestPaths() {
		if strings.Contains(path, "/site/deploys/") {
			t.Errorf("--no-wait still asked %s", path)
		}
	}
}

func TestDeployImageGivesUpAfterTheWaitLimit(t *testing.T) {
	h := newAppHarness(t, "", "")
	h.waitLimit = 20 * time.Millisecond
	if code := h.run("deploy", "--image", "ghcr.io/me/app:1.4", "--project", testProjectRef); code != exitFailure {
		t.Fatalf("exit = %d, want 1", code)
	}
	for _, want := range []string{"deploy 1 is still pending after", "the deploy goes on: run sibilla deploys 1"} {
		if !strings.Contains(h.stderr(), want) {
			t.Errorf("stderr is %q, want %q in it", h.stderr(), want)
		}
	}
}

func TestDeployImageShowsThePlatformsRefusal(t *testing.T) {
	h := newAppHarness(t, "ready", "")
	if code := h.run("deploy", "--image", "ghcr.io/me/missing:1", "--project", testProjectRef); code != exitFailure {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(h.stderr(), "MANIFEST_UNKNOWN") {
		t.Errorf("stderr is %q", h.stderr())
	}
}

func TestDeployImageWrongUsage(t *testing.T) {
	for _, args := range [][]string{
		{"deploy", "--image", ""},
		{"deploy", "dist", "--image", "ghcr.io/me/app:1"},
		{"deploy", "--image", "ghcr.io/me/app:1", "--port", "0"},
		{"deploy", "--image", "ghcr.io/me/app:1", "--port", "http"},
		{"deploy", "--image", "ghcr.io/me/app:1", "--memory", "1.5"},
		{"deploy", "dist", "--port", "3000"},
		{"deploy", "dist", "--memory", "256"},
		{"deploy", "dist", "--no-wait"},
		{"deploys", "0"},
		{"deploys", "1", "2"},
	} {
		h := newAppHarness(t, "ready", "")
		if code := h.run(args...); code != exitUsage {
			t.Errorf("%v exited %d, want 2: %s", args, code, h.stderr())
		}
		if len(h.requests) != 0 {
			t.Errorf("%v sent %v", args, h.requestPaths())
		}
	}
}

func TestRollbackToAnImageWaitsForIt(t *testing.T) {
	h := newAppHarness(t, "ready", "")
	for _, image := range []string{"ghcr.io/me/app:1", "ghcr.io/me/app:2"} {
		if code := h.run("deploy", "--image", image, "--project", testProjectRef); code != exitOK {
			t.Fatalf("exit = %d: %s", code, h.stderr())
		}
	}
	h.errOut.Reset()
	if code := h.run("rollback", "1", "--project", testProjectRef); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	if !strings.Contains(h.stderr(), "waiting for deploy 1 to be ready") || !strings.Contains(h.stderr(), "notes (deploy 1) is live at") {
		t.Errorf("stderr is %q", h.stderr())
	}

	h.errOut.Reset()
	if code := h.run("rollback", "2", "--project", testProjectRef, "--no-wait"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	if !strings.Contains(h.stdout(), "deploy 2 of notes is pending") {
		t.Errorf("stdout is %q", h.stdout())
	}
}

func TestDeploysListsTheHistoryAndShowsOne(t *testing.T) {
	h := newAppHarness(t, "ready", "")
	folder := siteFolderAt(t, map[string]string{"index.html": "x"})
	if code := h.run("deploy", folder, "--project", testProjectRef); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	if code := h.run("deploy", "--image", "ghcr.io/me/app:1", "--project", testProjectRef); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	h.apps.outcome, h.apps.outcomeReason = "failed", "the image cannot be pulled: UNAUTHORIZED\nmore"
	if code := h.run("deploy", "--image", "ghcr.io/me/private:1", "--project", testProjectRef); code != exitFailure {
		t.Fatalf("exit = %d, want 1", code)
	}
	h.out.Reset()

	if code := h.run("deploys", "--project", testProjectRef); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	lines := strings.Split(h.stdout(), "\n")
	for i, want := range [][]string{
		{"DEPLOY", "KIND", "CONTENT", "STATE", "CREATED"},
		{"3", "image", "ghcr.io/me/private:1 (sha256:0123456789ab)", "failed"},
		{"2", "image", "ghcr.io/me/app:1 (sha256:0123456789ab)", "live"},
		{"1", "files", "1 files", "ready"},
		{"deploy 3: the image cannot be pulled: UNAUTHORIZED"},
	} {
		for _, cell := range want {
			if i >= len(lines) || !strings.Contains(lines[i], cell) {
				t.Errorf("the history is %q, want %q on line %d", h.stdout(), cell, i+1)
			}
		}
	}
	if strings.Contains(h.stdout(), "more") {
		t.Errorf("the list shows more than a reason's first line: %q", h.stdout())
	}
	h.out.Reset()

	if code := h.run("deploys", "3", "--project", testProjectRef); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	for _, want := range []string{"deploy 3 of notes failed", "image     ghcr.io/me/private:1", "digest    " + testDigest, "memory    512 MiB", "reason    the image cannot be pulled: UNAUTHORIZED", "more", "by marco@example.com"} {
		if !strings.Contains(h.stdout(), want) {
			t.Errorf("one deploy is %q, want %q in it", h.stdout(), want)
		}
	}
	h.out.Reset()

	if code := h.run("deploys", "--project", testProjectRef, "--json"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	var listed struct {
		Live    *int `json:"live"`
		Deploys []struct {
			Number int    `json:"number"`
			Kind   string `json:"kind"`
			State  string `json:"state"`
		} `json:"deploys"`
	}
	if err := json.Unmarshal([]byte(h.stdout()), &listed); err != nil || len(listed.Deploys) != 3 || listed.Live == nil || *listed.Live != 2 {
		t.Fatalf("the list is %q (%v)", h.stdout(), err)
	}
	if listed.Deploys[2].Kind != "files" || listed.Deploys[0].State != "failed" {
		t.Errorf("the list is %+v", listed.Deploys)
	}

	if code := h.run("deploys", "9", "--project", testProjectRef); code != exitFailure {
		t.Fatalf("a deploy that is not there exited %d", code)
	}
	if !strings.Contains(h.stderr(), "deploy 9 does not exist") {
		t.Errorf("stderr is %q", h.stderr())
	}
}

func TestDeploysOfAnEmptySite(t *testing.T) {
	h := newAppHarness(t, "ready", "")
	if code := h.run("deploys", "--project", testProjectRef); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	if !strings.Contains(h.stdout(), "notes has no deploy yet") {
		t.Errorf("stdout is %q", h.stdout())
	}
}

// withStdin makes the next run read these bytes on stdin.
func (h *siteHarness) withStdin(contents string) {
	h.t.Helper()
	file, err := os.CreateTemp(h.t.TempDir(), "stdin")
	if err != nil {
		h.t.Fatalf("create stdin: %v", err)
	}
	h.t.Cleanup(func() { file.Close() })
	if _, err := file.WriteString(contents); err != nil {
		h.t.Fatalf("write stdin: %v", err)
	}
	if _, err := file.Seek(0, 0); err != nil {
		h.t.Fatalf("rewind stdin: %v", err)
	}
	h.stdin = file
}

func TestAppEnvSetListAndUnset(t *testing.T) {
	h := newAppHarness(t, "ready", "")
	if code := h.run("app", "env", "list", "--project", testProjectRef); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	if !strings.Contains(h.stdout(), "the app of notes has no variables") {
		t.Errorf("an empty list is %q", h.stdout())
	}
	h.out.Reset()

	h.withStdin("s3cret value\n")
	if code := h.run("app", "env", "set", "GREETING=hello world", "API_KEY", "--project", testProjectRef); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	var sent struct {
		Set   map[string]string `json:"set"`
		Unset []string          `json:"unset"`
	}
	if err := json.Unmarshal([]byte(h.requestBody("PUT /platform/projects/"+testProjectRef+"/app/env")), &sent); err != nil {
		t.Fatalf("set sent no JSON: %v", err)
	}
	if sent.Set["GREETING"] != "hello world" || sent.Set["API_KEY"] != "s3cret value" || sent.Unset != nil {
		t.Errorf("set sent %+v", sent)
	}
	if !strings.Contains(h.stdout(), "API_KEY, GREETING set for the app of notes") {
		t.Errorf("set printed %q", h.stdout())
	}
	if strings.Contains(h.stdout()+h.stderr(), "s3cret") {
		t.Errorf("a value was printed: %q", h.stdout()+h.stderr())
	}
	h.out.Reset()

	if code := h.run("app", "env", "list", "--project", testProjectRef); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	for _, want := range []string{"NAME", "UPDATED", "API_KEY", "GREETING", "2026-11-30T10:00:00Z"} {
		if !strings.Contains(h.stdout(), want) {
			t.Errorf("the list is %q, want %q in it", h.stdout(), want)
		}
	}
	h.out.Reset()

	if code := h.run("app", "env", "unset", "GREETING", "--project", testProjectRef, "--json"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	var listed struct {
		Variables []struct{ Name string } `json:"variables"`
	}
	if err := json.Unmarshal([]byte(h.stdout()), &listed); err != nil || len(listed.Variables) != 1 || listed.Variables[0].Name != "API_KEY" {
		t.Errorf("unset printed %q (%v)", h.stdout(), err)
	}
	if body := h.requestBody("PUT /platform/projects/" + testProjectRef + "/app/env"); body != `{"unset":["GREETING"]}` {
		t.Errorf("unset sent %s", body)
	}
}

func TestAppEnvShowsThePlatformsRefusal(t *testing.T) {
	h := newAppHarness(t, "ready", "")
	if code := h.run("app", "env", "set", "PORT=1", "--project", testProjectRef); code != exitFailure {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(h.stderr(), "PORT is the platform's") {
		t.Errorf("stderr is %q", h.stderr())
	}
}

func TestAppEnvWrongUsage(t *testing.T) {
	for _, args := range [][]string{
		{"app"},
		{"app", "nope"},
		{"app", "env"},
		{"app", "env", "list", "X"},
		{"app", "env", "set"},
		{"app", "env", "set", "=value"},
		{"app", "env", "set", "A=1", "A=2"},
		{"app", "env", "set", "A", "B"},
		{"app", "env", "unset"},
		{"app", "env", "unset", "A=1"},
		{"app", "registry"},
		{"app", "registry", "set", "ghcr.io"},
		{"app", "registry", "show", "ghcr.io"},
		{"app", "logs", "now"},
		{"app", "logs", "--tail", "0"},
		{"app", "logs", "--tail", "1001"},
		{"app", "logs", "--json"},
	} {
		h := newAppHarness(t, "ready", "")
		if code := h.run(args...); code != exitUsage {
			t.Errorf("%v exited %d, want 2: %s", args, code, h.stderr())
		}
		if len(h.requests) != 0 {
			t.Errorf("%v sent %v", args, h.requestPaths())
		}
	}
}

func TestAppRegistrySetShowAndClear(t *testing.T) {
	h := newAppHarness(t, "ready", "")
	if code := h.run("app", "registry", "show", "--project", testProjectRef); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	if !strings.Contains(h.stdout(), "notes has no pull credentials") {
		t.Errorf("show printed %q", h.stdout())
	}
	h.out.Reset()

	h.withStdin("ghp_token\n")
	if code := h.run("app", "registry", "set", "ghcr.io", "me", "--project", testProjectRef); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	var sent map[string]string
	_ = json.Unmarshal([]byte(h.requestBody("PUT /platform/projects/"+testProjectRef+"/app/registry")), &sent)
	if sent["registry"] != "ghcr.io" || sent["username"] != "me" || sent["password"] != "ghp_token" {
		t.Errorf("set sent %v", sent)
	}
	if !strings.Contains(h.stdout(), "notes pulls its images from ghcr.io as me") || strings.Contains(h.stdout(), "ghp_token") {
		t.Errorf("set printed %q", h.stdout())
	}
	h.out.Reset()

	if code := h.run("app", "registry", "show", "--project", testProjectRef, "--json"); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	var shown struct {
		Registry *string `json:"registry"`
		Username *string `json:"username"`
	}
	if err := json.Unmarshal([]byte(h.stdout()), &shown); err != nil || shown.Registry == nil || *shown.Registry != "ghcr.io" || *shown.Username != "me" {
		t.Errorf("show printed %q (%v)", h.stdout(), err)
	}
	h.out.Reset()

	if code := h.run("app", "registry", "clear", "--project", testProjectRef); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	if !strings.Contains(h.stdout(), "notes has no pull credentials any more") {
		t.Errorf("clear printed %q", h.stdout())
	}
	if code := h.run("app", "registry", "clear", "--project", testProjectRef); code != exitFailure {
		t.Fatalf("a second clear exited %d, want 1", code)
	}
	if !strings.Contains(h.stderr(), "the project has no pull credentials") {
		t.Errorf("stderr is %q", h.stderr())
	}
}

func TestAppRegistrySetRefusesAnEmptyToken(t *testing.T) {
	h := newAppHarness(t, "ready", "")
	h.withStdin("\n")
	if code := h.run("app", "registry", "set", "ghcr.io", "me", "--project", testProjectRef); code != exitUsage {
		t.Fatalf("exit = %d, want 2", code)
	}
	if len(h.requests) != 0 {
		t.Errorf("an empty token sent %v", h.requestPaths())
	}
}

func TestAppLogs(t *testing.T) {
	h := newAppHarness(t, "ready", "")
	if code := h.run("app", "logs", "--project", testProjectRef); code != exitFailure {
		t.Fatalf("logs with no app exited %d, want 1", code)
	}
	if !strings.Contains(h.stderr(), "the project has no app running") || !strings.Contains(h.stderr(), "sibilla deploy --image") {
		t.Errorf("stderr is %q", h.stderr())
	}

	h.apps.logs = "listening on 0.0.0.0:3000\n\x1b[32mGET /\x1b[0m\t200\n"
	h.apps.previousLogs = "panic: boom\n"
	if code := h.run("app", "logs", "--project", testProjectRef); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	if h.stdout() != "listening on 0.0.0.0:3000\nGET /\t200\ntail=200\n" {
		t.Errorf("the logs are %q", h.stdout())
	}
	h.out.Reset()

	if code := h.run("app", "logs", "--tail", "5", "--previous", "--project", testProjectRef); code != exitOK {
		t.Fatalf("exit = %d: %s", code, h.stderr())
	}
	if h.stdout() != "panic: boom\ntail=5\n" {
		t.Errorf("the previous logs are %q", h.stdout())
	}
}

func TestAppHelpIsOurs(t *testing.T) {
	h := newAppHarness(t, "ready", "")
	if code := h.run("app", "--help"); code != exitOK {
		t.Fatalf("exit = %d", code)
	}
	for _, want := range []string{"sibilla app env set NAME=value", "sibilla app registry set", "sibilla app logs"} {
		if !strings.Contains(h.stdout(), want) {
			t.Errorf("the help is %q, want %q in it", h.stdout(), want)
		}
	}
	if h.execCalls != 0 {
		t.Error("the help ran the official CLI")
	}
}

func TestCleanLinesKeepsLinesAndDropsEscapes(t *testing.T) {
	got := cleanLines("a\x1b[1;31mred\x1b[0m\r\nb\tc\x07\u009b\n")
	if got != "ared\nb\tc\n" {
		t.Errorf("cleanLines = %q", got)
	}
}

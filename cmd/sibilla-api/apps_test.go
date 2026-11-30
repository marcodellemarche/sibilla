package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"sibilla/internal/appimage"
	"sibilla/internal/engine"
	"sibilla/internal/pgtest"
	"sibilla/internal/store"
)

const testDigest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"

// appAPI is the API with a resolver that knows one image, ghcr.io/me/app:1,
// and refuses everything else with the registry's sentence.
type appAPI struct {
	handler  http.Handler
	store    *store.Store
	engine   *fakeEngine
	token    string
	ref      string
	resolved []*appimage.Credentials
}

func newAppAPI(t *testing.T) *appAPI {
	t.Helper()
	s, err := store.Open(context.Background(), pgtest.New(t))
	if err != nil {
		t.Fatalf("open the store: %v", err)
	}
	t.Cleanup(s.Close)
	fake := newFakeEngine()
	a, handler := newAPIWithURL(storeBackend{s}, fake, testVersions,
		publicURL{Scheme: "http", Domain: testProjectDomain}, log.New(io.Discard, "", 0))
	a.maxAppMemoryMiB = 1024
	test := &appAPI{handler: handler, store: s, engine: fake}
	a.resolveImage = func(_ context.Context, reference string, credentials *appimage.Credentials) (appimage.Pinned, error) {
		test.resolved = append(test.resolved, credentials)
		if reference != "ghcr.io/me/app:1" {
			return appimage.Pinned{}, fmt.Errorf("%w: %s: MANIFEST_UNKNOWN: manifest unknown", appimage.ErrRefused, reference)
		}
		return appimage.Pinned{Reference: "ghcr.io/me/app@" + testDigest, Digest: testDigest}, nil
	}
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	test.token = token
	test.ref = healthyProjectWithToken(t, handler, s, token, org.Slug, "first").Ref
	return test
}

func (a *appAPI) deployImage(t *testing.T, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/platform/projects/"+a.ref+"/site/deploys", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+a.token)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	rec := httptest.NewRecorder()
	a.handler.ServeHTTP(rec, req)
	return rec
}

func (a *appAPI) path(suffix string) string { return "/platform/projects/" + a.ref + suffix }

func TestAnImageDeployIsPendingWithItsDigest(t *testing.T) {
	a := newAppAPI(t)
	rec := a.deployImage(t, `{"image": "ghcr.io/me/app:1", "port": 8080, "memory_mib": 256}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("the deploy answered %d: %s", rec.Code, rec.Body.String())
	}
	deployed := decodeJSON[siteDeployedResponse](t, rec)
	if deployed.Kind != "image" || deployed.State != "pending" || deployed.Live || *deployed.Image != "ghcr.io/me/app:1" ||
		*deployed.Digest != testDigest || *deployed.Port != 8080 || *deployed.MemoryMiB != 256 {
		t.Fatalf("deployed = %+v", deployed)
	}

	site := siteOf(t, a.handler, a.ref, a.token)
	if site.Live != nil || site.Pending == nil || *site.Pending != 1 {
		t.Fatalf("site = %+v, want deploy 1 pending and nothing live", site)
	}
	one := do(t, a.handler, http.MethodGet, a.path("/site/deploys/1"), a.token, "")
	if one.Code != http.StatusOK {
		t.Fatalf("GET the deploy answered %d: %s", one.Code, one.Body.String())
	}
	if got := decodeJSON[siteDeploySummary](t, one); got.State != "pending" || got.Kind != "image" || got.Reason != "" {
		t.Fatalf("GET the deploy = %+v", got)
	}
	if missing := do(t, a.handler, http.MethodGet, a.path("/site/deploys/9"), a.token, ""); missing.Code != http.StatusNotFound {
		t.Errorf("an unknown deploy answered %d", missing.Code)
	}
}

func TestAnImageDeployTakesTheDefaults(t *testing.T) {
	a := newAppAPI(t)
	rec := a.deployImage(t, `{"image": "ghcr.io/me/app:1"}`)
	deployed := decodeJSON[siteDeployedResponse](t, rec)
	if *deployed.Port != 3000 || *deployed.MemoryMiB != 512 {
		t.Fatalf("defaults = port %d memory %d", *deployed.Port, *deployed.MemoryMiB)
	}
}

func TestImageDeployRefusals(t *testing.T) {
	a := newAppAPI(t)
	for name, test := range map[string]struct {
		body string
		says string
	}{
		"no image":                   {body: `{}`, says: "image"},
		"an unknown field":           {body: `{"image": "ghcr.io/me/app:1", "replicas": 2}`, says: "replicas"},
		"a port out of range":        {body: `{"image": "ghcr.io/me/app:1", "port": 70000}`, says: "port"},
		"too little memory":          {body: `{"image": "ghcr.io/me/app:1", "memory_mib": 16}`, says: "memory_mib"},
		"over max_app_memory":        {body: `{"image": "ghcr.io/me/app:1", "memory_mib": 2048}`, says: "1024 MiB"},
		"a tag the registry has not": {body: `{"image": "ghcr.io/me/app:9"}`, says: "MANIFEST_UNKNOWN"},
		"not JSON":                   {body: `image=x`, says: "JSON"},
	} {
		rec := a.deployImage(t, test.body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), test.says) {
			t.Errorf("%s answered %d: %s", name, rec.Code, rec.Body.String())
		}
	}
	if site := siteOf(t, a.handler, a.ref, a.token); len(site.Deploys) != 0 {
		t.Fatalf("a refused deploy was stored: %+v", site.Deploys)
	}
}

func TestTheDeployResolvesWithThePullCredentials(t *testing.T) {
	a := newAppAPI(t)
	put := do(t, a.handler, http.MethodPut, a.path("/app/registry"), a.token,
		`{"registry": "ghcr.io", "username": "me", "password": "ghp_secret"}`)
	if put.Code != http.StatusOK || strings.Contains(put.Body.String(), "ghp_secret") {
		t.Fatalf("PUT the credentials answered %d: %s", put.Code, put.Body.String())
	}
	got := do(t, a.handler, http.MethodGet, a.path("/app/registry"), a.token, "")
	if got.Code != http.StatusOK || strings.Contains(got.Body.String(), "ghp_secret") || !strings.Contains(got.Body.String(), `"username":"me"`) {
		t.Fatalf("GET the credentials answered %d: %s", got.Code, got.Body.String())
	}
	a.deployImage(t, `{"image": "ghcr.io/me/app:1"}`)
	if len(a.resolved) != 1 || a.resolved[0] == nil || a.resolved[0].Password != "ghp_secret" {
		t.Fatalf("the resolver got %+v", a.resolved)
	}

	if rec := do(t, a.handler, http.MethodDelete, a.path("/app/registry"), a.token, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE answered %d", rec.Code)
	}
	if rec := do(t, a.handler, http.MethodDelete, a.path("/app/registry"), a.token, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("a second DELETE answered %d", rec.Code)
	}
	if rec := do(t, a.handler, http.MethodGet, a.path("/app/registry"), a.token, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("GET with none answered %d", rec.Code)
	}
	if rec := do(t, a.handler, http.MethodPut, a.path("/app/registry"), a.token, `{"registry": "not a host", "username": "u", "password": "p"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("a bad registry answered %d", rec.Code)
	}
}

func TestAppVariablesNeverShowAValue(t *testing.T) {
	a := newAppAPI(t)
	put := do(t, a.handler, http.MethodPut, a.path("/app/env"), a.token, `{"set": {"API_KEY": "s3cret", "MODE": "prod"}}`)
	if put.Code != http.StatusOK || strings.Contains(put.Body.String(), "s3cret") {
		t.Fatalf("PUT answered %d: %s", put.Code, put.Body.String())
	}
	got := do(t, a.handler, http.MethodGet, a.path("/app/env"), a.token, "")
	listed := decodeJSON[appVariablesResponse](t, got)
	if strings.Contains(got.Body.String(), "s3cret") || len(listed.Variables) != 2 || listed.Variables[0].Name != "API_KEY" || listed.Variables[0].UpdatedAt == "" {
		t.Fatalf("GET = %s", got.Body.String())
	}
	unset := do(t, a.handler, http.MethodPut, a.path("/app/env"), a.token, `{"unset": ["MODE"]}`)
	if listed := decodeJSON[appVariablesResponse](t, unset); len(listed.Variables) != 1 {
		t.Fatalf("after the unset = %+v", listed)
	}
	for _, body := range []string{`{"set": {"1BAD": "x"}}`, `{"set": {"PORT": "1"}}`, `{}`, `{"set": {"A": 1}}`} {
		if rec := do(t, a.handler, http.MethodPut, a.path("/app/env"), a.token, body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s answered %d: %s", body, rec.Code, rec.Body.String())
		}
	}

	events, err := a.store.AllAuditEvents(context.Background())
	if err != nil {
		t.Fatalf("read the audit: %v", err)
	}
	found := false
	for _, event := range events {
		if event.Action == "app.env_changed" {
			found = true
			if strings.Contains(fmt.Sprint(event.Details), "s3cret") {
				t.Errorf("the audit holds a value: %v", event.Details)
			}
		}
	}
	if !found {
		t.Error("no app.env_changed event")
	}
}

func TestAppLogs(t *testing.T) {
	a := newAppAPI(t)
	a.engine.apps().logs = "listening on 3000\n"
	rec := do(t, a.handler, http.MethodGet, a.path("/app/logs?tail=50"), a.token, "")
	if rec.Code != http.StatusOK || rec.Body.String() != "listening on 3000\n" || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("logs answered %d %q", rec.Code, rec.Body.String())
	}
	if rec := do(t, a.handler, http.MethodGet, a.path("/app/logs?tail=0"), a.token, ""); rec.Code != http.StatusBadRequest {
		t.Errorf("tail=0 answered %d", rec.Code)
	}
	a.engine.apps().noApp = true
	if rec := do(t, a.handler, http.MethodGet, a.path("/app/logs?previous=true"), a.token, ""); rec.Code != http.StatusNotFound {
		t.Errorf("no app answered %d", rec.Code)
	}
}

func TestAnotherOrganizationCannotTouchTheApp(t *testing.T) {
	a := newAppAPI(t)
	_, stranger, _ := userWithOrg(t, a.store, "two@example.com", "two")
	for _, route := range []struct{ method, path, body string }{
		{http.MethodGet, "/app/env", ""},
		{http.MethodPut, "/app/env", `{"set": {"A": "b"}}`},
		{http.MethodGet, "/app/registry", ""},
		{http.MethodGet, "/app/logs", ""},
		{http.MethodGet, "/site/deploys/1", ""},
	} {
		if rec := do(t, a.handler, route.method, a.path(route.path), stranger, route.body); rec.Code != http.StatusNotFound {
			t.Errorf("%s %s answered %d to a stranger", route.method, route.path, rec.Code)
		}
	}
}

// reconcileApps runs one pass of the reconciler's app sync at now.
func reconcileApps(a *appAPI, now time.Time) {
	r := newReconciler(storeBackend{a.store}, a.engine, log.New(io.Discard, "", 0))
	r.now = func() time.Time { return now }
	r.syncApps(context.Background())
}

func TestTheReconcilerMakesAReadyAppLive(t *testing.T) {
	a := newAppAPI(t)
	do(t, a.handler, http.MethodPut, a.path("/app/env"), a.token, `{"set": {"MODE": "prod"}}`)
	uploadSite(t, a.handler, a.ref, a.token, "application/gzip", tarOf(t, tarEntry{path: "index.html", body: "files"}))
	a.deployImage(t, `{"image": "ghcr.io/me/app:1", "port": 8080}`)

	reconcileApps(a, time.Now())
	app, ok := a.engine.runningApp(a.ref)
	if !ok || app.Deploy != 2 || app.Image != "ghcr.io/me/app@"+testDigest || app.Port != 8080 || app.Env["MODE"] != "prod" {
		t.Fatalf("the app runs %+v (%v)", app, ok)
	}
	if site := siteOf(t, a.handler, a.ref, a.token); *site.Live != 1 {
		t.Fatalf("live = %d before the app is ready", *site.Live)
	}

	a.engine.setAppState(2, engine.AppState{Ready: true})
	reconcileApps(a, time.Now())
	site := siteOf(t, a.handler, a.ref, a.token)
	if *site.Live != 2 || site.Pending != nil {
		t.Fatalf("live %d pending %v, want 2 and none", *site.Live, site.Pending)
	}

	// Files again: the app goes away.
	rolled := do(t, a.handler, http.MethodPost, a.path("/site/rollback"), a.token, `{"number": 1}`)
	if rolled.Code != http.StatusOK {
		t.Fatalf("rollback to files answered %d: %s", rolled.Code, rolled.Body.String())
	}
	reconcileApps(a, time.Now())
	if _, ok := a.engine.runningApp(a.ref); ok {
		t.Fatal("the app still runs with files live")
	}

	// And back to the image: pending again until ready.
	back := do(t, a.handler, http.MethodPost, a.path("/site/rollback"), a.token, `{"number": 2}`)
	if back.Code != http.StatusAccepted || decodeJSON[siteDeployedResponse](t, back).Live {
		t.Fatalf("rollback to the image answered %d: %s", back.Code, back.Body.String())
	}
	reconcileApps(a, time.Now())
	if site := siteOf(t, a.handler, a.ref, a.token); *site.Live != 2 {
		t.Fatalf("live = %d after the image is ready again", *site.Live)
	}
}

func TestAFailingAppLeavesThePreviousDeployLive(t *testing.T) {
	a := newAppAPI(t)
	uploadSite(t, a.handler, a.ref, a.token, "application/gzip", tarOf(t, tarEntry{path: "index.html", body: "files"}))
	a.deployImage(t, `{"image": "ghcr.io/me/app:1"}`)
	a.engine.setAppState(2, engine.AppState{Failed: "the app keeps crashing (exit code 1); its last lines:\nboom"})

	reconcileApps(a, time.Now())
	deploy := decodeJSON[siteDeploySummary](t, do(t, a.handler, http.MethodGet, a.path("/site/deploys/2"), a.token, ""))
	if deploy.State != "failed" || !strings.Contains(deploy.Reason, "boom") {
		t.Fatalf("deploy 2 = %+v", deploy)
	}
	if site := siteOf(t, a.handler, a.ref, a.token); *site.Live != 1 || site.Pending != nil {
		t.Fatalf("site = %+v, want files live", site)
	}
	reconcileApps(a, time.Now())
	if _, ok := a.engine.runningApp(a.ref); ok {
		t.Fatal("the failed app still runs with files live")
	}
}

func TestAnAppNotReadyInFiveMinutesFails(t *testing.T) {
	a := newAppAPI(t)
	a.deployImage(t, `{"image": "ghcr.io/me/app:1"}`)
	a.engine.apps().logs = "still booting\n"

	reconcileApps(a, time.Now().Add(4*time.Minute))
	if deploy := decodeJSON[siteDeploySummary](t, do(t, a.handler, http.MethodGet, a.path("/site/deploys/1"), a.token, "")); deploy.State != "pending" {
		t.Fatalf("deploy 1 is %s after four minutes", deploy.State)
	}
	reconcileApps(a, time.Now().Add(6*time.Minute))
	deploy := decodeJSON[siteDeploySummary](t, do(t, a.handler, http.MethodGet, a.path("/site/deploys/1"), a.token, ""))
	if deploy.State != "failed" || !strings.Contains(deploy.Reason, "not ready within 5m0s") || !strings.Contains(deploy.Reason, "still booting") {
		t.Fatalf("deploy 1 = %+v", deploy)
	}
}

func TestADeletedProjectLosesItsApp(t *testing.T) {
	a := newAppAPI(t)
	a.deployImage(t, `{"image": "ghcr.io/me/app:1"}`)
	reconcileApps(a, time.Now())
	if _, ok := a.engine.runningApp(a.ref); !ok {
		t.Fatal("the app does not run")
	}
	if _, err := a.store.SetProjectStatus(context.Background(), store.SystemActor, a.ref, store.ProjectDeleting); err != nil {
		t.Fatalf("delete the project: %v", err)
	}
	reconcileApps(a, time.Now())
	if _, ok := a.engine.runningApp(a.ref); ok {
		t.Fatal("the app of a deleted project still runs")
	}
}

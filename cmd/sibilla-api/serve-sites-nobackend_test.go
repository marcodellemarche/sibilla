package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"sibilla/internal/store"
)

// The API host of a project with no backend reaches the sites server, which
// answers every method with a 503 a browser can read (decision 0026).

func apiHostRequest(method, ref, path string) *http.Request {
	return httptest.NewRequest(method, "https://"+ref+"."+testProjectDomain+path, nil)
}

func TestTheAPIHostOfAProjectWithNoBackendAnswers503(t *testing.T) {
	fake := newFakeSiteStore(testSiteRef, 1, map[string]string{"index.html": "home"})
	fake.statuses = map[string]store.ProjectStatus{testSiteRef: store.ProjectNoBackend}
	handler := newTestSitesHandler(fake)

	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPatch, http.MethodDelete, http.MethodHead} {
		req := apiHostRequest(method, testSiteRef, "/rest/v1/todos?select=*")
		req.Header.Set("Origin", "https://app.example.com")
		rec := siteAnswers(t, handler, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s = %d, want 503", method, rec.Code)
			continue
		}
		for header, want := range map[string]string{
			"Content-Type":                "application/json",
			"Cache-Control":               "no-store",
			"Access-Control-Allow-Origin": "*",
		} {
			if got := rec.Header().Get(header); got != want {
				t.Errorf("%s: %s = %q, want %q", method, header, got, want)
			}
		}
		if method == http.MethodHead {
			if rec.Body.Len() != 0 {
				t.Errorf("HEAD has a body: %q", rec.Body.String())
			}
			continue
		}
		var answer absentBackendAnswer
		if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
			t.Fatalf("%s: the body is not JSON: %q", method, rec.Body.String())
		}
		want := absentBackendAnswer{Code: "no_backend", Message: "project " + testSiteRef + " has no backend"}
		if answer != want {
			t.Errorf("%s: body = %+v, want %+v", method, answer, want)
		}
	}
	if fake.liveReads != 0 {
		t.Errorf("the API host read the site %d times", fake.liveReads)
	}
}

func TestTheAPIHostOfAProjectAwaitingARestoreSaysSo(t *testing.T) {
	fake := newFakeSiteStore(testSiteRef, 1, map[string]string{"index.html": "home"})
	fake.statuses = map[string]store.ProjectStatus{testSiteRef: store.ProjectAwaitingRestore}
	rec := siteAnswers(t, newTestSitesHandler(fake), apiHostRequest(http.MethodGet, testSiteRef, "/rest/v1/todos"))
	var answer absentBackendAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil || rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("the answer = %d %q", rec.Code, rec.Body.String())
	}
	if want := (absentBackendAnswer{Code: "backend_awaiting_restore", Message: "the backend of project " + testSiteRef + " is waiting to be restored"}); answer != want {
		t.Errorf("body = %+v, want %+v", answer, want)
	}
}

func TestTheAPIHostAnswersABrowsersPreflight(t *testing.T) {
	fake := newFakeSiteStore(testSiteRef, 1, nil)
	fake.statuses = map[string]store.ProjectStatus{testSiteRef: store.ProjectNoBackend}
	req := apiHostRequest(http.MethodOptions, testSiteRef, "/auth/v1/token")
	req.Header.Set("Origin", "https://app.example.com")
	req.Header.Set("Access-Control-Request-Method", "POST")
	req.Header.Set("Access-Control-Request-Headers", "apikey, authorization, content-type, x-client-info")
	rec := siteAnswers(t, newTestSitesHandler(fake), req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("OPTIONS = %d, want 204", rec.Code)
	}
	for header, want := range map[string]string{
		"Access-Control-Allow-Origin":  "*",
		"Access-Control-Allow-Methods": "POST",
		"Access-Control-Allow-Headers": "apikey, authorization, content-type, x-client-info",
	} {
		if got := rec.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
}

func TestTheAPIHostOfOtherProjects(t *testing.T) {
	const coming, going = "bbbbbbbbbbbbbbbbbbbb", "cccccccccccccccccccc"
	fake := newFakeSiteStore(testSiteRef, 1, nil)
	fake.statuses = map[string]store.ProjectStatus{coming: store.ProjectCreating, going: store.ProjectDeleting}
	handler := newTestSitesHandler(fake)

	rec := siteAnswers(t, handler, apiHostRequest(http.MethodGet, coming, "/rest/v1/"))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "is coming up") {
		t.Errorf("a creating project = %d %q, want 503 saying it is coming up", rec.Code, rec.Body.String())
	}
	for _, ref := range []string{going, "dddddddddddddddddddd"} {
		rec := siteAnswers(t, handler, apiHostRequest(http.MethodPost, ref, "/rest/v1/"))
		if rec.Code != http.StatusNotFound || rec.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s = %d with CORS %q, want the platform's 404", ref, rec.Code, rec.Header().Get("Access-Control-Allow-Origin"))
		}
	}
	// A host that only looks like one is not a project's API host.
	for _, host := range []string{"short." + testProjectDomain, "console." + testProjectDomain, testSiteRef + ".studio." + testProjectDomain} {
		req := httptest.NewRequest(http.MethodGet, "https://"+host+"/", nil)
		if rec := siteAnswers(t, handler, req); rec.Code != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", host, rec.Code)
		}
	}
}

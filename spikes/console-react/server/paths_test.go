package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestForwardableAllowsTheRoutesThePagesUse(t *testing.T) {
	allowed := []struct{ method, path string }{
		{"GET", "/v1/profile"},
		{"GET", "/v1/organizations"},
		{"GET", "/v1/projects"},
		{"GET", "/v1/projects/abcdefghijabcdefghij"},
		{"GET", "/v1/projects/abcdefghijabcdefghij/api-keys"},
		{"GET", "/v1/projects/abcdefghijabcdefghij/secrets"},
		{"POST", "/v1/projects/abcdefghijabcdefghij/secrets"},
		{"DELETE", "/v1/projects/abcdefghijabcdefghij/secrets"},
		{"GET", "/v1/projects/abcdefghijabcdefghij/config/auth"},
		{"PATCH", "/v1/projects/abcdefghijabcdefghij/config/auth"},
		{"POST", "/v1/projects/abcdefghijabcdefghij/database/query"},
		{"POST", "/platform/projects/abcdefghijabcdefghij/studio-ticket"},
		{"POST", "/platform/sign-in"},
		{"POST", "/platform/sign-out"},
		{"GET", "/platform/access-tokens"},
		{"POST", "/platform/access-tokens"},
		{"DELETE", "/platform/access-tokens/2f8b7b7e-0000-4000-8000-000000000000"},
	}
	for _, one := range allowed {
		if ok, reason := forwardable(one.method, one.path); !ok {
			t.Errorf("%s %s should be forwarded, refused: %s", one.method, one.path, reason)
		}
	}
}

func TestForwardableRefusesWhatThePagesDoNotNeed(t *testing.T) {
	refused := []struct{ method, path string }{
		// Outside the allow list entirely.
		{"GET", "/v1/organizations/personal/members"},
		{"GET", "/v1/projects/abcdefghijabcdefghij/functions"},
		{"GET", "/v1/projects/abcdefghijabcdefghij/storage/buckets"},
		{"GET", "/healthz"},
		{"GET", "/internal/functions-sync"},
		{"POST", "/v1/projects"},
		{"DELETE", "/v1/projects/abcdefghijabcdefghij"},
		{"GET", "/v1/projects/abcdefghijabcdefghij/database/migrations"},
		// A method the path does not take.
		{"DELETE", "/v1/projects/abcdefghijabcdefghij/config/auth"},
		{"POST", "/v1/profile"},
		{"GET", "/platform/sign-in"},
		{"PATCH", "/v1/projects/abcdefghijabcdefghij/database/query"},
		// A longer path never rides on a shorter pattern.
		{"GET", "/v1/projects/abcdefghijabcdefghij/api-keys/reveal"},
		{"GET", "/v1/profile/extra"},
		{"POST", "/platform/sign-in/extra"},
		// The three traversal shapes.
		{"GET", "/v1/projects/../v1/profile"},
		{"GET", "/v1/projects/abcdefghijabcdefghij/secrets/.."},
		{"GET", "/v1/projects/abcdefghijabcdefghij/./secrets"},
		{"GET", "/v1/projects/%2e%2e/secrets"},
		{"GET", "/v1/projects%2fabcdefghijabcdefghij/secrets"},
		{"GET", "/v1/projects/abcdefghijabcdefghij%5csecrets"},
		{"GET", "/v1//projects"},
		{"GET", "/v1/projects/abcdefghijabcdefghij/secrets%00"},
		{"GET", "v1/profile"},
	}
	for _, one := range refused {
		if ok, _ := forwardable(one.method, one.path); ok {
			t.Errorf("%s %s must not be forwarded", one.method, one.path)
		}
	}
}

func TestSuspiciousPathNamesTheReason(t *testing.T) {
	cases := map[string]string{
		"/v1/%2fprofile":  "the path carries a percent escape",
		"/v1/%00":         "the path carries a percent escape",
		"/v1/../profile":  "the path climbs out of itself",
		"/v1\\profile":    "the path carries a backslash",
		"/v1//profile":    "the path carries an empty segment",
		"/v1/pro\x01file": "the path carries a control character",
		"v1/profile":      "the path does not start at the root",
	}
	for path, want := range cases {
		if got := suspiciousPath(path); got != want {
			t.Errorf("suspiciousPath(%q) = %q, want %q", path, got, want)
		}
	}
	if got := suspiciousPath("/v1/projects/abcdefghijabcdefghij/secrets"); got != "" {
		t.Errorf("a plain path is suspicious: %q", got)
	}
}

func TestStudioRefReadsAProjectOutOfAHost(t *testing.T) {
	cfg := config{domain: "sibilla.localhost"}
	ref, ok := cfg.studioRef("abcdefghijabcdefghij.studio.sibilla.localhost:18443")
	if !ok || ref != "abcdefghijabcdefghij" {
		t.Fatalf("studioRef = %q, %v", ref, ok)
	}
	for _, host := range []string{
		"console.sibilla.localhost:18443",
		"abcdefghijabcdefghij.sibilla.localhost:18443",
		"notaref.studio.sibilla.localhost:18443",
		"ABCDEFGHIJABCDEFGHIJ.studio.sibilla.localhost:18443",
		"abcdefghijabcdefghij.studio.example.test:18443",
	} {
		if _, ok := cfg.studioRef(host); ok {
			t.Errorf("%s is not a Studio host of ours", host)
		}
	}
}

func TestDropFrameAncestorsKeepsTheRestOfThePolicy(t *testing.T) {
	got := dropFrameAncestors("frame-ancestors 'none'; default-src 'self'; script-src 'self'")
	want := "default-src 'self'; script-src 'self'"
	if got != want {
		t.Errorf("dropFrameAncestors = %q, want %q", got, want)
	}
	if got := dropFrameAncestors("frame-ancestors 'none'"); got != "" {
		t.Errorf("a policy with only frame-ancestors became %q", got)
	}
}

func TestRewriteStudioTicketPointsAtThisServer(t *testing.T) {
	cfg := config{domain: "sibilla.localhost", listen: "127.0.0.1:18090", tls: true}
	built := &app{cfg: cfg}
	body := []byte(`{"ticket":"abc","url":"https://abcdefghijabcdefghij.studio.sibilla.localhost:18443/_sibilla/enter?ticket=abc"}`)
	var answer struct {
		Ticket string `json:"ticket"`
		URL    string `json:"url"`
	}
	if err := json.Unmarshal(built.rewriteStudioTicket(body), &answer); err != nil {
		t.Fatalf("the rewritten answer is not JSON: %v", err)
	}
	want := "https://abcdefghijabcdefghij.studio.sibilla.localhost:18090/_sibilla/enter?ticket=abc"
	if answer.URL != want {
		t.Errorf("rewriteStudioTicket = %q, want %q", answer.URL, want)
	}
	if answer.Ticket != "abc" {
		t.Errorf("the ticket became %q", answer.Ticket)
	}
}

func TestStudioOriginCarriesThePort(t *testing.T) {
	cfg := config{domain: "sibilla.localhost", listen: "127.0.0.1:18090,[::1]:18090", tls: true}
	if got := cfg.studioOrigin(); got != "https://*.sibilla.localhost:18090" {
		t.Errorf("studioOrigin = %q, want the port in it", got)
	}
	if got := cfg.port(); got != "18090" {
		t.Errorf("port = %q", got)
	}
	plain := config{domain: "sibilla.localhost", listen: "[::1]:443", tls: true}
	if got := plain.studioOrigin(); got != "https://*.sibilla.localhost" {
		t.Errorf("a Studio origin on 443 = %q, it carries no port", got)
	}
}

// The bug this test holds shut: a check on URL.Path saw /v1/projects/<ref>/secrets
// for /v1/projects/<ref>%2fsecrets and let it through.
func TestAnEncodedSlashIsRefusedAsTheBrowserSentIt(t *testing.T) {
	const ref = "abcdefghijabcdefghij"
	request := httptest.NewRequest(http.MethodGet, "/api/v1/projects/"+ref+"%2fsecrets", nil)
	if request.URL.Path == request.URL.EscapedPath() {
		t.Fatal("this Go version did not decode %2f, the test proves nothing")
	}
	fake := newFakeAPI(t)
	built := newTestApp(t, fake)
	cookie, _ := signIn(t, built)
	request.AddCookie(cookie)
	recorder := httptest.NewRecorder()
	built.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("an encoded slash answered %d, want 403", recorder.Code)
	}
	for _, one := range fake.requests {
		if strings.Contains(one.path, "/secrets") && one.path != "/v1/projects/"+ref+"/secrets" {
			t.Fatalf("a decoded path reached the API: %s", one.path)
		}
	}
}

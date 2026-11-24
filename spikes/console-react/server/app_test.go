package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// fakeAPI is the platform API the stand-in talks to: it records what it was
// sent and answers what a test needs.
type fakeAPI struct {
	server *httptest.Server
	// requests is every request the stand-in forwarded, in order.
	requests []recorded
	// answer is what the next request gets, when a test sets it.
	answer func(w http.ResponseWriter, r *http.Request)
}

type recorded struct {
	method  string
	path    string
	query   string
	token   string
	cookie  []string
	body    string
	csrf    string
	host    string
	headers http.Header
}

func newFakeAPI(t *testing.T) *fakeAPI {
	t.Helper()
	fake := &fakeAPI{}
	fake.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		fake.requests = append(fake.requests, recorded{
			method:  r.Method,
			path:    r.URL.Path,
			query:   r.URL.RawQuery,
			token:   strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "),
			cookie:  r.Header.Values("Cookie"),
			body:    string(body),
			csrf:    r.Header.Get("X-Sibilla-CSRF"),
			host:    r.Host,
			headers: r.Header.Clone(),
		})
		if fake.answer != nil {
			fake.answer(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Set-Cookie", "api_cookie=leak; Path=/")
		switch {
		case r.URL.Path == "/platform/sign-in":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"access_token":"sbp_test_token","token_name":"console","user":{"id":"u1","email":"admin@example.test"}}`))
		case r.URL.Path == "/platform/sign-out":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		case r.URL.Path == "/v1/projects":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`[{"ref":"abcdefghijabcdefghij","name":"spike","status":"ACTIVE_HEALTHY"}]`))
		case r.URL.Path == "/v1/projects/abcdefghijabcdefghij/secrets":
			if r.Method == http.MethodPost {
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`[]`))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`[{"name":"FOO","value":"hash"}]`))
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(fake.server.Close)
	return fake
}

// newTestApp builds the stand-in against the fake API. Its certificate is the
// httptest one, which the client trusts through the server's own pool.
func newTestApp(t *testing.T, fake *fakeAPI) *app {
	t.Helper()
	apiURL, err := url.Parse(fake.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config{apiURL: apiURL, domain: "sibilla.localhost", consoleHost: "console.sibilla.localhost", listen: "127.0.0.1:18443"}
	static, err := newStaticHandler(webFiles)
	if err != nil {
		t.Fatal(err)
	}
	built, err := newApp(cfg, static)
	if err != nil {
		t.Fatal(err)
	}
	built.client = fake.server.Client()
	transport := fake.server.Client().Transport
	built.studio = built.newStudioProxy(transport)
	return built
}

// signIn drives the sign-in route and answers the session cookie and the
// forgery token it produced.
func signIn(t *testing.T, built *app) (*http.Cookie, string) {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/platform/sign-in", strings.NewReader(`{"email":"admin@example.test","password":"x"}`))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	built.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("sign-in answered %d: %s", recorder.Code, recorder.Body.String())
	}
	cookies := recorder.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("sign-in set no cookie")
	}
	var answer struct {
		CSRF string `json:"csrf"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil {
		t.Fatalf("read the sign-in answer: %v", err)
	}
	if answer.CSRF == "" {
		t.Fatal("the sign-in answer carries no forgery token")
	}
	return cookies[0], answer.CSRF
}

func TestSignInSetsAHostOnlyHttpOnlySecureLaxCookie(t *testing.T) {
	fake := newFakeAPI(t)
	built := newTestApp(t, fake)
	cookie, _ := signIn(t, built)

	if !cookie.HttpOnly {
		t.Error("the session cookie is not HttpOnly")
	}
	if !cookie.Secure {
		t.Error("the session cookie is not Secure")
	}
	if cookie.SameSite != http.SameSiteLaxMode {
		t.Errorf("the session cookie is SameSite %v, want Lax", cookie.SameSite)
	}
	if cookie.Domain != "" {
		t.Errorf("the session cookie is scoped to the domain %q, it must be host-only", cookie.Domain)
	}
	if cookie.Path != "/" {
		t.Errorf("the session cookie has the path %q", cookie.Path)
	}
	if cookie.Value == "" {
		t.Error("the session cookie carries no value")
	}
	// The API's own cookie never reaches the browser.
	if strings.Contains(cookie.Value, "leak") {
		t.Error("the session cookie carries something of the API's answer")
	}
}

func TestSignInKeepsTheTokenOnTheServerAndSendsNoCookieToTheAPI(t *testing.T) {
	fake := newFakeAPI(t)
	built := newTestApp(t, fake)
	cookie, _ := signIn(t, built)

	request := httptest.NewRequest(http.MethodGet, "/api/v1/projects", nil)
	request.AddCookie(cookie)
	recorder := httptest.NewRecorder()
	built.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("the projects route answered %d: %s", recorder.Code, recorder.Body.String())
	}
	if strings.Contains(recorder.Body.String(), "sbp_test_token") {
		t.Error("the access token reached the browser in a body")
	}
	for name, values := range recorder.Header() {
		for _, value := range values {
			if strings.Contains(value, "sbp_test_token") {
				t.Errorf("the access token reached the browser in the header %s", name)
			}
			if strings.Contains(value, "api_cookie") {
				t.Errorf("the API's own cookie reached the browser in the header %s", name)
			}
		}
	}

	last := fake.requests[len(fake.requests)-1]
	if last.token != "sbp_test_token" {
		t.Errorf("the API got the token %q", last.token)
	}
	if len(last.cookie) != 0 {
		t.Errorf("the API got the cookies %v, it must get none", last.cookie)
	}
}

func TestAWriteWithoutTheForgeryTokenIsRefused(t *testing.T) {
	fake := newFakeAPI(t)
	built := newTestApp(t, fake)
	cookie, csrf := signIn(t, built)
	before := len(fake.requests)

	cases := []struct {
		name   string
		header string
	}{
		{"no header", ""},
		{"an empty header", " "},
		{"another session's token", "not-the-token"},
	}
	for _, one := range cases {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/projects/abcdefghijabcdefghij/secrets", strings.NewReader(`[{"name":"FOO","value":"bar"}]`))
		request.Header.Set("Content-Type", "application/json")
		request.AddCookie(cookie)
		if one.header != "" {
			request.Header.Set(csrfHeader, one.header)
		}
		recorder := httptest.NewRecorder()
		built.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusForbidden {
			t.Errorf("%s: answered %d, want 403", one.name, recorder.Code)
		}
	}
	if len(fake.requests) != before {
		t.Errorf("%d requests reached the API, none should have", len(fake.requests)-before)
	}

	// The right token goes through, and the token is not handed to the API as a
	// header of its own.
	request := httptest.NewRequest(http.MethodPost, "/api/v1/projects/abcdefghijabcdefghij/secrets", strings.NewReader(`[{"name":"FOO","value":"bar"}]`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set(csrfHeader, csrf)
	request.AddCookie(cookie)
	recorder := httptest.NewRecorder()
	built.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("the signed write answered %d: %s", recorder.Code, recorder.Body.String())
	}
	last := fake.requests[len(fake.requests)-1]
	if last.body != `[{"name":"FOO","value":"bar"}]` {
		t.Errorf("the API got the body %q", last.body)
	}
	if last.csrf != "" {
		t.Error("the forgery token reached the API")
	}
}

func TestAPathOutsideTheAllowListIsRefused(t *testing.T) {
	fake := newFakeAPI(t)
	built := newTestApp(t, fake)
	cookie, csrf := signIn(t, built)
	before := len(fake.requests)

	for _, path := range []string{
		"/api/v1/projects/abcdefghijabcdefghij/functions",
		"/api/healthz",
		"/api/v1/projects/../profile",
		"/api/v1/projects/abcdefghijabcdefghij/secrets%2f..",
	} {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.AddCookie(cookie)
		request.Header.Set(csrfHeader, csrf)
		recorder := httptest.NewRecorder()
		built.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusForbidden {
			t.Errorf("%s answered %d, want 403", path, recorder.Code)
		}
	}
	if len(fake.requests) != before {
		t.Errorf("%d requests reached the API, none should have", len(fake.requests)-before)
	}
}

func TestNoSessionIsUnauthorized(t *testing.T) {
	fake := newFakeAPI(t)
	built := newTestApp(t, fake)
	request := httptest.NewRequest(http.MethodGet, "/api/v1/projects", nil)
	recorder := httptest.NewRecorder()
	built.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("answered %d, want 401", recorder.Code)
	}
	if len(fake.requests) != 0 {
		t.Error("a request with no session reached the API")
	}
}

func TestATokenTheAPIRefusesEndsTheSession(t *testing.T) {
	fake := newFakeAPI(t)
	built := newTestApp(t, fake)
	cookie, _ := signIn(t, built)
	fake.answer = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"unauthorized"}`))
	}

	request := httptest.NewRequest(http.MethodGet, "/api/v1/projects", nil)
	request.AddCookie(cookie)
	recorder := httptest.NewRecorder()
	built.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("answered %d, want 401", recorder.Code)
	}
	cleared := false
	for _, one := range recorder.Result().Cookies() {
		if one.Name == sessionCookie && one.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Error("the session cookie was not cleared")
	}

	// The session is gone: the next request has no session at all.
	fake.answer = nil
	request = httptest.NewRequest(http.MethodGet, "/api/v1/projects", nil)
	request.AddCookie(cookie)
	recorder = httptest.NewRecorder()
	built.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("a dropped session answered %d, want 401", recorder.Code)
	}
}

func TestTheShellCarriesTheFramingHeadersAndTheStudioFrameSource(t *testing.T) {
	fake := newFakeAPI(t)
	built := newTestApp(t, fake)
	request := httptest.NewRequest(http.MethodGet, "/projects/abcdefghijabcdefghij/database", nil)
	recorder := httptest.NewRecorder()
	built.ServeHTTP(recorder, request)

	if got := recorder.Header().Get("X-Frame-Options"); got != "SAMEORIGIN" {
		t.Errorf("X-Frame-Options is %q", got)
	}
	policy := recorder.Header().Get("Content-Security-Policy")
	if !strings.Contains(policy, "frame-ancestors 'self'") {
		t.Errorf("the policy does not keep the console out of another origin: %q", policy)
	}
	if !strings.Contains(policy, "frame-src 'self' http://*.sibilla.localhost:18443") {
		t.Errorf("the policy does not name the Studio hosts in frame-src: %q", policy)
	}
	if strings.Contains(policy, "unsafe-eval") || strings.Contains(policy, "unsafe-inline' 'self'") {
		t.Errorf("the policy allows more than it has to: %q", policy)
	}
}

func TestTheStudioProxyDropsTheFramingHeadersAndTheConsoleCookie(t *testing.T) {
	fake := newFakeAPI(t)
	built := newTestApp(t, fake)
	cookie, _ := signIn(t, built)
	fake.answer = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'; default-src 'self'")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("<html>studio</html>"))
	}

	request := httptest.NewRequest(http.MethodGet, "/project/default", nil)
	request.Host = "abcdefghijabcdefghij.studio.sibilla.localhost:18090"
	request.AddCookie(cookie)
	request.AddCookie(&http.Cookie{Name: studioCookie, Value: "studio-session"})
	recorder := httptest.NewRecorder()
	built.ServeHTTP(recorder, request)

	if got := recorder.Header().Get("X-Frame-Options"); got != "" {
		t.Errorf("the Studio answer still carries X-Frame-Options: %q", got)
	}
	if got := recorder.Header().Get("Content-Security-Policy"); strings.Contains(got, "frame-ancestors") {
		t.Errorf("the Studio answer still carries frame-ancestors: %q", got)
	}
	if got := recorder.Header().Get("Content-Security-Policy"); !strings.Contains(got, "default-src 'self'") {
		t.Errorf("the rest of the Studio policy was dropped: %q", got)
	}
	last := fake.requests[len(fake.requests)-1]
	if last.path != "/project/default" {
		t.Errorf("the Studio proxy forwarded %s", last.path)
	}
	if last.host != "abcdefghijabcdefghij.studio.sibilla.localhost:18090" {
		t.Errorf("the Studio proxy forwarded the Host %q", last.host)
	}
	joined := strings.Join(last.cookie, "; ")
	if strings.Contains(joined, sessionCookie) {
		t.Error("the console's session cookie reached the Studio proxy")
	}
	if !strings.Contains(joined, studioCookie+"=studio-session") {
		t.Errorf("the Studio cookie did not reach the API: %q", joined)
	}
}

func TestSignOutDropsTheSessionAndRevokesTheToken(t *testing.T) {
	fake := newFakeAPI(t)
	built := newTestApp(t, fake)
	cookie, csrf := signIn(t, built)

	request := httptest.NewRequest(http.MethodPost, "/_console/sign-out", nil)
	request.AddCookie(cookie)
	request.Header.Set(csrfHeader, csrf)
	recorder := httptest.NewRecorder()
	built.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusNoContent {
		t.Fatalf("sign-out answered %d: %s", recorder.Code, recorder.Body.String())
	}
	last := fake.requests[len(fake.requests)-1]
	if last.path != "/platform/sign-out" || last.method != http.MethodPost {
		t.Errorf("sign-out sent %s %s", last.method, last.path)
	}
	if last.token != "sbp_test_token" {
		t.Errorf("sign-out sent the token %q", last.token)
	}

	request = httptest.NewRequest(http.MethodGet, "/_console/session", nil)
	request.AddCookie(cookie)
	recorder = httptest.NewRecorder()
	built.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusUnauthorized {
		t.Errorf("the session survived sign-out: %d", recorder.Code)
	}
}

func TestTheSessionRouteNeverAnswersTheToken(t *testing.T) {
	fake := newFakeAPI(t)
	built := newTestApp(t, fake)
	cookie, csrf := signIn(t, built)
	request := httptest.NewRequest(http.MethodGet, "/_console/session", nil)
	request.AddCookie(cookie)
	recorder := httptest.NewRecorder()
	built.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("answered %d", recorder.Code)
	}
	if strings.Contains(recorder.Body.String(), "sbp_test_token") {
		t.Error("the session route answered the access token")
	}
	if !strings.Contains(recorder.Body.String(), csrf) {
		t.Error("the session route did not answer the forgery token")
	}
}

func TestStripSecretKeysKeepsThePublishableOne(t *testing.T) {
	body := []byte(`[{"type":"legacy","api_key":"anon-jwt"},{"type":"publishable","api_key":"sb_publishable_x"},{"type":"secret","api_key":"sb_secret_y"}]`)
	var keys []map[string]any
	if err := json.Unmarshal(stripSecretKeys(body), &keys); err != nil {
		t.Fatalf("the stripped answer is not JSON: %v", err)
	}
	if len(keys) != 2 {
		t.Fatalf("the answer holds %d keys, want 2", len(keys))
	}
	for _, key := range keys {
		if key["type"] == "secret" {
			t.Fatal("the secret key is still in the answer")
		}
	}
	if !strings.Contains(string(stripSecretKeys(body)), "sb_publishable_x") {
		t.Error("the publishable key was dropped")
	}
}

func TestTheStudioProxyRefusesAPathThatClimbsOut(t *testing.T) {
	fake := newFakeAPI(t)
	built := newTestApp(t, fake)
	before := len(fake.requests)
	for _, path := range []string{"/../api/v1/profile", "/%2e%2e/etc/passwd", "//etc/passwd"} {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Host = "abcdefghijabcdefghij.studio.sibilla.localhost:18090"
		recorder := httptest.NewRecorder()
		built.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusForbidden {
			t.Errorf("%s answered %d, want 403", path, recorder.Code)
		}
	}
	if len(fake.requests) != before {
		t.Errorf("%d requests reached the API, none should have", len(fake.requests)-before)
	}
}

func TestNoSetCookieOfTheAPIRedachesTheBrowser(t *testing.T) {
	fake := newFakeAPI(t)
	built := newTestApp(t, fake)
	cookie, _ := signIn(t, built)

	// The fake API sends Set-Cookie on every answer; the console's own proxy must
	// drop it, or the API could plant a cookie on the console's origin.
	for _, target := range []struct {
		method, path, host string
	}{
		{http.MethodGet, "/api/v1/projects", ""},
		{http.MethodGet, "/project/default", "abcdefghijabcdefghij.studio.sibilla.localhost:18090"},
	} {
		request := httptest.NewRequest(target.method, target.path, nil)
		if target.host != "" {
			request.Host = target.host
		}
		request.AddCookie(cookie)
		recorder := httptest.NewRecorder()
		built.ServeHTTP(recorder, request)
		for _, set := range recorder.Header().Values("Set-Cookie") {
			if strings.Contains(set, "api_cookie") {
				t.Errorf("%s %s forwarded the API's cookie: %q", target.method, target.path, set)
			}
		}
	}
}

func TestTheStudioSessionCookieStillCrossesTheProxy(t *testing.T) {
	fake := newFakeAPI(t)
	built := newTestApp(t, fake)
	fake.answer = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Set-Cookie", "sibilla_studio=abc; Path=/; HttpOnly; Secure; SameSite=Lax")
		w.Header().Add("Set-Cookie", "something_else=x; Path=/")
		w.WriteHeader(http.StatusOK)
	}
	request := httptest.NewRequest(http.MethodGet, "/project/default", nil)
	request.Host = "abcdefghijabcdefghij.studio.sibilla.localhost:18090"
	recorder := httptest.NewRecorder()
	built.ServeHTTP(recorder, request)
	cookies := recorder.Header().Values("Set-Cookie")
	if len(cookies) != 1 || !strings.HasPrefix(cookies[0], "sibilla_studio=") {
		t.Fatalf("the Studio proxy answered Set-Cookie %v, want only the Studio session", cookies)
	}
}

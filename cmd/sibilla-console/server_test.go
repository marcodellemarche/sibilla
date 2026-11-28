package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// The application's session routes: signing in, the session's answer, signing
// out, and the refusals that keep another site from doing any of the three.

func TestSessionRoutes(t *testing.T) {
	fake := newFakeAPI(t, "console@example.com", "a good password")
	handler, sessions, _ := consoleFor(t, fake)

	t.Run("the session route answers no session with a 401", func(t *testing.T) {
		rec := newBrowser(t, handler).get("/_console/session")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "no session") {
			t.Fatalf("the refusal does not say what is missing:\n%s", rec.Body.String())
		}
	})

	t.Run("signing in answers who is signed in and the forgery token", func(t *testing.T) {
		b := newBrowser(t, handler)
		rec := b.signIn("console@example.com", "a good password")
		if rec.Code != http.StatusOK {
			t.Fatalf("sign-in = %d: %s", rec.Code, rec.Body.String())
		}
		var answer sessionAnswer
		if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
			t.Fatalf("the answer is not JSON: %v", err)
		}
		if answer.Email != "console@example.com" {
			t.Fatalf("the answer names %q", answer.Email)
		}
		if answer.CSRF == "" {
			t.Fatalf("the answer carries no forgery token")
		}
		if answer.Platform != "https://sibilla.localhost:18443" {
			t.Fatalf("the answer names the platform %q", answer.Platform)
		}
		if b.jar[sessionCookie] == "" {
			t.Fatalf("no session cookie was set")
		}
		// The token never reaches the browser: not in the body, not in a cookie.
		if strings.Contains(rec.Body.String(), "sbp_") {
			t.Fatalf("the answer holds an access token:\n%s", rec.Body.String())
		}
		for _, cookie := range rec.Result().Cookies() {
			if strings.Contains(cookie.Value, "sbp_") {
				t.Fatalf("the cookie %s holds an access token", cookie.Name)
			}
		}
	})

	t.Run("a wrong password is the API's message and sets no session", func(t *testing.T) {
		b := newBrowser(t, handler)
		rec := b.signIn("console@example.com", "the wrong one")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "the email or the password is not correct") {
			t.Fatalf("the refusal is not the API's own:\n%s", rec.Body.String())
		}
		if b.jar[sessionCookie] != "" {
			t.Fatalf("a refused sign-in set a session cookie")
		}
	})

	t.Run("the session cookie is host-only, HttpOnly and SameSite Lax", func(t *testing.T) {
		b := newBrowser(t, handler)
		rec := b.signIn("console@example.com", "a good password")
		var found bool
		for _, cookie := range rec.Result().Cookies() {
			if cookie.Name != sessionCookie {
				continue
			}
			found = true
			if !cookie.HttpOnly {
				t.Errorf("the session cookie is not HttpOnly")
			}
			if cookie.SameSite != http.SameSiteLaxMode {
				t.Errorf("the session cookie's SameSite is %v, want Lax", cookie.SameSite)
			}
			if cookie.Domain != "" {
				t.Errorf("the session cookie has a domain %q, want host-only", cookie.Domain)
			}
			if cookie.Secure {
				t.Errorf("the session cookie is Secure over plain HTTP")
			}
		}
		if !found {
			t.Fatalf("no session cookie in the answer")
		}
	})

	t.Run("a sign-in from another origin is refused and makes no token", func(t *testing.T) {
		b := newBrowser(t, handler)
		b.origin = "https://evil.example"
		fake.mu.Lock()
		before := len(fake.tokens)
		fake.mu.Unlock()
		rec := b.json(http.MethodPost, "/_console/sign-in", map[string]string{"email": "console@example.com", "password": "a good password"})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
		}
		if b.jar[sessionCookie] != "" {
			t.Fatalf("a refused sign-in set a session")
		}
		fake.mu.Lock()
		issued := len(fake.tokens) - before
		fake.mu.Unlock()
		if issued != 0 {
			t.Fatalf("a refused sign-in made %d tokens", issued)
		}
	})

	t.Run("a sign-in with no origin at all is refused", func(t *testing.T) {
		b := newBrowser(t, handler)
		rec := b.call(http.MethodPost, "/_console/sign-in",
			`{"email":"console@example.com","password":"a good password"}`,
			map[string]string{"Content-Type": "application/json"})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})

	t.Run("a sign-in that is not JSON is refused", func(t *testing.T) {
		b := newBrowser(t, handler)
		rec := b.call(http.MethodPost, "/_console/sign-in", "email=a&password=b", map[string]string{
			"Content-Type": "application/x-www-form-urlencoded",
			"Origin":       testOrigin,
		})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("a sign-in with no email or no password is refused", func(t *testing.T) {
		for _, body := range []string{`{"email":"","password":"x"}`, `{"email":"a@b.c","password":""}`, `{}`, `not json`} {
			b := newBrowser(t, handler)
			rec := b.call(http.MethodPost, "/_console/sign-in", body, map[string]string{
				"Content-Type": "application/json",
				"Origin":       testOrigin,
			})
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("%s answered %d, want 400", body, rec.Code)
			}
		}
	})

	t.Run("the session route answers the person and the token once signed in", func(t *testing.T) {
		b := newBrowser(t, handler).signedIn("console@example.com", "a good password")
		rec := b.get("/_console/session")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		var answer sessionAnswer
		if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
			t.Fatalf("the answer is not JSON: %v", err)
		}
		if answer.CSRF != b.csrf {
			t.Fatalf("the session answers a different forgery token than the one it was given")
		}
	})

	t.Run("signing out revokes the token, forgets the session and clears the cookie", func(t *testing.T) {
		b := newBrowser(t, handler).signedIn("console@example.com", "a good password")
		before := len(sessions.sessions)
		rec := b.json(http.MethodPost, "/_console/sign-out", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("sign-out = %d: %s", rec.Code, rec.Body.String())
		}
		fake.mu.Lock()
		var revoked bool
		for _, token := range fake.tokens {
			if token.revoked {
				revoked = true
			}
		}
		fake.mu.Unlock()
		if !revoked {
			t.Fatalf("signing out revoked no token")
		}
		if len(sessions.sessions) != before-1 {
			t.Fatalf("the session is still in memory after signing out")
		}
		if b.jar[sessionCookie] != "" {
			t.Fatalf("the session cookie survives signing out")
		}
		if after := b.get("/_console/session"); after.Code != http.StatusUnauthorized {
			t.Fatalf("the session route answered %d after signing out", after.Code)
		}
	})

	t.Run("a sign-out without the forgery token is refused", func(t *testing.T) {
		b := newBrowser(t, handler).signedIn("console@example.com", "a good password")
		rec := b.call(http.MethodPost, "/_console/sign-out", "", map[string]string{"Origin": testOrigin})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
		if b.jar[sessionCookie] == "" {
			t.Fatalf("a refused sign-out cleared the session")
		}
	})

	t.Run("a sign-out from another origin is refused", func(t *testing.T) {
		b := newBrowser(t, handler).signedIn("console@example.com", "a good password")
		b.origin = "https://evil.example"
		rec := b.json(http.MethodPost, "/_console/sign-out", nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
}

func TestExpiredSession(t *testing.T) {
	fake := newFakeAPI(t, "console@example.com", "a good password")
	handler, sessions, _ := consoleFor(t, fake)
	b := newBrowser(t, handler).signedIn("console@example.com", "a good password")

	// Move the clock past the session's expiry.
	sessions.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	if rec := b.get("/_console/session"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("an expired session answered %d, want 401", rec.Code)
	}
	if rec := b.get("/access-tokens"); rec.Code != http.StatusOK {
		t.Fatalf("an expired session on the application's page answered %d, want the entry point", rec.Code)
	}
	// The Studio hand-off is the one route of the server that needs a session, so
	// an expired one lands on the sign-in form with the page it was going to.
	rec := b.get("/projects/" + strings.Repeat("a", 20) + "/studio")
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/sign-in") {
		t.Fatalf("an expired session on the Studio route answered %d %q", rec.Code, rec.Header().Get("Location"))
	}
}

// The pages the application replaced: their addresses still work, as a redirect.
func TestReplacedPages(t *testing.T) {
	fake := newFakeAPI(t, "console@example.com", "a good password")
	handler, _, _ := consoleFor(t, fake)
	b := newBrowser(t, handler)

	for _, path := range []string{"/organizations", "/organizations/personal/projects"} {
		rec := b.get(path)
		// 303 and not 301: a browser keeps a permanent redirect forever.
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("GET %s = %d, want a 303", path, rec.Code)
		}
		if got := rec.Header().Get("Location"); got != "/projects" {
			t.Fatalf("GET %s redirected to %q, want /projects", path, got)
		}
	}

	t.Run("every page of the application answers its entry point", func(t *testing.T) {
		ref := strings.Repeat("a", 20)
		for _, path := range []string{"/", "/sign-in", "/projects", "/projects/" + ref, "/projects/" + ref + "/site", "/projects/" + ref + "/settings", "/projects/" + ref + "/mail", "/projects/" + ref + "/functions", "/access-tokens"} {
			rec := b.get(path)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s = %d: %s", path, rec.Code, rec.Body.String())
			}
			if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
				t.Fatalf("GET %s has Content-Type %q", path, got)
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Fatalf("GET %s has Cache-Control %q, want no-store", path, got)
			}
			if !strings.Contains(rec.Body.String(), `<div id="root">`) {
				t.Fatalf("GET %s does not answer the application:\n%s", path, rec.Body.String())
			}
		}
	})

	t.Run("a path that is not a page of the application is a page of its own", func(t *testing.T) {
		for _, path := range []string{
			"/nowhere",
			"/projects/" + strings.Repeat("a", 20) + "/anything-else",
			"/projects/" + strings.Repeat("a", 20) + "/site/deeper",
			"/a/b/c",
		} {
			rec := b.get(path)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("GET %s = %d, want 404", path, rec.Code)
			}
			if !strings.Contains(rec.Body.String(), "This page does not exist") {
				t.Fatalf("GET %s does not say the page is not there:\n%s", path, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), `<div id="root">`) {
				t.Fatalf("GET %s answered the application", path)
			}
			if !strings.Contains(rec.Body.String(), `<a href="/projects">`) {
				t.Fatalf("GET %s has no way back to the projects:\n%s", path, rec.Body.String())
			}
		}
	})

	t.Run("no API, session, static or asset path falls back to the application", func(t *testing.T) {
		for _, path := range []string{
			"/api/v1/nothing",
			"/api/",
			"/_console/nothing",
			"/static/nothing.css",
			"/assets/nothing.js",
		} {
			rec := b.get(path)
			if rec.Code == http.StatusOK && strings.Contains(rec.Body.String(), `<div id="root">`) {
				t.Fatalf("GET %s fell back to the application", path)
			}
		}
	})
}

// The Studio hand-off, with the section the menu asked for.
func TestStudioHandOff(t *testing.T) {
	fake := newFakeAPI(t, "console@example.com", "a good password")
	handler, _, _ := consoleFor(t, fake)
	b := newBrowser(t, handler).signedIn("console@example.com", "a good password")
	ref := b.createProject("studio project")

	t.Run("the Studio route redirects to the project's own Studio host", func(t *testing.T) {
		answer := b.get("/projects/" + ref + "/studio")
		if answer.Code != http.StatusSeeOther {
			t.Fatalf("the Studio route answered %d: %s", answer.Code, answer.Body.String())
		}
		want := "https://" + ref + ".studio.sibilla.localhost:18443/_sibilla/enter?ticket=ticket-for-" + ref
		if got := answer.Header().Get("Location"); got != want {
			t.Fatalf("the Studio route redirected to %q, want %q", got, want)
		}
	})

	t.Run("an address on another host is a 502, never a redirect", func(t *testing.T) {
		fake.mu.Lock()
		fake.ticketURL = "https://evil.example/_sibilla/enter?ticket=ticket-for-" + ref
		fake.mu.Unlock()
		defer func() {
			fake.mu.Lock()
			fake.ticketURL = ""
			fake.mu.Unlock()
		}()
		answer := b.get("/projects/" + ref + "/studio")
		if answer.Code != http.StatusBadGateway || answer.Header().Get("Location") != "" {
			t.Fatalf("another host answered %d to %q, want 502 and no redirect", answer.Code, answer.Header().Get("Location"))
		}
	})

	t.Run("every section opens its own Studio page", func(t *testing.T) {
		for _, known := range studioSections {
			answer := b.get("/projects/" + ref + "/studio?section=" + known.name)
			if answer.Code != http.StatusSeeOther {
				t.Fatalf("section %s answered %d: %s", known.name, answer.Code, answer.Body.String())
			}
			if got := fake.lastStudioPath(); got != known.studio {
				t.Fatalf("section %s asked Studio for %q, want %q", known.name, got, known.studio)
			}
		}
	})

	t.Run("a section that is not one of them is refused before the API is called", func(t *testing.T) {
		before := fake.studioTickets()
		for _, section := range []string{"settings", "DATABASE", "/project/default/editor"} {
			answer := b.get("/projects/" + ref + "/studio?section=" + url.QueryEscape(section))
			if answer.Code != http.StatusBadRequest {
				t.Fatalf("section %q answered %d, want 400", section, answer.Code)
			}
			if !strings.Contains(answer.Body.String(), "database, sql, policies, users, storage, functions and realtime") {
				t.Fatalf("the refusal does not list the sections:\n%s", answer.Body.String())
			}
		}
		// No section at all is Studio's own home page, which is not a refusal.
		if answer := b.get("/projects/" + ref + "/studio?section="); answer.Code != http.StatusSeeOther {
			t.Fatalf("no section answered %d", answer.Code)
		}
		if after := fake.studioTickets(); after != before+1 {
			t.Fatalf("%d tickets were asked for and one was expected", after-before)
		}
	})

	t.Run("the Studio route needs a session", func(t *testing.T) {
		stranger := newBrowser(t, handler)
		answer := stranger.get("/projects/" + ref + "/studio")
		if answer.Code != http.StatusSeeOther || !strings.HasPrefix(answer.Header().Get("Location"), "/sign-in") {
			t.Fatalf("a request with no session answered %d %q", answer.Code, answer.Header().Get("Location"))
		}
	})

	t.Run("a hand-off the API refuses is a page that says what happened", func(t *testing.T) {
		for _, failure := range []struct {
			status int
			want   int
		}{
			{http.StatusConflict, http.StatusConflict},
			{http.StatusNotFound, http.StatusNotFound},
			{http.StatusBadGateway, http.StatusBadGateway},
			{http.StatusInternalServerError, http.StatusBadGateway},
		} {
			fake.mu.Lock()
			fake.failNext["POST /platform/projects/"+ref+"/studio-ticket"] = fakeFailure{
				status: failure.status, message: "project " + ref + " is COMING_UP, its Studio is not ready",
			}
			fake.mu.Unlock()
			answer := b.get("/projects/" + ref + "/studio")
			if answer.Code != failure.want {
				t.Fatalf("a %d hand-off answered %d, want %d", failure.status, answer.Code, failure.want)
			}
			body := answer.Body.String()
			if !strings.Contains(body, "The Studio did not open") {
				t.Fatalf("a %d hand-off does not say what happened:\n%s", failure.status, body)
			}
			if failure.status != http.StatusInternalServerError && !strings.Contains(body, "its Studio is not ready") {
				t.Fatalf("a %d hand-off does not show the API's message:\n%s", failure.status, body)
			}
			if !strings.Contains(body, `<a href="/projects/`+ref+`">`) {
				t.Fatalf("a %d hand-off has no way back to the project:\n%s", failure.status, body)
			}
		}
	})

	t.Run("a hand-off whose token the API refuses ends the session", func(t *testing.T) {
		fake.mu.Lock()
		fake.failNext["POST /platform/projects/"+ref+"/studio-ticket"] = fakeFailure{
			status: http.StatusUnauthorized, message: "the access token is not valid",
		}
		fake.mu.Unlock()
		answer := b.get("/projects/" + ref + "/studio")
		if answer.Code != http.StatusSeeOther || !strings.HasPrefix(answer.Header().Get("Location"), "/sign-in") {
			t.Fatalf("a refused token answered %d %q, want the sign-in page", answer.Code, answer.Header().Get("Location"))
		}
		if b.jar[sessionCookie] != "" {
			t.Fatalf("the session survives a token the API refuses")
		}
	})
}

func TestNoSecretsInTheConsoleLog(t *testing.T) {
	fake := newFakeAPI(t, "console@example.com", "a very secret password")
	handler, _, logs := consoleFor(t, fake)
	b := newBrowser(t, handler).signedIn("console@example.com", "a very secret password")
	b.get("/access-tokens")
	b.json(http.MethodPost, "/api/v1/projects", map[string]string{"name": "logged", "organization_slug": "personal"})
	// The one answer a token's plaintext is ever in: it must not reach a log line.
	created := b.json(http.MethodPost, "/api/platform/access-tokens", map[string]string{"name": "logged-token"})
	if created.Code != http.StatusCreated {
		t.Fatalf("creating a token answered %d: %s", created.Code, created.Body.String())
	}
	var answer struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &answer); err != nil {
		t.Fatalf("the created token is not JSON: %v", err)
	}
	if answer.AccessToken == "" {
		t.Fatalf("the create answer carries no plaintext")
	}

	for _, secret := range []string{"a very secret password", "sbp_console", answer.AccessToken, b.jar[sessionCookie], b.csrf} {
		if secret == "" {
			continue
		}
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("%q reached the console's log:\n%s", secret, logs.String())
		}
	}
	if logs.String() == "" {
		t.Fatalf("the console logged nothing at all")
	}
}

func TestTheTokenAnswerIsNoStore(t *testing.T) {
	fake := newFakeAPI(t, "console@example.com", "a good password")
	handler, _, _ := consoleFor(t, fake)
	b := newBrowser(t, handler).signedIn("console@example.com", "a good password")

	// The plaintext exists once, in one answer of the proxy, and that answer is
	// never kept by anything between the console and the browser.
	rec := b.json(http.MethodPost, "/api/platform/access-tokens", map[string]string{"name": "laptop"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("creating a token answered %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("the answer that carries a plaintext has Cache-Control %q", got)
	}
	if !strings.Contains(rec.Body.String(), "sbp_laptop") {
		t.Fatalf("the answer carries no plaintext:\n%s", rec.Body.String())
	}
	// And no other answer of the proxy does.
	for _, path := range []string{"/api/platform/access-tokens", "/api/v1/projects"} {
		if body := b.json(http.MethodGet, path, nil).Body.String(); strings.Contains(body, "sbp_laptop") {
			t.Fatalf("GET %s carries a plaintext:\n%s", path, body)
		}
	}
}

// The address a section's frame loads: a ticket of its own for every frame, and
// the refusals that keep another site from asking for one.
func TestStudioSectionAddress(t *testing.T) {
	fake := newFakeAPI(t, "console@example.com", "a good password")
	handler, _, _ := consoleFor(t, fake)
	b := newBrowser(t, handler).signedIn("console@example.com", "a good password")
	ref := b.createProject("studio section")

	// The address is a body of its own, so the helper below is the application's
	// call: JSON, the console's origin and the session's forgery token.
	address := func(t *testing.T, one *browser, section string) *httptest.ResponseRecorder {
		t.Helper()
		return one.json(http.MethodPost, "/_console/projects/"+ref+"/studio", map[string]string{"section": section})
	}

	t.Run("every section answers the address of its own page", func(t *testing.T) {
		for _, known := range studioSections {
			answer := address(t, b, known.name)
			if answer.Code != http.StatusOK {
				t.Fatalf("section %s answered %d: %s", known.name, answer.Code, answer.Body.String())
			}
			var got struct {
				URL string `json:"url"`
			}
			if err := json.Unmarshal(answer.Body.Bytes(), &got); err != nil {
				t.Fatalf("the answer of %s is not JSON: %v", known.name, err)
			}
			if want := "https://" + ref + ".studio.sibilla.localhost:18443/_sibilla/enter?ticket=ticket-for-" + ref; got.URL != want {
				t.Fatalf("section %s answered %q, want %q", known.name, got.URL, want)
			}
			if fake.lastStudioPath() != known.studio {
				t.Fatalf("section %s asked Studio for %q, want %q", known.name, fake.lastStudioPath(), known.studio)
			}
			if got := answer.Header().Get("Cache-Control"); got != "no-store" {
				t.Fatalf("the address of %s has Cache-Control %q, want no-store", known.name, got)
			}
		}
	})

	t.Run("every frame asks for a ticket of its own", func(t *testing.T) {
		before := fake.studioTickets()
		first := address(t, b, "database")
		second := address(t, b, "database")
		if first.Code != http.StatusOK || second.Code != http.StatusOK {
			t.Fatalf("the two frames answered %d and %d", first.Code, second.Code)
		}
		if after := fake.studioTickets(); after != before+2 {
			t.Fatalf("%d tickets were asked for two frames", after-before)
		}
	})

	t.Run("a section that is not one of them is refused before the API is called", func(t *testing.T) {
		before := fake.studioTickets()
		for _, section := range []string{"", "settings", "DATABASE", "/project/default/editor", "users "} {
			answer := address(t, b, section)
			if answer.Code != http.StatusBadRequest {
				t.Fatalf("section %q answered %d, want 400: %s", section, answer.Code, answer.Body.String())
			}
			if !strings.Contains(answer.Body.String(), "database, sql, policies, users, storage, functions and realtime") {
				t.Fatalf("the refusal does not list the sections:\n%s", answer.Body.String())
			}
		}
		if after := fake.studioTickets(); after != before {
			t.Fatalf("%d tickets were asked for a refused section", after-before)
		}
	})

	t.Run("a call without the forgery token is refused", func(t *testing.T) {
		before := fake.studioTickets()
		answer := b.call(http.MethodPost, "/_console/projects/"+ref+"/studio",
			`{"section":"database"}`, map[string]string{"Content-Type": "application/json", "Origin": testOrigin})
		if answer.Code != http.StatusForbidden {
			t.Fatalf("a call with no forgery token answered %d, want 403", answer.Code)
		}
		if after := fake.studioTickets(); after != before {
			t.Fatalf("a refused call asked for a ticket")
		}
	})

	t.Run("a call from another origin is refused", func(t *testing.T) {
		before := fake.studioTickets()
		other := newBrowser(t, handler).signedIn("console@example.com", "a good password")
		other.origin = "https://evil.example"
		answer := address(t, other, "database")
		if answer.Code != http.StatusForbidden {
			t.Fatalf("a call from another origin answered %d, want 403", answer.Code)
		}
		if after := fake.studioTickets(); after != before {
			t.Fatalf("a refused call asked for a ticket")
		}
	})

	t.Run("a call with no session is refused", func(t *testing.T) {
		stranger := newBrowser(t, handler)
		answer := address(t, stranger, "database")
		if answer.Code != http.StatusUnauthorized {
			t.Fatalf("a call with no session answered %d, want 401", answer.Code)
		}
	})

	t.Run("a body that is not the one it takes is refused", func(t *testing.T) {
		for _, call := range []struct {
			body        string
			contentType string
		}{
			{`section=database`, "application/x-www-form-urlencoded"},
			{`not json`, "application/json"},
			{`{"section":42}`, "application/json"},
		} {
			answer := b.call(http.MethodPost, "/_console/projects/"+ref+"/studio", call.body,
				map[string]string{"Content-Type": call.contentType, "Origin": testOrigin, csrfHeader: b.csrf})
			if answer.Code != http.StatusBadRequest {
				t.Fatalf("%s answered %d, want 400: %s", call.body, answer.Code, answer.Body.String())
			}
		}
	})

	t.Run("a ref that is not one is refused before the API is called", func(t *testing.T) {
		before := fake.studioTickets()
		for _, wrong := range []string{"notaref", strings.ToUpper(ref), ref + "a"} {
			answer := b.json(http.MethodPost, "/_console/projects/"+wrong+"/studio", map[string]string{"section": "database"})
			if answer.Code != http.StatusNotFound {
				t.Fatalf("a ref %q answered %d, want 404", wrong, answer.Code)
			}
		}
		if after := fake.studioTickets(); after != before {
			t.Fatalf("a call with a ref that is not one asked for a ticket")
		}
	})

	t.Run("an address on another host is a 502, not the frame's address", func(t *testing.T) {
		// The API is the one that mints the address, and it is the one place a
		// ticket could point somewhere else: a platform that answers another host
		// must not become a frame of the console.
		for _, elsewhere := range []string{
			"https://evil.example/_sibilla/enter?ticket=ticket-for-" + ref,
			"https://" + ref + ".studio.sibilla.localhost.evil.example:18443/_sibilla/enter?ticket=t",
			"https://" + ref + ".studio.other.localhost:18443/_sibilla/enter?ticket=t",
			"https://" + ref + ".studio.sibilla.localhost:18000/_sibilla/enter?ticket=t",
			"http://" + ref + ".studio.sibilla.localhost:18443/_sibilla/enter?ticket=t",
			"https://" + strings.Repeat("b", 20) + ".studio.sibilla.localhost:18443/_sibilla/enter?ticket=t",
			"//" + ref + ".studio.sibilla.localhost:18443/_sibilla/enter?ticket=t",
		} {
			fake.mu.Lock()
			fake.ticketURL = elsewhere
			fake.mu.Unlock()
			answer := address(t, b, "database")
			if answer.Code != http.StatusBadGateway {
				t.Fatalf("the address %q answered %d, want 502: %s", elsewhere, answer.Code, answer.Body.String())
			}
			if strings.Contains(answer.Body.String(), `"url"`) {
				t.Fatalf("a 502 carried an address: %s", answer.Body.String())
			}
		}
		fake.mu.Lock()
		fake.ticketURL = ""
		fake.mu.Unlock()
		if answer := address(t, b, "database"); answer.Code != http.StatusOK {
			t.Fatalf("the address after the wrong ones answered %d", answer.Code)
		}
	})

	t.Run("the API's own refusals keep their status and message", func(t *testing.T) {
		for _, failure := range []struct {
			status int
			want   int
		}{
			{http.StatusConflict, http.StatusConflict},
			{http.StatusNotFound, http.StatusNotFound},
			{http.StatusBadGateway, http.StatusBadGateway},
			{http.StatusInternalServerError, http.StatusBadGateway},
		} {
			fake.mu.Lock()
			fake.failNext["POST /platform/projects/"+ref+"/studio-ticket"] = fakeFailure{
				status: failure.status, message: "project " + ref + " is COMING_UP, its Studio is not ready",
			}
			fake.mu.Unlock()
			answer := address(t, b, "database")
			if answer.Code != failure.want {
				t.Fatalf("a %d hand-off answered %d, want %d: %s", failure.status, answer.Code, failure.want, answer.Body.String())
			}
			if failure.status != http.StatusInternalServerError && !strings.Contains(answer.Body.String(), "its Studio is not ready") {
				t.Fatalf("a %d hand-off does not carry the API's message:\n%s", failure.status, answer.Body.String())
			}
		}
	})

	t.Run("a token the API refuses ends the session", func(t *testing.T) {
		fake.mu.Lock()
		fake.failNext["POST /platform/projects/"+ref+"/studio-ticket"] = fakeFailure{
			status: http.StatusUnauthorized, message: "the access token is not valid",
		}
		fake.mu.Unlock()
		answer := address(t, b, "database")
		if answer.Code != http.StatusUnauthorized {
			t.Fatalf("a refused token answered %d, want 401", answer.Code)
		}
		if b.jar[sessionCookie] != "" {
			t.Fatalf("the session survives a token the API refuses")
		}
	})
}

// A backend section is a page of the application: its address answers the entry
// point, a path under a project that is not one is the console's own 404, and
// neither falls back to a page nobody asked for.
func TestSectionPagesAreTheApplications(t *testing.T) {
	fake := newFakeAPI(t, "console@example.com", "a good password")
	handler, _, _ := consoleFor(t, fake)
	b := newBrowser(t, handler)
	ref := strings.Repeat("a", 20)

	for _, page := range []string{"database", "database/sql", "database/policies", "authentication", "storage", "functions", "realtime", "settings"} {
		answer := b.get("/projects/" + ref + "/" + page)
		if answer.Code != http.StatusOK {
			t.Fatalf("GET /projects/{ref}/%s answered %d: %s", page, answer.Code, answer.Body.String())
		}
		if !strings.Contains(answer.Body.String(), `<div id="root">`) {
			t.Fatalf("GET /projects/{ref}/%s does not answer the application", page)
		}
		if got := answer.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("GET /projects/{ref}/%s has Cache-Control %q", page, got)
		}
	}

	for _, path := range []string{
		"/projects/" + ref + "/database/nothing",
		"/projects/" + ref + "/database/sql/more",
		"/projects/" + ref + "/nothing/here",
	} {
		answer := b.get(path)
		if answer.Code != http.StatusNotFound {
			t.Fatalf("GET %s answered %d, want 404", path, answer.Code)
		}
		if strings.Contains(answer.Body.String(), `<div id="root">`) {
			t.Fatalf("GET %s answered the application", path)
		}
	}
}

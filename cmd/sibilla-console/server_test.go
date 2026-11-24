package main

import (
	"encoding/json"
	"net/http"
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
	if rec := b.get("/access-tokens"); rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/sign-in") {
		t.Fatalf("an expired session on a page answered %d %q", rec.Code, rec.Header().Get("Location"))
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

	t.Run("a page of the application answers its entry point", func(t *testing.T) {
		for _, path := range []string{"/", "/sign-in", "/projects", "/projects/" + strings.Repeat("a", 20)} {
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
		for _, path := range []string{"/nowhere", "/projects/aaaaaaaaaaaaaaaaaaaa/database/deeper", "/a/b/c"} {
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

// The pages that keep their templates get a way back into the application.
func TestKeptPages(t *testing.T) {
	fake := newFakeAPI(t, "console@example.com", "a good password")
	handler, _, _ := consoleFor(t, fake)
	b := newBrowser(t, handler).signedIn("console@example.com", "a good password")
	ref := b.createProject("notes")

	t.Run("every kept page links back to the projects", func(t *testing.T) {
		for _, path := range []string{"/access-tokens", "/projects/" + ref + "/site"} {
			body := b.get(path).Body.String()
			if !strings.Contains(body, `href="/projects"`) {
				t.Fatalf("%s has no way back to the application:\n%s", path, body)
			}
		}
	})

	t.Run("the project menu of the kept pages names the overview and the site", func(t *testing.T) {
		body := b.get("/projects/" + ref + "/site").Body.String()
		if !strings.Contains(body, `href="/projects/`+ref+`">Overview</a>`) {
			t.Fatalf("the menu has no Overview entry:\n%s", body)
		}
		if !strings.Contains(body, `href="/projects/`+ref+`/site" aria-current="page"`) {
			t.Fatalf("the Site entry is not marked current:\n%s", body)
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
		want := "http://" + ref + ".studio.sibilla.localhost:18000/_sibilla/enter?ticket=ticket-for-" + ref
		if got := answer.Header().Get("Location"); got != want {
			t.Fatalf("the Studio route redirected to %q, want %q", got, want)
		}
	})

	t.Run("every section opens its own Studio page", func(t *testing.T) {
		for section, path := range studioSections {
			answer := b.get("/projects/" + ref + "/studio?section=" + section)
			if answer.Code != http.StatusSeeOther {
				t.Fatalf("section %s answered %d: %s", section, answer.Code, answer.Body.String())
			}
			if got := fake.lastStudioPath(); got != path {
				t.Fatalf("section %s asked Studio for %q, want %q", section, got, path)
			}
		}
	})

	t.Run("a section that is not one of them is refused before the API is called", func(t *testing.T) {
		before := fake.studioTickets()
		for _, section := range []string{"settings", "DATABASE", "", "/project/default/editor"} {
			answer := b.get("/projects/" + ref + "/studio?section=" + url.QueryEscape(section))
			if section == "" {
				// An empty section is Studio's own home page, which is not a refusal.
				if answer.Code != http.StatusSeeOther {
					t.Fatalf("no section answered %d", answer.Code)
				}
				continue
			}
			if answer.Code != http.StatusBadRequest {
				t.Fatalf("section %q answered %d, want 400", section, answer.Code)
			}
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

	t.Run("a refused ticket is shown, not swallowed", func(t *testing.T) {
		fake.mu.Lock()
		fake.failNext["POST /platform/projects/"+ref+"/studio-ticket"] = fakeFailure{
			status: http.StatusConflict, message: "project " + ref + " is COMING_UP, its Studio is not ready",
		}
		fake.mu.Unlock()
		answer := b.get("/projects/" + ref + "/studio")
		if answer.Code != http.StatusBadGateway {
			t.Fatalf("the Studio route answered %d, want 502", answer.Code)
		}
		if !strings.Contains(answer.Body.String(), "its Studio is not ready") {
			t.Fatalf("the page does not show the API's message:\n%s", answer.Body.String())
		}
	})
}

func TestAccessTokensPages(t *testing.T) {
	fake := newFakeAPI(t, "console@example.com", "a good password")
	handler, _, _ := consoleFor(t, fake)
	b := newBrowser(t, handler).signedIn("console@example.com", "a good password")

	t.Run("creating shows the plaintext once", func(t *testing.T) {
		page := b.get("/access-tokens")
		rec := b.post("/access-tokens", url.Values{
			"csrf": {csrfFrom(t, page.Body.String())},
			"name": {"laptop"},
		})
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		shown := b.get("/access-tokens")
		if !strings.Contains(shown.Body.String(), "sbp_laptop") {
			t.Fatalf("the token is not shown after creating it:\n%s", shown.Body.String())
		}
		again := b.get("/access-tokens")
		if strings.Contains(again.Body.String(), "sbp_laptop") {
			t.Fatalf("the token is still there on the next page load")
		}
	})

	t.Run("revoking a token works and the API is asked", func(t *testing.T) {
		page := b.get("/access-tokens")
		body := page.Body.String()
		// The console's own token is on the list too; revoking that one would
		// end this session, so the laptop one is the one to revoke.
		if !strings.Contains(body, `action="/access-tokens/token-laptop/revoke"`) {
			t.Fatalf("no revoke form for the laptop token:\n%s", body)
		}
		rec := b.post("/access-tokens/token-laptop/revoke", url.Values{"csrf": {csrfFrom(t, body)}})
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("the revoke = %d: %s", rec.Code, rec.Body.String())
		}
		fake.mu.Lock()
		revoked := len(fake.revoked)
		fake.mu.Unlock()
		if revoked == 0 {
			t.Fatalf("the API was never asked to revoke")
		}
	})

	t.Run("a name is required", func(t *testing.T) {
		page := b.get("/access-tokens")
		rec := b.post("/access-tokens", url.Values{"csrf": {csrfFrom(t, page.Body.String())}, "name": {"  "}})
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/access-tokens" {
			t.Fatalf("an empty name = %d %q", rec.Code, rec.Header().Get("Location"))
		}
		if !strings.Contains(b.get("/access-tokens").Body.String(), "a token needs a name") {
			t.Fatalf("the page does not say why the token was not made")
		}
	})
}

func TestNoSecretsInTheConsoleLog(t *testing.T) {
	fake := newFakeAPI(t, "console@example.com", "a very secret password")
	handler, _, logs := consoleFor(t, fake)
	b := newBrowser(t, handler).signedIn("console@example.com", "a very secret password")
	b.get("/access-tokens")
	b.json(http.MethodPost, "/api/v1/projects", map[string]string{"name": "logged", "organization_slug": "personal"})

	for _, secret := range []string{"a very secret password", "sbp_console", b.jar[sessionCookie], b.csrf} {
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

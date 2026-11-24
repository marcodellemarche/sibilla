package main

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestSignInPages(t *testing.T) {
	fake := newFakeAPI(t, "console@example.com", "a good password")
	handler, _, _ := consoleFor(t, fake)

	t.Run("the sign-in form answers the form with a forgery token", func(t *testing.T) {
		b := newBrowser(t, handler)
		rec := b.get("/sign-in")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `action="/sign-in"`) {
			t.Fatalf("the page has no sign-in form:\n%s", rec.Body.String())
		}
		if csrfFrom(t, rec.Body.String()) == "" {
			t.Fatalf("the form carries no forgery token")
		}
		if rec.Header().Get("X-Frame-Options") != "DENY" || rec.Header().Get("Content-Security-Policy") != "frame-ancestors 'none'" {
			t.Fatalf("the page can be framed by another site: %v", rec.Header())
		}
	})

	t.Run("a right password lands on the organization list", func(t *testing.T) {
		b := newBrowser(t, handler)
		rec := b.signIn("console@example.com", "a good password")
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/organizations" {
			t.Fatalf("sign-in = %d %q, want a redirect to /organizations", rec.Code, rec.Header().Get("Location"))
		}
		if b.jar[sessionCookie] == "" {
			t.Fatalf("no session cookie was set")
		}

		rec = b.get("/organizations")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /organizations = %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "Personal") {
			t.Fatalf("the organization list does not show the organization:\n%s", rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "console@example.com") {
			t.Fatalf("the page does not show who is signed in")
		}
	})

	t.Run("a wrong password shows the API's message and no session", func(t *testing.T) {
		b := newBrowser(t, handler)
		rec := b.signIn("console@example.com", "the wrong one")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "the email or the password is not correct") {
			t.Fatalf("the page does not show the refusal:\n%s", rec.Body.String())
		}
		if b.jar[sessionCookie] != "" {
			t.Fatalf("a refused sign-in set a session cookie")
		}
	})

	t.Run("the session cookie is host-only, HttpOnly and SameSite Lax", func(t *testing.T) {
		b := newBrowser(t, handler)
		rec := b.get("/sign-in")
		csrf := csrfFrom(t, rec.Body.String())
		rec = b.post("/sign-in", url.Values{"csrf": {csrf}, "email": {"console@example.com"}, "password": {"a good password"}})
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

	t.Run("a request without a session goes to the sign-in page", func(t *testing.T) {
		b := newBrowser(t, handler)
		for _, path := range []string{"/organizations", "/access-tokens", "/projects/whatever"} {
			rec := b.get(path)
			if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/sign-in" {
				t.Errorf("GET %s = %d %q, want a redirect to /sign-in", path, rec.Code, rec.Header().Get("Location"))
			}
		}
	})
}

func TestForgeryToken(t *testing.T) {
	fake := newFakeAPI(t, "console@example.com", "a good password")
	handler, _, _ := consoleFor(t, fake)

	signedIn := func(t *testing.T) *browser {
		b := newBrowser(t, handler)
		if rec := b.signIn("console@example.com", "a good password"); rec.Code != http.StatusSeeOther {
			t.Fatalf("sign-in = %d", rec.Code)
		}
		return b
	}

	t.Run("a form with the session's token is accepted", func(t *testing.T) {
		b := signedIn(t)
		page := b.get("/access-tokens")
		rec := b.post("/access-tokens", url.Values{"csrf": {csrfFrom(t, page.Body.String())}, "name": {"laptop"}})
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want a redirect: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("a form with no token is refused and changes nothing", func(t *testing.T) {
		b := signedIn(t)
		before := len(fake.revoked)
		rec := b.post("/access-tokens", url.Values{"name": {"no token"}})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "cross-site request forgery") {
			t.Fatalf("the page does not say why:\n%s", rec.Body.String())
		}
		if len(fake.revoked) != before {
			t.Fatalf("the refused form changed something")
		}
	})

	t.Run("a form with another session's token is refused", func(t *testing.T) {
		first := signedIn(t)
		second := signedIn(t)
		otherToken := csrfFrom(t, first.get("/access-tokens").Body.String())
		rec := second.post("/access-tokens", url.Values{"csrf": {otherToken}, "name": {"stolen"}})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})

	t.Run("a sign-in form with no matching cookie is refused", func(t *testing.T) {
		b := newBrowser(t, handler)
		page := b.get("/sign-in")
		csrf := csrfFrom(t, page.Body.String())
		delete(b.jar, signInCookie)
		rec := b.post("/sign-in", url.Values{"csrf": {csrf}, "email": {"console@example.com"}, "password": {"a good password"}})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
		if b.jar[sessionCookie] != "" {
			t.Fatalf("a refused sign-in set a session")
		}
	})
}

func TestOrganizationsAndProjectsPages(t *testing.T) {
	fake := newFakeAPI(t, "console@example.com", "a good password")
	handler, _, _ := consoleFor(t, fake)
	b := newBrowser(t, handler)
	b.signIn("console@example.com", "a good password")

	t.Run("the organization list links to its projects", func(t *testing.T) {
		rec := b.get("/organizations")
		if !strings.Contains(rec.Body.String(), `href="/organizations/personal/projects"`) {
			t.Fatalf("no link to the projects:\n%s", rec.Body.String())
		}
	})

	t.Run("an empty organization says so and offers the create form", func(t *testing.T) {
		rec := b.get("/organizations/personal/projects")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, "has no projects") {
			t.Fatalf("the page does not say the organization is empty:\n%s", body)
		}
		if !strings.Contains(body, `action="/organizations/personal/projects"`) {
			t.Fatalf("the page has no create form")
		}
	})

	t.Run("creating a project through the form lands on its page", func(t *testing.T) {
		page := b.get("/organizations/personal/projects")
		rec := b.post("/organizations/personal/projects", url.Values{
			"csrf": {csrfFrom(t, page.Body.String())},
			"name": {"first project"},
		})
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		location := rec.Header().Get("Location")
		if !strings.HasPrefix(location, "/projects/") {
			t.Fatalf("redirected to %q, want the project page", location)
		}
		rec = b.get(location)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d", location, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "first project") {
			t.Fatalf("the project page does not show the name")
		}
		if !strings.Contains(rec.Body.String(), "coming up") {
			t.Fatalf("the project page does not show the status:\n%s", rec.Body.String())
		}
	})

	t.Run("a project that is not healthy shows the API's message in the key's place", func(t *testing.T) {
		page := b.get("/organizations/personal/projects")
		rec := b.post("/organizations/personal/projects", url.Values{
			"csrf": {csrfFrom(t, page.Body.String())},
			"name": {"still coming up"},
		})
		rec = b.get(rec.Header().Get("Location"))
		if !strings.Contains(rec.Body.String(), "its keys are not ready") {
			t.Fatalf("the page does not show why there is no key:\n%s", rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "coming up</span> (COMING_UP)") {
			t.Fatalf("the page does not show the status word and the API's own:\n%s", rec.Body.String())
		}
	})

	t.Run("a healthy project shows its publishable key and the CLI commands", func(t *testing.T) {
		fake.mu.Lock()
		for _, p := range fake.projects {
			p.Status = "ACTIVE_HEALTHY"
		}
		fake.mu.Unlock()

		list := b.get("/organizations/personal/projects")
		body := list.Body.String()
		if !strings.Contains(body, "healthy") {
			t.Fatalf("the list does not show the healthy status:\n%s", body)
		}
		ref := strings.TrimPrefix(strings.SplitN(strings.SplitN(body, `href="/projects/`, 2)[1], `"`, 2)[0], "")
		rec := b.get("/projects/" + ref)
		if !strings.Contains(rec.Body.String(), "sb_publishable_test") {
			t.Fatalf("the project page does not show the publishable key:\n%s", rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "sibilla login --address https://sibilla.localhost:18443") {
			t.Fatalf("the project page does not show the real platform address:\n%s", rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "sibilla link "+ref) {
			t.Fatalf("the project page does not show how to link it:\n%s", rec.Body.String())
		}
	})

	t.Run("deleting asks first and then removes the project", func(t *testing.T) {
		page := b.get("/organizations/personal/projects")
		ref := strings.TrimPrefix(strings.SplitN(strings.SplitN(page.Body.String(), `href="/projects/`, 2)[1], `"`, 2)[0], "")
		confirm := b.get("/organizations/personal/projects/" + ref + "/delete")
		if confirm.Code != http.StatusOK {
			t.Fatalf("the confirmation page = %d", confirm.Code)
		}
		if !strings.Contains(confirm.Body.String(), "cannot be undone") {
			t.Fatalf("the confirmation page does not warn:\n%s", confirm.Body.String())
		}
		rec := b.post("/organizations/personal/projects/"+ref+"/delete", url.Values{
			"csrf": {csrfFrom(t, confirm.Body.String())},
		})
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("the delete = %d: %s", rec.Code, rec.Body.String())
		}
		fake.mu.Lock()
		_, still := fake.projects[ref]
		fake.mu.Unlock()
		if still {
			t.Fatalf("the project is still there after the delete")
		}
	})

	t.Run("an API failure is shown, not swallowed", func(t *testing.T) {
		fake.mu.Lock()
		fake.failNext["GET /v1/projects"] = fakeFailure{status: 500, message: "the platform is having a bad day"}
		fake.mu.Unlock()
		rec := b.get("/organizations/personal/projects")
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "the platform is having a bad day") {
			t.Fatalf("the page does not show the API's message:\n%s", rec.Body.String())
		}
	})
}

func TestStudioHandOff(t *testing.T) {
	fake := newFakeAPI(t, "console@example.com", "a good password")
	handler, _, _ := consoleFor(t, fake)
	b := newBrowser(t, handler)
	b.signIn("console@example.com", "a good password")

	page := b.get("/organizations/personal/projects")
	rec := b.post("/organizations/personal/projects", url.Values{
		"csrf": {csrfFrom(t, page.Body.String())},
		"name": {"studio project"},
	})
	ref := strings.TrimPrefix(rec.Header().Get("Location"), "/projects/")
	if ref == "" || ref == "/projects/" {
		t.Fatalf("the create redirected to %q", rec.Header().Get("Location"))
	}

	t.Run("the project page links to Studio", func(t *testing.T) {
		shown := b.get("/projects/" + ref)
		if !strings.Contains(shown.Body.String(), `href="/projects/`+ref+`/studio"`) {
			t.Fatalf("the project page has no Studio link:\n%s", shown.Body.String())
		}
	})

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

	t.Run("the Studio route needs a session", func(t *testing.T) {
		stranger := newBrowser(t, handler)
		answer := stranger.get("/projects/" + ref + "/studio")
		if answer.Code != http.StatusSeeOther || answer.Header().Get("Location") != "/sign-in" {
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
	b := newBrowser(t, handler)
	b.signIn("console@example.com", "a good password")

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

func TestSignOutPage(t *testing.T) {
	fake := newFakeAPI(t, "console@example.com", "a good password")
	handler, sessions, _ := consoleFor(t, fake)
	b := newBrowser(t, handler)
	b.signIn("console@example.com", "a good password")

	page := b.get("/organizations")
	rec := b.post("/sign-out", url.Values{"csrf": {csrfFrom(t, page.Body.String())}})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/sign-in" {
		t.Fatalf("sign-out = %d %q", rec.Code, rec.Header().Get("Location"))
	}

	// The token is revoked, so a stale session would be useless anyway.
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

	if len(sessions.sessions) != 0 {
		t.Fatalf("the session is still in memory after signing out")
	}

	// The cookie is gone, so the next page is the sign-in form.
	rec = b.get("/organizations")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/sign-in" {
		t.Fatalf("after signing out GET /organizations = %d %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestExpiredSession(t *testing.T) {
	fake := newFakeAPI(t, "console@example.com", "a good password")
	handler, sessions, _ := consoleFor(t, fake)
	b := newBrowser(t, handler)
	b.signIn("console@example.com", "a good password")

	// Move the clock past the session's expiry.
	sessions.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	rec := b.get("/organizations")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/sign-in" {
		t.Fatalf("an expired session = %d %q, want the sign-in page", rec.Code, rec.Header().Get("Location"))
	}
}

func TestNoSecretsInTheConsoleLog(t *testing.T) {
	fake := newFakeAPI(t, "console@example.com", "a very secret password")
	handler, _, logs := consoleFor(t, fake)
	b := newBrowser(t, handler)
	b.signIn("console@example.com", "a very secret password")
	b.get("/access-tokens")

	for _, secret := range []string{"a very secret password", "sbp_console", b.jar[sessionCookie]} {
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

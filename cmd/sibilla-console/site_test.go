package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// siteFixture is a signed-in console over a fake platform with one healthy
// project, ref, whose site the test fills in.
func siteFixture(t *testing.T) (*fakeAPI, http.Handler, *browser, string) {
	t.Helper()
	fake := newFakeAPI(t, "console@example.com", "a good password")
	handler, _, _ := consoleFor(t, fake)
	b := newBrowser(t, handler).signedIn("console@example.com", "a good password")
	ref := b.createProject("notes")
	fake.healthiest()
	return fake, handler, b, ref
}

// siteWithLive is a fixture with two deploys and the first one live.
func siteWithLive(t *testing.T) (*fakeAPI, http.Handler, *browser, string) {
	t.Helper()
	fake, handler, b, ref := siteFixture(t)
	live := 1
	fake.deploySite(ref, &live,
		aDeploy(2, "ada@example.com", aTime, 1, 1),
		aDeploy(1, "ada@example.com", aTime, 1, 1),
	)
	return fake, handler, b, ref
}

// aTime is when the fake's deploys were made.
var aTime = time.Date(2026, 11, 24, 9, 30, 0, 0, time.UTC)

// listedDeploys is how many deploys the API answers at most, which is the
// application's own limit and the API's.
const listedDeploys = 100

func TestSiteIsRead(t *testing.T) {
	fake, _, b, ref := siteFixture(t)
	live := 2
	fake.deploySite(ref, &live,
		aDeploy(2, "ada@example.com", aTime, 3, 1024),
		aDeploy(1, "", aTime, 1, 12),
	)

	t.Run("the site's answer reaches the page as the API gave it", func(t *testing.T) {
		rec := b.json(http.MethodGet, "/api/platform/projects/"+ref+"/site", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		var answer fakeSite
		if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
			t.Fatalf("the answer is not JSON: %v", err)
		}
		if answer.Live == nil || *answer.Live != 2 {
			t.Fatalf("the answer names %v live", answer.Live)
		}
		if len(answer.Deploys) != 2 {
			t.Fatalf("the answer lists %d deploys", len(answer.Deploys))
		}
		if answer.Deploys[0].CreatedBy == nil || *answer.Deploys[0].CreatedBy != "ada@example.com" {
			t.Fatalf("the deploy names %v as its creator", answer.Deploys[0].CreatedBy)
		}
		if answer.Deploys[1].CreatedBy != nil {
			t.Fatalf("the deploy with no creator names %q", *answer.Deploys[1].CreatedBy)
		}
	})

	t.Run("a live deploy outside the listed ones still reaches the page", func(t *testing.T) {
		// The API names a deploy that is not among the newest hundred it lists:
		// the page's own words for that are its, but the number has to get there.
		outside := 42
		fake.deploySite(ref, &outside,
			aDeploy(3, "ada@example.com", aTime, 1, 1),
			aDeploy(2, "ada@example.com", aTime, 1, 1),
		)
		rec := b.json(http.MethodGet, "/api/platform/projects/"+ref+"/site", nil)
		var answer fakeSite
		if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
			t.Fatalf("the answer is not JSON: %v", err)
		}
		if answer.Live == nil || *answer.Live != 42 {
			t.Fatalf("the answer names %v live, want 42", answer.Live)
		}
		for _, deploy := range answer.Deploys {
			if deploy.Live {
				t.Fatalf("deploy %d is marked live and none of the listed ones is", deploy.Number)
			}
		}
	})

	t.Run("a hundred deploys reach the page whole", func(t *testing.T) {
		deploys := make([]fakeDeploy, 0, listedDeploys)
		for number := listedDeploys; number >= 1; number-- {
			deploys = append(deploys, aDeploy(number, "ada@example.com", aTime, 1, 1))
		}
		live := 1
		fake.deploySite(ref, &live, deploys...)
		rec := b.json(http.MethodGet, "/api/platform/projects/"+ref+"/site", nil)
		var answer fakeSite
		if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
			t.Fatalf("the answer is not JSON: %v", err)
		}
		if len(answer.Deploys) != listedDeploys {
			t.Fatalf("the answer holds %d deploys, want %d", len(answer.Deploys), listedDeploys)
		}
		if answer.Deploys[0].Number != listedDeploys || answer.Deploys[listedDeploys-1].Number != 1 {
			t.Fatalf("the answer is not newest first: %d ... %d", answer.Deploys[0].Number, answer.Deploys[listedDeploys-1].Number)
		}
	})

	t.Run("nothing deployed reaches the page as an empty list", func(t *testing.T) {
		fake.deploySite(ref, nil)
		rec := b.json(http.MethodGet, "/api/platform/projects/"+ref+"/site", nil)
		var answer fakeSite
		if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
			t.Fatalf("the answer is not JSON: %v", err)
		}
		if answer.Live != nil || len(answer.Deploys) != 0 {
			t.Fatalf("the answer names %v live with %d deploys", answer.Live, len(answer.Deploys))
		}
	})

	t.Run("a project that is not healthy is the API's 409, in its own words", func(t *testing.T) {
		fake.mu.Lock()
		fake.projects[ref].Status = "COMING_UP"
		fake.mu.Unlock()
		defer fake.healthiest()
		rec := b.json(http.MethodGet, "/api/platform/projects/"+ref+"/site", nil)
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want the API's 409: %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "its site cannot be changed") {
			t.Fatalf("the answer is not the API's message:\n%s", rec.Body.String())
		}
	})

	t.Run("an unknown ref is the API's 404", func(t *testing.T) {
		rec := b.json(http.MethodGet, "/api/platform/projects/"+strings.Repeat("z", 20)+"/site", nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404: %s", rec.Code, rec.Body.String())
		}
	})
}

func TestSiteRollbackIsForwarded(t *testing.T) {
	fake, _, b, ref := siteWithLive(t)

	t.Run("a rollback reaches the API once, with the number and the session's token", func(t *testing.T) {
		rec := b.json(http.MethodPost, "/api/platform/projects/"+ref+"/site/rollback", map[string]int{"number": 2})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		var answer fakeDeploy
		if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
			t.Fatalf("the answer is not JSON: %v", err)
		}
		if answer.Number != 2 || !answer.Live {
			t.Fatalf("the answer names deploy %d live=%v", answer.Number, answer.Live)
		}
		made := fake.rollbacksMade()
		if len(made) != 1 || made[0].number != 2 || made[0].ref != ref {
			t.Fatalf("the API was asked for %v", made)
		}
		if got := fake.lastRequest().header.Get("Authorization"); !strings.HasPrefix(got, "Bearer sbp_") {
			t.Fatalf("the API was called with %q", got)
		}
	})

	t.Run("a refusal is the API's own message and its own status", func(t *testing.T) {
		for _, failure := range []struct {
			status  int
			message string
		}{
			{http.StatusBadRequest, "the number is not a deploy"},
			{http.StatusNotFound, "deploy 7 does not exist"},
			{http.StatusConflict, "deploy 1 is live already"},
		} {
			fake.mu.Lock()
			fake.rollbackFailures = []fakeFailure{{status: failure.status, message: failure.message}}
			fake.mu.Unlock()
			rec := b.json(http.MethodPost, "/api/platform/projects/"+ref+"/site/rollback", map[string]int{"number": 7})
			if rec.Code != failure.status {
				t.Fatalf("a %d refusal answered %d", failure.status, rec.Code)
			}
			if !strings.Contains(rec.Body.String(), failure.message) {
				t.Fatalf("the page does not show %q:\n%s", failure.message, rec.Body.String())
			}
		}
	})

	t.Run("a 5xx is the API's status, so the page can tell it from a refusal", func(t *testing.T) {
		fake.mu.Lock()
		fake.rollbackFailures = []fakeFailure{{status: http.StatusInternalServerError, message: "cannot roll back the site"}}
		fake.mu.Unlock()
		rec := b.json(http.MethodPost, "/api/platform/projects/"+ref+"/site/rollback", map[string]int{"number": 2})
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("a 5xx answered %d", rec.Code)
		}
	})

	t.Run("no answer at all is a 502", func(t *testing.T) {
		fake.mu.Lock()
		fake.rollbackFailures = []fakeFailure{{status: 0}}
		fake.mu.Unlock()
		rec := b.json(http.MethodPost, "/api/platform/projects/"+ref+"/site/rollback", map[string]int{"number": 2})
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("no answer answered %d, want 502", rec.Code)
		}
	})

	t.Run("a 2xx that names another deploy reaches the page as it is", func(t *testing.T) {
		fake.mu.Lock()
		fake.rollbackAnswers = []string{`{"number": 1, "live": true}`}
		fake.mu.Unlock()
		rec := b.json(http.MethodPost, "/api/platform/projects/"+ref+"/site/rollback", map[string]int{"number": 2})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		var answer fakeDeploy
		if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
			t.Fatalf("the answer is not JSON: %v", err)
		}
		if answer.Number != 1 {
			t.Fatalf("the answer names deploy %d, want the API's own answer", answer.Number)
		}
	})

	t.Run("a 401 of the API ends the session", func(t *testing.T) {
		fake.mu.Lock()
		fake.rollbackFailures = []fakeFailure{{status: http.StatusUnauthorized, message: "the access token is not valid"}}
		fake.mu.Unlock()
		rec := b.json(http.MethodPost, "/api/platform/projects/"+ref+"/site/rollback", map[string]int{"number": 2})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("a 401 answered %d", rec.Code)
		}
		if b.jar[sessionCookie] != "" {
			t.Fatalf("the session survives a 401")
		}
	})

	t.Run("a post without the forgery token is refused and moves nothing", func(t *testing.T) {
		fresh := newBrowser(t, consoleHandler(t, fake)).signedIn("console@example.com", "a good password")
		before := len(fake.rollbacksMade())
		rec := fresh.call(http.MethodPost, "/api/platform/projects/"+ref+"/site/rollback", `{"number":2}`,
			map[string]string{"Content-Type": "application/json", "Origin": testOrigin})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
		if after := len(fake.rollbacksMade()); after != before {
			t.Fatalf("a refused post reached the API")
		}
	})

	t.Run("a post from another origin is refused, token or not", func(t *testing.T) {
		fresh := newBrowser(t, consoleHandler(t, fake)).signedIn("console@example.com", "a good password")
		before := len(fake.rollbacksMade())
		rec := fresh.call(http.MethodPost, "/api/platform/projects/"+ref+"/site/rollback", `{"number":2}`,
			map[string]string{"Content-Type": "application/json", "Origin": "https://evil.example", csrfHeader: fresh.csrf})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
		if after := len(fake.rollbacksMade()); after != before {
			t.Fatalf("a refused post reached the API")
		}
	})
}

// TestTheRollbackIsNeverSentTwice is the one a redirect would break: Go's client
// follows a 307 or a 308 by sending the body again, and the console's must not.
func TestTheRollbackIsNeverSentTwice(t *testing.T) {
	var mu sync.Mutex
	var reached int
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reached++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"number": 2, "live": true}`))
	}))
	t.Cleanup(second.Close)

	fake, _, b, ref := siteWithLive(t)
	fake.mu.Lock()
	fake.rollbackRedirects = []string{second.URL + "/platform/projects/" + ref + "/site/rollback"}
	fake.mu.Unlock()

	rec := b.json(http.MethodPost, "/api/platform/projects/"+ref+"/site/rollback", map[string]int{"number": 2})
	mu.Lock()
	sent := reached
	mu.Unlock()
	if sent != 0 {
		t.Fatalf("the rollback was sent again to the redirect's address %d time(s)", sent)
	}
	// The browser is told the platform did not confirm it, which is the truth:
	// the console followed nothing, so nobody knows what happened.
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("a redirect answered %d, want 502: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "the console follows none") {
		t.Fatalf("the answer does not say why:\n%s", rec.Body.String())
	}
	if made := fake.rollbacksMade(); len(made) != 1 {
		t.Fatalf("the API was asked %d time(s)", len(made))
	}
}

func TestARefIsEscapedInTheAPIPath(t *testing.T) {
	// A ref decoded out of the address that holds a slash, a question mark or a
	// hash would reach another route, or carry a query, if it went in unescaped.
	for _, test := range []struct{ ref, escaped string }{
		{"a%2Fb", "/v1/projects/a%2Fb"},
		{"a%3Fb", "/v1/projects/a%3Fb"},
		{"a%23b", "/v1/projects/a%23b"},
	} {
		t.Run(test.ref, func(t *testing.T) {
			fake, _, b, ref := siteWithLive(t)
			// The application's own routes refuse a ref that is not one, so the
			// only way this reaches the API is a path the allow list lets through:
			// the escaped one is what is checked, and it is not a ref.
			b.get("/api/v1/projects/" + test.ref)
			b.get("/api/platform/projects/" + test.ref + "/site")
			b.json(http.MethodPost, "/api/platform/projects/"+test.ref+"/site/rollback", map[string]int{"number": 1})

			for _, path := range fake.escapedPaths() {
				if strings.HasPrefix(path, "/v1/projects/a%") || strings.HasPrefix(path, "/platform/projects/a%") {
					t.Fatalf("a ref that is not one reached the API as %q", path)
				}
			}
			// The ref that is one still reaches it escaped, as it always did.
			b.json(http.MethodGet, "/api/platform/projects/"+ref+"/site", nil)
			var found bool
			for _, path := range fake.escapedPaths() {
				if path == "/platform/projects/"+ref+"/site" {
					found = true
				}
			}
			if !found {
				t.Fatalf("the site was not read through the console: %v", fake.escapedPaths())
			}
		})
	}
}

func TestStaticFiles(t *testing.T) {
	_, handler, _, _ := siteFixture(t)

	t.Run("the tokens, the mark and the small pages' stylesheet answer without a session", func(t *testing.T) {
		for name, contentType := range map[string]string{
			"tokens.css": "text/css; charset=utf-8",
			"page.css":   "text/css; charset=utf-8",
			"mark.svg":   "image/svg+xml",
		} {
			rec := newBrowser(t, handler).get("/static/" + name)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET /static/%s = %d", name, rec.Code)
			}
			if got := rec.Header().Get("Content-Type"); got != contentType {
				t.Fatalf("/static/%s has Content-Type %q, want %q", name, got, contentType)
			}
			if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
				t.Fatalf("/static/%s is served without nosniff", name)
			}
			if rec.Header().Get("ETag") == "" {
				t.Fatalf("/static/%s has no ETag", name)
			}
			if rec.Header().Get("Cache-Control") != "public, max-age=0, must-revalidate" {
				t.Fatalf("/static/%s is cached: %q", name, rec.Header().Get("Cache-Control"))
			}
		}
	})

	t.Run("an If-None-Match of the ETag is a 304", func(t *testing.T) {
		first := newBrowser(t, handler).get("/static/tokens.css")
		etag := first.Header().Get("ETag")
		req := newRequestWithHeader(http.MethodGet, "/static/tokens.css", "If-None-Match", etag)
		rec := newBrowser(t, handler).do(req)
		if rec.Code != http.StatusNotModified {
			t.Fatalf("a matching If-None-Match = %d, want 304", rec.Code)
		}
		if rec.Body.Len() != 0 {
			t.Fatalf("a 304 carries a body")
		}
	})

	t.Run("another tag is the file", func(t *testing.T) {
		req := newRequestWithHeader(http.MethodGet, "/static/tokens.css", "If-None-Match", `"something else"`)
		rec := newBrowser(t, handler).do(req)
		if rec.Code != http.StatusOK {
			t.Fatalf("a different If-None-Match = %d, want 200", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "--sib-bg") {
			t.Fatalf("the answer is not the tokens")
		}
	})

	t.Run("a name that is not a file is a 404", func(t *testing.T) {
		for _, name := range []string{"nope.css", "console.css", "page.css%00", "tokens.css%2f"} {
			if rec := newBrowser(t, handler).get("/static/" + name); rec.Code != http.StatusNotFound {
				t.Fatalf("GET /static/%s = %d, want 404", name, rec.Code)
			}
		}
	})

	t.Run("the console's own pages load the tokens and their stylesheet", func(t *testing.T) {
		body := newBrowser(t, handler).get("/nowhere").Body.String()
		if !strings.Contains(body, `<link rel="stylesheet" href="/static/tokens.css">`) {
			t.Fatalf("a small page does not load the tokens:\n%s", body)
		}
		if !strings.Contains(body, `<link rel="stylesheet" href="/static/page.css">`) {
			t.Fatalf("a small page does not load its stylesheet:\n%s", body)
		}
		if strings.Contains(body, "<style") || strings.Contains(body, "style=") {
			t.Fatalf("a small page carries a style of its own:\n%s", body)
		}
	})
}

// TestSmallPagesAreEscaped proves the console's own pages escape what they show:
// a message from the API and a section from the address.
func TestSmallPagesAreEscaped(t *testing.T) {
	fake, _, b, ref := siteFixture(t)

	t.Run("a message with markup is escaped, not dropped", func(t *testing.T) {
		fake.mu.Lock()
		fake.failNext["POST /platform/projects/"+ref+"/studio-ticket"] = fakeFailure{
			status: http.StatusBadGateway, message: `<script>alert("x")</script>`,
		}
		fake.mu.Unlock()
		rec := b.get("/projects/" + ref + "/studio")
		body := rec.Body.String()
		if strings.Contains(body, "<script>") {
			t.Fatalf("the message is not escaped:\n%s", body)
		}
		if !strings.Contains(body, "&lt;script&gt;") {
			t.Fatalf("the message is gone instead of escaped:\n%s", body)
		}
	})

	t.Run("a section with markup is quoted, not pasted", func(t *testing.T) {
		rec := b.get("/projects/" + ref + "/studio?section=" + url.QueryEscape(`<script>alert("x")</script>`))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		if strings.Contains(rec.Body.String(), "<script>") {
			t.Fatalf("the section is not escaped:\n%s", rec.Body.String())
		}
	})
}

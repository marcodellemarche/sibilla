package main

import (
	"context"
	"encoding/base64"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"sibilla/internal/pgtest"
	"sibilla/internal/store"
)

// studioAPI builds the routes with a Studio domain of its own and returns the
// api behind them, its handler, the store and the fake engine.
func studioAPI(t *testing.T) (*api, http.Handler, *store.Store, *fakeEngine) {
	t.Helper()
	s, err := store.Open(context.Background(), pgtest.New(t))
	if err != nil {
		t.Fatalf("open the store: %v", err)
	}
	t.Cleanup(s.Close)
	fake := newFakeEngine()
	a, handler := newAPIWithURL(storeBackend{s}, fake, testVersions,
		publicURL{Scheme: "http", Domain: testProjectDomain}, log.New(io.Discard, "", 0))
	return a, handler, s, fake
}

// studioProject makes a project in a fresh organization, ready for Studio, and
// returns its ref, the organization and a token of a member.
func studioProject(t *testing.T, s *store.Store, email, slug string) (string, store.Organization, string) {
	t.Helper()
	ctx := context.Background()
	user, token, org := userWithOrg(t, s, email, slug)
	project, err := s.CreateProject(ctx, store.Actor{UserID: user.ID}, store.CreateProjectParams{
		OrganizationID: org.ID,
		Name:           "studio project",
		Region:         "local",
	})
	if err != nil {
		t.Fatalf("create the project: %v", err)
	}
	if _, err := s.SetProjectStatus(ctx, store.SystemActor, project.Ref, store.ProjectHealthy); err != nil {
		t.Fatalf("make the project healthy: %v", err)
	}
	return project.Ref, org, token
}

// studioRequest builds a request for a Studio host.
func studioRequest(method, ref, path, ticket, cookie string) *http.Request {
	target := "http://" + ref + ".studio." + testProjectDomain + path
	if ticket != "" {
		target += "?ticket=" + url.QueryEscape(ticket)
	}
	req := httptest.NewRequest(method, target, nil)
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: studioCookie, Value: cookie})
	}
	return req
}

// ticket asks the API for a Studio ticket for a project with a token.
func ticket(t *testing.T, handler http.Handler, ref, token string) studioTicketResponse {
	t.Helper()
	rec := do(t, handler, http.MethodPost, "/platform/projects/"+ref+"/studio-ticket", token, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("the ticket route answered %d: %s", rec.Code, rec.Body.String())
	}
	answer := decodeJSON[studioTicketResponse](t, rec)
	if answer.Ticket == "" || answer.URL == "" {
		t.Fatalf("the ticket answer is missing a field: %+v", answer)
	}
	return answer
}

// openStudio redeems a fresh ticket and returns the Studio session cookie.
func openStudio(t *testing.T, handler http.Handler, ref, token string) string {
	t.Helper()
	answer := ticket(t, handler, ref, token)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, studioRequest(http.MethodGet, ref, studioEnterPath, answer.Ticket, ""))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("the enter answered %d: %s", rec.Code, rec.Body.String())
	}
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == studioCookie && cookie.Value != "" {
			return cookie.Value
		}
	}
	t.Fatalf("the enter set no %s cookie", studioCookie)
	return ""
}

// page asks a Studio host for a path with a cookie and returns the answer.
func page(t *testing.T, handler http.Handler, ref, path, cookie string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, studioRequest(http.MethodGet, ref, path, "", cookie))
	return rec
}

// studioUpstream is a fake project Envoy that records the credential it was
// given and answers a page.
type studioUpstream struct {
	auth   string
	cookie string
}

func newStudioUpstream(t *testing.T, fake *fakeEngine) *studioUpstream {
	t.Helper()
	seen := &studioUpstream{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.auth = r.Header.Get("Authorization")
		seen.cookie = r.Header.Get("Cookie")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html>Studio</html>"))
	}))
	t.Cleanup(server.Close)
	fake.setEnvoyURL(server.URL)
	return seen
}

// tokenID finds the id of a token's plaintext, which the store never hands back
// with the plaintext.
func tokenID(t *testing.T, s *store.Store, plaintext string) (store.User, store.AccessToken) {
	t.Helper()
	user, accessToken, err := s.Authenticate(context.Background(), plaintext)
	if err != nil {
		t.Fatalf("authenticate the token: %v", err)
	}
	return user, accessToken
}

func TestStudioTicketAndEnter(t *testing.T) {
	a, handler, s, fake := studioAPI(t)
	ref, _, token := studioProject(t, s, "studio@example.com", "studio")

	// A clock the test moves, so an expired ticket and a stale session check
	// cost no waiting.
	clock := time.Now()
	a.studio.now = func() time.Time { return clock }

	t.Run("a ticket becomes a session cookie and the page is proxied", func(t *testing.T) {
		seen := newStudioUpstream(t, fake)

		answer := ticket(t, handler, ref, token)
		wantURL := "http://" + ref + ".studio." + testProjectDomain + studioEnterPath
		if !strings.HasPrefix(answer.URL, wantURL) {
			t.Fatalf("the ticket URL is %q, want it under %q", answer.URL, wantURL)
		}
		if strings.Contains(answer.URL, "18000") {
			t.Fatalf("the ticket URL carries a port it should not: %q", answer.URL)
		}

		cookie := openStudio(t, handler, ref, token)
		req := studioRequest(http.MethodGet, ref, "/project/default", "", cookie)
		req.AddCookie(&http.Cookie{Name: "studio_own", Value: "kept"})
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Studio") {
			t.Fatalf("the proxied page answered %d: %s", rec.Code, rec.Body.String())
		}
		want := "Basic " + base64.StdEncoding.EncodeToString([]byte(fake.envoyAuth.Username+":"+fake.envoyAuth.Password))
		if seen.auth != want {
			t.Fatalf("the upstream saw Authorization %q, want the project's own credential", seen.auth)
		}
		if seen.cookie != "studio_own=kept" {
			t.Fatalf("the upstream saw Cookie %q, want only Studio's own cookie", seen.cookie)
		}
	})

	t.Run("a read Envoy answers 503 is asked again once, a write never", func(t *testing.T) {
		cookie := openStudio(t, handler, ref, token)
		for _, one := range []struct {
			method   string
			failures int32
			calls    int32
			status   int
		}{
			{http.MethodGet, 1, 2, http.StatusOK},
			{http.MethodHead, 1, 2, http.StatusOK},
			{http.MethodGet, 5, 2, http.StatusServiceUnavailable},
			{http.MethodPost, 1, 1, http.StatusServiceUnavailable},
		} {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if calls.Add(1) <= one.failures {
					w.WriteHeader(http.StatusServiceUnavailable)
				}
			}))
			fake.setEnvoyURL(server.URL)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, studioRequest(one.method, ref, "/_next/static/a.js", "", cookie))
			server.Close()
			if rec.Code != one.status || calls.Load() != one.calls {
				t.Fatalf("%s failing %d times answered %d after %d calls, want %d after %d",
					one.method, one.failures, rec.Code, calls.Load(), one.status, one.calls)
			}
		}
	})

	t.Run("no answer carries the password or a WWW-Authenticate", func(t *testing.T) {
		cookie := openStudio(t, handler, ref, token)

		// An upstream that asks for basic auth would make a browser prompt: the
		// proxy has to drop the challenge.
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("WWW-Authenticate", `Basic realm="studio"`)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("page"))
		}))
		t.Cleanup(server.Close)
		fake.setEnvoyURL(server.URL)

		rec := page(t, handler, ref, "/", cookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("the proxy answered %d", rec.Code)
		}
		if got := rec.Header().Get("WWW-Authenticate"); got != "" {
			t.Fatalf("the browser was sent WWW-Authenticate %q", got)
		}
		if strings.Contains(rec.Body.String(), fake.envoyAuth.Password) {
			t.Fatalf("the basic auth password is in the body")
		}
	})

	t.Run("a ticket works once", func(t *testing.T) {
		answer := ticket(t, handler, ref, token)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, studioRequest(http.MethodGet, ref, studioEnterPath, answer.Ticket, ""))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("the first enter answered %d: %s", rec.Code, rec.Body.String())
		}
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, studioRequest(http.MethodGet, ref, studioEnterPath, answer.Ticket, ""))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("the second enter answered %d, want 403", rec.Code)
		}
	})

	t.Run("a ticket for one project does not open another", func(t *testing.T) {
		otherRef, _, otherToken := studioProject(t, s, "studio-other@example.com", "studio-other")
		answer := ticket(t, handler, otherRef, otherToken)

		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, studioRequest(http.MethodGet, ref, studioEnterPath, answer.Ticket, ""))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("the enter on another project's host answered %d, want 403", rec.Code)
		}
	})

	t.Run("an expired ticket is refused", func(t *testing.T) {
		answer := ticket(t, handler, ref, token)
		clock = clock.Add(studioTicketTTL + time.Second)
		defer func() { clock = time.Now() }()

		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, studioRequest(http.MethodGet, ref, studioEnterPath, answer.Ticket, ""))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("the expired ticket answered %d, want 403", rec.Code)
		}
	})

	t.Run("a request with no cookie is refused", func(t *testing.T) {
		if rec := page(t, handler, ref, "/project/default", ""); rec.Code != http.StatusForbidden {
			t.Fatalf("a request with no cookie answered %d, want 403", rec.Code)
		}
	})

	t.Run("a forged cookie is refused", func(t *testing.T) {
		rec := page(t, handler, ref, "/project/default", "not-a-real-session")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("a forged cookie answered %d, want 403", rec.Code)
		}
	})

	t.Run("a session cookie for one project does not open another", func(t *testing.T) {
		newStudioUpstream(t, fake)
		cookie := openStudio(t, handler, ref, token)

		otherRef, _, otherToken := studioProject(t, s, "studio-mix@example.com", "studio-mix")
		openStudio(t, handler, otherRef, otherToken)

		if rec := page(t, handler, otherRef, "/", cookie); rec.Code != http.StatusForbidden {
			t.Fatalf("the cookie of another project answered %d, want 403", rec.Code)
		}
	})

	t.Run("a revoked console token ends the Studio session", func(t *testing.T) {
		newStudioUpstream(t, fake)
		user, tokenToRevoke, org := userWithOrg(t, s, "studio-revoke@example.com", "studio-revoke")
		project, err := s.CreateProject(context.Background(), store.Actor{UserID: user.ID}, store.CreateProjectParams{
			OrganizationID: org.ID, Name: "revoke", Region: "local",
		})
		if err != nil {
			t.Fatalf("create the project: %v", err)
		}
		if _, err := s.SetProjectStatus(context.Background(), store.SystemActor, project.Ref, store.ProjectHealthy); err != nil {
			t.Fatalf("make the project healthy: %v", err)
		}

		cookie := openStudio(t, handler, project.Ref, tokenToRevoke)
		if rec := page(t, handler, project.Ref, "/", cookie); rec.Code != http.StatusOK {
			t.Fatalf("the session answered %d before the revoke: %s", rec.Code, rec.Body.String())
		}

		_, accessToken := tokenID(t, s, tokenToRevoke)
		if err := s.RevokeToken(context.Background(), store.SystemActor, accessToken.ID); err != nil {
			t.Fatalf("revoke the token: %v", err)
		}
		// The answer is cached for studioRecheckAfter; move past it.
		clock = clock.Add(studioRecheckAfter + time.Second)
		defer func() { clock = time.Now() }()

		if rec := page(t, handler, project.Ref, "/", cookie); rec.Code != http.StatusForbidden {
			t.Fatalf("the session answered %d after the revoke, want 403", rec.Code)
		}
	})

	t.Run("a user of another organization gets no ticket", func(t *testing.T) {
		_, _, outsiderToken := studioProject(t, s, "studio-outsider@example.com", "studio-outsider")
		rec := do(t, handler, http.MethodPost, "/platform/projects/"+ref+"/studio-ticket", outsiderToken, "")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("the ticket route answered %d for an outsider, want 404", rec.Code)
		}
	})

	t.Run("a project that is not healthy gets no ticket", func(t *testing.T) {
		user, creatingToken, org := userWithOrg(t, s, "studio-creating@example.com", "studio-creating")
		project, err := s.CreateProject(context.Background(), store.Actor{UserID: user.ID}, store.CreateProjectParams{
			OrganizationID: org.ID, Name: "creating", Region: "local",
		})
		if err != nil {
			t.Fatalf("create the project: %v", err)
		}
		rec := do(t, handler, http.MethodPost, "/platform/projects/"+project.Ref+"/studio-ticket", creatingToken, "")
		if rec.Code != http.StatusConflict {
			t.Fatalf("the ticket route answered %d for a project that is coming up, want 409", rec.Code)
		}
	})

	t.Run("a host that is not a Studio host is not proxied", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "http://example.com/", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET / on a foreign host answered %d, want 404", rec.Code)
		}
	})

	t.Run("the audit log records the hand-off without the ticket", func(t *testing.T) {
		answer := ticket(t, handler, ref, token)
		events, err := s.AllAuditEvents(context.Background())
		if err != nil {
			t.Fatalf("read the audit log: %v", err)
		}
		var actions []string
		for _, event := range events {
			actions = append(actions, event.Action)
			for _, value := range event.Details {
				if text, ok := value.(string); ok && text == answer.Ticket {
					t.Fatalf("the audit log holds the ticket in %s", event.Action)
				}
			}
		}
		for _, want := range []string{"studio.ticket_issued", "studio.signed_in"} {
			if !containsValue(actions, want) {
				t.Fatalf("the audit log has no %s: %v", want, actions)
			}
		}
	})
}

// TestStudioDomainInTests keeps the Studio host shape the brief decided on.
func TestStudioHostShape(t *testing.T) {
	a := &api{publicURL: publicURL{Scheme: "http", Domain: "sibilla.localhost", Port: 18000}}
	ref := "abcdefghijklmnopqrst"
	if got := a.studioHost(ref); got != ref+".studio.sibilla.localhost" {
		t.Fatalf("studioHost = %q", got)
	}
	if got := a.studioURL(ref, "ticket"); got != "http://"+ref+".studio.sibilla.localhost:18000"+studioEnterPath+"?ticket=ticket" {
		t.Fatalf("studioURL = %q", got)
	}
	// Hosts compare case-insensitively, so a browser that upper-cases one
	// still reaches its project.
	for host, want := range map[string]string{
		ref + ".studio.sibilla.localhost:18000":            ref,
		ref + ".studio.sibilla.localhost":                  ref,
		strings.ToUpper(ref) + ".STUDIO.sibilla.localhost": ref,
		"api.sibilla.localhost":                            "",
		"studio.sibilla.localhost":                         "",
		"ABCDEFGHIJKLMNOPQRST.studio.evil.test":            "",
	} {
		got, ok := a.studioRef(host)
		if got != want || ok != (want != "") {
			t.Fatalf("studioRef(%q) = %q, %v, want %q", host, got, ok, want)
		}
	}
}

func containsValue(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

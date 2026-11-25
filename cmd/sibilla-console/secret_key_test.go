package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// The secret key's one route: the three checks a write gets, the one key it
// answers, and that neither the key nor the list it came from reaches the log.

// realKeyList is the answer of GET /v1/projects/{ref}/api-keys?reveal=true as
// the platform API writes it: the legacy pair and the new pair.
const realKeyList = `[
	{"name":"anon","type":"legacy","api_key":"eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.anon","id":"anon",
	 "prefix":null,"inserted_at":"2026-11-24T10:00:00Z","updated_at":"2026-11-24T10:00:00Z"},
	{"name":"service_role","type":"legacy","api_key":"eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.service",
	 "id":"service_role","prefix":null,"secret_jwt_template":{"role":"service_role"},
	 "inserted_at":"2026-11-24T10:00:00Z","updated_at":"2026-11-24T10:00:00Z"},
	{"name":"default","type":"publishable","api_key":"sb_publishable_the_publishable_one","id":"0a0a0a0a-0000-8000-8000-000000000001",
	 "prefix":"sb_publishable_","inserted_at":"2026-11-24T10:00:00Z","updated_at":"2026-11-24T10:00:00Z"},
	{"name":"secret","type":"secret","api_key":"sb_secret_the_secret_one","id":"0a0a0a0a-0000-8000-8000-000000000002",
	 "prefix":"sb_secret_","secret_jwt_template":{"role":"service_role"},
	 "inserted_at":"2026-11-24T10:00:00Z","updated_at":"2026-11-24T10:00:00Z"}
]`

// secretKeyCall is the route's call, with the headers a page sends.
func secretKeyCall(b *browser, ref string) map[string]string {
	return map[string]string{"Origin": testOrigin, csrfHeader: b.csrf, "Content-Type": "application/json"}
}

func TestSecretKeyRoute(t *testing.T) {
	fake := newFakeAPI(t, "console@example.com", "a good password")
	handler, _, logs := consoleFor(t, fake)
	b := newBrowser(t, handler).signedIn("console@example.com", "a good password")
	ref := b.createProject("notes")
	fake.healthiest()
	fake.setKeys(realKeyList)
	path := "/_console/projects/" + ref + "/secret-key"

	t.Run("the answer is that key and nothing else of the list", func(t *testing.T) {
		rec := b.call(http.MethodPost, path, "", secretKeyCall(b, ref))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		var answer map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
			t.Fatalf("the answer is not JSON: %v", err)
		}
		if len(answer) != 1 || answer["api_key"] != "sb_secret_the_secret_one" {
			t.Fatalf("the answer is %s, want the secret key alone", rec.Body.String())
		}
		// The rest of the list is not in the body in any shape: not the
		// publishable key, not the legacy pair.
		for _, other := range []string{"sb_publishable_the_publishable_one", "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.service", "service_role"} {
			if strings.Contains(rec.Body.String(), other) {
				t.Fatalf("the answer holds %q:\n%s", other, rec.Body.String())
			}
		}
	})

	t.Run("the answer is no-store", func(t *testing.T) {
		rec := b.call(http.MethodPost, path, "", secretKeyCall(b, ref))
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("the answer has Cache-Control %q", got)
		}
	})

	t.Run("no forgery token is a 403 and reads nothing", func(t *testing.T) {
		before := len(fake.requests())
		headers := secretKeyCall(b, ref)
		delete(headers, csrfHeader)
		rec := b.call(http.MethodPost, path, "", headers)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "forgery token") {
			t.Fatalf("the refusal does not say why:\n%s", rec.Body.String())
		}
		if after := len(fake.requests()); after != before {
			t.Fatalf("a call without the forgery token reached the API")
		}
	})

	t.Run("another origin is a 403 and reads nothing", func(t *testing.T) {
		before := len(fake.requests())
		headers := secretKeyCall(b, ref)
		headers["Origin"] = "https://evil.example"
		rec := b.call(http.MethodPost, path, "", headers)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "console's own page") {
			t.Fatalf("the refusal does not say why:\n%s", rec.Body.String())
		}
		if after := len(fake.requests()); after != before {
			t.Fatalf("a call from another origin reached the API")
		}
	})

	t.Run("no session is a 401 and reads nothing", func(t *testing.T) {
		before := len(fake.requests())
		rec := newBrowser(t, handler).call(http.MethodPost, path, "", secretKeyCall(b, ref))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401: %s", rec.Code, rec.Body.String())
		}
		if after := len(fake.requests()); after != before {
			t.Fatalf("a call without a session reached the API")
		}
	})

	t.Run("a segment that is not a ref is a 404 and reads nothing", func(t *testing.T) {
		before := len(fake.requests())
		for _, bad := range []string{"short", strings.Repeat("A", 20), strings.Repeat("a", 21)} {
			rec := b.call(http.MethodPost, "/_console/projects/"+bad+"/secret-key", "", secretKeyCall(b, b.csrf))
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%q answered %d, want 404", bad, rec.Code)
			}
		}
		if after := len(fake.requests()); after != before {
			t.Fatalf("a path that is not a project's reached the API")
		}
	})

	t.Run("a project the API does not know is the API's 404", func(t *testing.T) {
		unknown := strings.Repeat("z", 20)
		rec := b.call(http.MethodPost, "/_console/projects/"+unknown+"/secret-key", "", secretKeyCall(b, b.csrf))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("a project that is not healthy is the API's 409", func(t *testing.T) {
		fake.mu.Lock()
		fake.projects[ref].Status = "COMING_UP"
		fake.mu.Unlock()
		defer fake.healthiest()
		rec := b.call(http.MethodPost, path, "", secretKeyCall(b, ref))
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("a list with no secret key in it is a 502, never an empty 200", func(t *testing.T) {
		fake.setKeys(`[{"name":"default","type":"publishable","api_key":"sb_publishable_x"}]`)
		defer fake.setKeys(realKeyList)
		rec := b.call(http.MethodPost, path, "", secretKeyCall(b, ref))
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("neither the key nor the list reaches the log", func(t *testing.T) {
		rec := b.call(http.MethodPost, path, "", secretKeyCall(b, ref))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		written := logs.String()
		if !strings.Contains(written, "POST "+path+" 200") {
			t.Fatalf("the route was not logged at all:\n%s", written)
		}
		for _, secret := range []string{"sb_secret_the_secret_one", "sb_publishable_the_publishable_one", "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9"} {
			if strings.Contains(written, secret) {
				t.Fatalf("the log holds %q:\n%s", secret, written)
			}
		}
	})
}

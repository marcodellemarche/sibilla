package main

import (
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The allow list, the forgery check, the origin check, the bounded bodies, the
// secret keys and the headers every answer carries.

// forwarded is the console's routes over the fake, signed in, with the ref of a
// healthy project of it.
func forwarded(t *testing.T) (*fakeAPI, http.Handler, *browser, string) {
	t.Helper()
	fake := newFakeAPI(t, "console@example.com", "a good password")
	handler, _, _ := consoleFor(t, fake)
	b := newBrowser(t, handler).signedIn("console@example.com", "a good password")
	ref := b.createProject("notes")
	fake.healthiest()
	return fake, handler, b, ref
}

func TestAllowList(t *testing.T) {
	fake, _, b, ref := forwarded(t)

	t.Run("the routes a page needs are forwarded", func(t *testing.T) {
		for _, call := range []struct {
			method string
			path   string
			body   any
		}{
			{http.MethodGet, "/api/v1/organizations", nil},
			{http.MethodGet, "/api/v1/projects", nil},
			{http.MethodPost, "/api/v1/projects", map[string]string{"name": "another", "organization_slug": "personal"}},
			{http.MethodGet, "/api/v1/projects/" + ref, nil},
			{http.MethodGet, "/api/platform/projects/" + ref + "/site", nil},
			{http.MethodGet, "/api/v1/projects/" + ref + "/config/auth", nil},
			{http.MethodPatch, "/api/v1/projects/" + ref + "/config/auth", map[string]string{"site_url": "https://app.example.test"}},
			{http.MethodGet, "/api/v1/projects/" + ref + "/secrets", nil},
			{http.MethodPost, "/api/v1/projects/" + ref + "/secrets", []map[string]string{{"name": "A_NAME", "value": "a value"}}},
			{http.MethodDelete, "/api/v1/projects/" + ref + "/secrets", []string{"A_NAME"}},
			{http.MethodGet, "/api/v1/projects/" + ref + "/functions", nil},
			{http.MethodGet, "/api/platform/projects/" + ref + "/app/env", nil},
			{http.MethodPut, "/api/platform/projects/" + ref + "/app/env", map[string]any{"set": map[string]string{"A_NAME": "a value"}, "unset": []string{}}},
			{http.MethodGet, "/api/platform/projects/" + ref + "/app/registry", nil},
			{http.MethodPut, "/api/platform/projects/" + ref + "/app/registry", map[string]string{"registry": "ghcr.io", "username": "me", "password": "p"}},
			{http.MethodDelete, "/api/platform/projects/" + ref + "/app/registry", nil},
			{http.MethodGet, "/api/platform/projects/" + ref + "/app/logs", nil},
		} {
			rec := b.json(call.method, call.path, call.body)
			if rec.Code < 200 || rec.Code >= 300 {
				t.Fatalf("%s %s = %d: %s", call.method, call.path, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("a delete of a project is forwarded", func(t *testing.T) {
		doomed := b.createProject("doomed")
		rec := b.json(http.MethodDelete, "/api/v1/projects/"+doomed, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("DELETE = %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("a path outside the list is refused and never reaches the API", func(t *testing.T) {
		for _, path := range []string{
			"/api/v1/profile",
			"/api/v1/organizations/personal",
			"/api/v1/projects/" + ref + "/config/auth/signing-keys",
			"/api/v1/projects/" + ref + "/database/query",
			"/api/v1/projects/" + ref + "/functions/hello",
			"/api/v1/projects/" + ref + "/functions/hello/body",
			"/api/platform/projects/" + ref + "/studio-ticket",
			"/api/platform/access-tokens/" + strings.Repeat("a", 8) + "-0000-4000-8000-000000000000",
			"/api/platform/access-tokens/not-a-uuid",
			"/api/platform/projects/" + ref + "/site/deploys",
			"/api/v1/projects/" + ref + "/api-keys/legacy",
			"/api/platform/projects/" + ref + "/site/domains/app.example.com/extra",
			"/api/platform/projects/" + ref + "/site/deploys/3",
			"/api/platform/projects/" + ref + "/app",
			"/api/platform/projects/" + ref + "/app/env/A_NAME",
			"/api/platform/projects/" + ref + "/app/logs/previous",
			"/api/",
			"/api",
		} {
			before := len(fake.requests())
			rec := b.json(http.MethodGet, path, nil)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("GET %s = %d, want 403", path, rec.Code)
			}
			if after := len(fake.requests()); after != before {
				t.Fatalf("GET %s reached the API", path)
			}
		}
	})

	t.Run("a method the path does not take is refused", func(t *testing.T) {
		for _, call := range []struct{ method, path string }{
			{http.MethodPost, "/api/v1/organizations"},
			{http.MethodDelete, "/api/v1/projects"},
			{http.MethodPost, "/api/v1/projects/" + ref + "/api-keys"},
			{http.MethodDelete, "/api/v1/projects/" + ref + "/config/auth"},
			{http.MethodPut, "/api/v1/projects/" + ref + "/secrets"},
			{http.MethodPost, "/api/v1/projects/" + ref + "/functions"},
			{http.MethodPut, "/api/v1/projects/" + ref + "/functions"},
			{http.MethodDelete, "/api/platform/projects/" + ref + "/site"},
			{http.MethodGet, "/api/platform/projects/" + ref + "/site/rollback"},
			{http.MethodDelete, "/api/platform/projects/" + ref + "/site/domains"},
			{http.MethodGet, "/api/platform/projects/" + ref + "/site/domains/app.example.com"},
			{http.MethodPost, "/api/platform/access-tokens/" + strings.Repeat("a", 8) + "-0000-4000-8000-000000000000"},
			{http.MethodDelete, "/api/platform/access-tokens"},
			{http.MethodPost, "/api/platform/projects/" + ref + "/app/env"},
			{http.MethodDelete, "/api/platform/projects/" + ref + "/app/env"},
			{http.MethodPost, "/api/platform/projects/" + ref + "/app/registry"},
			{http.MethodDelete, "/api/platform/projects/" + ref + "/app/logs"},
		} {
			rec := b.json(call.method, call.path, nil)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s %s = %d, want 403", call.method, call.path, rec.Code)
			}
			if !strings.Contains(rec.Body.String(), "does not take") && !strings.Contains(rec.Body.String(), "not one the console forwards") {
				t.Fatalf("%s %s says %q, which is not why", call.method, call.path, rec.Body.String())
			}
		}
	})

	t.Run("a token id of another shape is not a token's path", func(t *testing.T) {
		// The delete is the only route that takes an id, and the id has the shape
		// the API mints: anything else is refused before it reaches the API.
		for _, id := range []string{
			"not-a-uuid",
			"00000000000040008000000000000000",
			"00000000-0000-4000-8000-00000000000",
			"00000000-0000-4000-8000-0000000000000",
			"0000000A-0000-4000-8000-000000000000",
			"00000000-0000-4000-8000-00000000000g",
			"00000000-0000-4000-8000-000000000000/extra",
		} {
			before := len(fake.requests())
			rec := b.json(http.MethodDelete, "/api/platform/access-tokens/"+id, nil)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("DELETE with the id %q = %d, want 403", id, rec.Code)
			}
			if after := len(fake.requests()); after != before {
				t.Fatalf("the id %q reached the API", id)
			}
		}
		// The id the API mints is forwarded, so the shape is not a refusal of
		// every id.
		rec := b.json(http.MethodDelete, "/api/platform/access-tokens/"+fake.tokenID("console"), nil)
		if rec.Code == http.StatusForbidden {
			t.Fatalf("a real token id was refused: %s", rec.Body.String())
		}
	})

	t.Run("a ref that is not one is not a project's path", func(t *testing.T) {
		for _, path := range []string{
			"/api/v1/projects/short",
			"/api/v1/projects/" + strings.Repeat("A", 20),
			"/api/v1/projects/" + strings.Repeat("a", 21),
		} {
			if rec := b.json(http.MethodGet, path, nil); rec.Code != http.StatusForbidden {
				t.Fatalf("GET %s = %d, want 403", path, rec.Code)
			}
		}
	})
}

func TestBackendRoutes(t *testing.T) {
	fake, _, b, ref := forwarded(t)
	path := "/api/platform/projects/" + ref + "/backend"

	t.Run("a removal is forwarded with the name and the choice to lose the data", func(t *testing.T) {
		rec := b.json(http.MethodDelete, path, map[string]any{"name": "notes", "without_copy": true})
		if rec.Code != http.StatusAccepted {
			t.Fatalf("DELETE = %d: %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), `"PAUSING"`) {
			t.Fatalf("the answer is not the project removing its backend: %s", rec.Body.String())
		}
		calls := fake.backendCallsMade()
		if want := `DELETE {"name":"notes","without_copy":true}`; len(calls) != 1 || calls[0] != want {
			t.Fatalf("the API got %q, want [%q]", calls, want)
		}
	})

	t.Run("an add is forwarded, and the API's refusal comes back as it is", func(t *testing.T) {
		rec := b.json(http.MethodPost, path, nil)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "is PAUSING") {
			t.Fatalf("POST on a project losing its backend = %d: %s", rec.Code, rec.Body.String())
		}
		fake.mu.Lock()
		fake.projects[ref].Status = "INACTIVE"
		fake.mu.Unlock()
		rec = b.json(http.MethodPost, path, nil)
		if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"COMING_UP"`) {
			t.Fatalf("POST = %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("no other method and no longer path reach the API", func(t *testing.T) {
		for _, call := range []struct{ method, path string }{
			{http.MethodGet, path},
			{http.MethodPut, path},
			{http.MethodPatch, path},
			{http.MethodPost, path + "/extra"},
			{http.MethodDelete, "/api/platform/projects/short/backend"},
		} {
			before := len(fake.requests())
			rec := b.json(call.method, call.path, nil)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s %s = %d, want 403", call.method, call.path, rec.Code)
			}
			if after := len(fake.requests()); after != before {
				t.Fatalf("%s %s reached the API", call.method, call.path)
			}
		}
	})

	t.Run("a write without the forgery token is refused", func(t *testing.T) {
		before := len(fake.requests())
		rec := b.call(http.MethodPost, path, "", map[string]string{"Origin": testOrigin})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("POST without the token = %d, want 403", rec.Code)
		}
		if after := len(fake.requests()); after != before {
			t.Fatal("the add without a token reached the API")
		}
	})
}

func TestEscapedPath(t *testing.T) {
	fake, _, b, ref := forwarded(t)

	t.Run("a percent escape anywhere is refused", func(t *testing.T) {
		for _, path := range []string{
			"/api/v1/projects/" + ref + "%2Fapi-keys",
			"/api/v1/projects/" + ref + "/api%2Dkeys",
			"/api/v1/%70rojects",
			"/api/v1/projects/" + ref + "%00",
		} {
			rec := b.call(http.MethodGet, path, "", nil)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("GET %s = %d, want 403", path, rec.Code)
			}
		}
	})

	t.Run("the escaped path is what the list is checked against", func(t *testing.T) {
		// Go decodes %2f into "/" before the handler runs, so a list checked
		// against URL.Path would let this through as .../{ref}/secrets.
		before := len(fake.requests())
		rec := b.call(http.MethodGet, "/api/v1/projects/"+ref+"%2Fsecrets", "", nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
		}
		if after := len(fake.requests()); after != before {
			t.Fatalf("the escaped path reached the API")
		}
	})

	t.Run("a dot segment, a backslash and a control character are refused", func(t *testing.T) {
		for _, path := range []string{
			"/api/v1/projects/../v1/projects",
			"/api/v1/projects/./" + ref,
			"/api/v1/projects/..%5C" + ref,
			"/api/v1/projects/" + ref + "/%09api-keys",
			"/api/v1//projects",
		} {
			if rec := b.call(http.MethodGet, path, "", nil); rec.Code != http.StatusForbidden {
				t.Fatalf("GET %s = %d, want 403", path, rec.Code)
			}
		}
	})
}

func TestForwardedRequest(t *testing.T) {
	fake, _, b, ref := forwarded(t)

	t.Run("the session's token is what the API is called with", func(t *testing.T) {
		b.json(http.MethodGet, "/api/v1/projects", nil)
		last := fake.lastRequest()
		if !strings.HasPrefix(last.header.Get("Authorization"), "Bearer sbp_") {
			t.Fatalf("the API was called with %q", last.header.Get("Authorization"))
		}
	})

	t.Run("no cookie goes to the API", func(t *testing.T) {
		b.json(http.MethodGet, "/api/v1/projects", nil)
		if cookie := fake.lastRequest().header.Get("Cookie"); cookie != "" {
			t.Fatalf("the API was sent the cookie %q", cookie)
		}
	})

	t.Run("only the keys' reveal survives in the query", func(t *testing.T) {
		b.json(http.MethodGet, "/api/v1/projects/"+ref+"/api-keys?reveal=true&secret=1", nil)
		if got := fake.lastRequest().query; got != "reveal=true" {
			t.Fatalf("the API was asked with the query %q", got)
		}
		b.json(http.MethodGet, "/api/v1/projects?select=*&limit=1", nil)
		if got := fake.lastRequest().query; got != "" {
			t.Fatalf("a list route was asked with the query %q", got)
		}
		b.json(http.MethodGet, "/api/v1/projects/"+ref+"/api-keys?reveal=false", nil)
		if got := fake.lastRequest().query; got != "" {
			t.Fatalf("reveal=false was forwarded as %q", got)
		}
	})

	t.Run("only the logs' tail and previous survive, each in its own shape", func(t *testing.T) {
		logs := "/api/platform/projects/" + ref + "/app/logs"
		for query, want := range map[string]string{
			"tail=200&previous=true":              "tail=200&previous=true",
			"previous=false&tail=1000":            "previous=false&tail=1000",
			"tail=200&previous=true&since=1h":     "tail=200&previous=true",
			"tail=0&previous=maybe":               "",
			"tail=10000":                          "",
			"tail=-1":                             "",
			"tail=20&tail=30":                     "tail=20",
			"reveal=true":                         "",
			"tail=200%26container%3Dother":        "",
			"previous=true&previous=false&tail=5": "previous=true&tail=5",
		} {
			b.json(http.MethodGet, logs+"?"+query, nil)
			if got := fake.lastRequest().query; got != want {
				t.Fatalf("?%s was forwarded as %q, want %q", query, got, want)
			}
		}
		b.json(http.MethodGet, "/api/platform/projects/"+ref+"/app/env?tail=200", nil)
		if got := fake.lastRequest().query; got != "" {
			t.Fatalf("the variables were asked with the query %q", got)
		}
	})

	t.Run("the logs come back as the plain text the API wrote", func(t *testing.T) {
		rec := b.json(http.MethodGet, "/api/platform/projects/"+ref+"/app/logs?tail=200&previous=false", nil)
		if rec.Code != http.StatusOK || rec.Body.String() != "listening on :3000\n" {
			t.Fatalf("the logs answered %d %q", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Content-Type"); got != "text/plain" {
			t.Fatalf("the logs have Content-Type %q", got)
		}
	})

	t.Run("the answer's content type comes back and nothing else of its headers", func(t *testing.T) {
		rec := b.json(http.MethodGet, "/api/v1/projects", nil)
		if got := rec.Header().Get("Content-Type"); got != "application/json" {
			t.Fatalf("the answer has Content-Type %q", got)
		}
		if got := rec.Header().Get("Set-Cookie"); got != "" {
			t.Fatalf("the API's cookie came back: %q", got)
		}
		if got := rec.Header().Get("X-Internal"); got != "" {
			t.Fatalf("a header of the API's answer came back: %q", got)
		}
	})
}

func TestSecretKeys(t *testing.T) {
	fake, _, b, ref := forwarded(t)

	t.Run("the secret keys are taken out and the publishable one stays", func(t *testing.T) {
		fake.setKeys(`[
			{"name":"anon","type":"legacy","api_key":"eyJhbGciOiJIUzI1NiJ9.anon"},
			{"name":"service_role","type":"legacy","api_key":"eyJhbGciOiJIUzI1NiJ9.secret","secret_jwt_template":{"role":"service_role"}},
			{"name":"default","type":"publishable","api_key":"sb_publishable_kept"},
			{"name":"secret","type":"secret","api_key":"sb_secret_dropped"}
		]`)
		rec := b.json(http.MethodGet, "/api/v1/projects/"+ref+"/api-keys?reveal=true", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		for _, secret := range []string{"sb_secret_dropped", "eyJhbGciOiJIUzI1NiJ9.secret"} {
			if strings.Contains(body, secret) {
				t.Fatalf("the answer holds %q:\n%s", secret, body)
			}
		}
		if !strings.Contains(body, "sb_publishable_kept") {
			t.Fatalf("the answer lost the publishable key:\n%s", body)
		}
		if !strings.Contains(body, "eyJhbGciOiJIUzI1NiJ9.anon") {
			t.Fatalf("the answer lost the anon key:\n%s", body)
		}
	})

	t.Run("a key type the console does not know never reaches the browser", func(t *testing.T) {
		// The list is an allow list: a type the API grows later is not a
		// publishable key, so it is dropped like the secret one.
		fake.setKeys(`[
			{"name":"default","type":"publishable","api_key":"sb_publishable_kept"},
			{"name":"future","type":"some-new-kind","api_key":"sb_future_dropped"},
			{"name":"anon","type":"secret","api_key":"sb_secret_named_anon"}
		]`)
		rec := b.json(http.MethodGet, "/api/v1/projects/"+ref+"/api-keys?reveal=true", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "sb_future_dropped") {
			t.Fatalf("a key of an unknown type came back:\n%s", rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "sb_secret_named_anon") {
			t.Fatalf("a secret key came back for its name:\n%s", rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "sb_publishable_kept") {
			t.Fatalf("the publishable key is gone:\n%s", rec.Body.String())
		}
	})

	t.Run("an element with no name or no type is a 502", func(t *testing.T) {
		for _, answer := range []string{
			`[{"type":"publishable","api_key":"sb_publishable_x"}]`,
			`[{"name":"default","api_key":"sb_publishable_x"}]`,
			`[{"name":"","type":"publishable","api_key":"sb_publishable_x"}]`,
		} {
			fake.setKeys(answer)
			rec := b.json(http.MethodGet, "/api/v1/projects/"+ref+"/api-keys?reveal=true", nil)
			if rec.Code != http.StatusBadGateway {
				t.Fatalf("%s answered %d, want 502", answer, rec.Code)
			}
		}
		fake.setKeys("")
	})

	t.Run("a body that is not the list is a 502, never passed through", func(t *testing.T) {
		for _, answer := range []string{
			`{"message":"not a list"}`,
			`"a string"`,
			`not json at all`,
			`[{"name":"default","type":"publishable"},]`,
		} {
			fake.setKeys(answer)
			rec := b.json(http.MethodGet, "/api/v1/projects/"+ref+"/api-keys?reveal=true", nil)
			if rec.Code != http.StatusBadGateway {
				t.Fatalf("%s answered %d, want 502", answer, rec.Code)
			}
			if strings.Contains(rec.Body.String(), answer) {
				t.Fatalf("the answer passed through:\n%s", rec.Body.String())
			}
		}
		fake.setKeys("")
	})
}

func TestWriteProtection(t *testing.T) {
	fake, _, b, ref := forwarded(t)

	t.Run("a write without the forgery token is refused", func(t *testing.T) {
		before := len(fake.requests())
		rec := b.call(http.MethodPost, "/api/v1/projects", `{"name":"sneaky","organization_slug":"personal"}`,
			map[string]string{"Content-Type": "application/json", "Origin": testOrigin})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "forgery token") {
			t.Fatalf("the refusal does not say why:\n%s", rec.Body.String())
		}
		if after := len(fake.requests()); after != before {
			t.Fatalf("a refused write reached the API")
		}
	})

	t.Run("a write with another session's token is refused", func(t *testing.T) {
		other := newBrowser(t, consoleHandler(t, fake)).signedIn("console@example.com", "a good password")
		rec := b.call(http.MethodPost, "/api/v1/projects", `{"name":"sneaky","organization_slug":"personal"}`, map[string]string{
			"Content-Type": "application/json",
			"Origin":       testOrigin,
			csrfHeader:     other.csrf,
		})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})

	t.Run("a write from another origin is refused, token or not", func(t *testing.T) {
		rec := b.call(http.MethodPost, "/api/v1/projects", `{"name":"sneaky","organization_slug":"personal"}`, map[string]string{
			"Content-Type": "application/json",
			"Origin":       "https://evil.example",
			csrfHeader:     b.csrf,
		})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "console's own page") {
			t.Fatalf("the refusal does not say why:\n%s", rec.Body.String())
		}
	})

	t.Run("a write with no origin at all is refused", func(t *testing.T) {
		rec := b.call(http.MethodPost, "/api/v1/projects", `{"name":"sneaky","organization_slug":"personal"}`,
			map[string]string{"Content-Type": "application/json", csrfHeader: b.csrf})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})

	t.Run("a delete is a write too", func(t *testing.T) {
		rec := b.call(http.MethodDelete, "/api/v1/projects/"+ref, "", map[string]string{"Origin": testOrigin})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})

	t.Run("a read needs neither the token nor the origin", func(t *testing.T) {
		rec := b.call(http.MethodGet, "/api/v1/projects", "", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
	})
}

func TestForwardedBodies(t *testing.T) {
	_, _, b, ref := forwarded(t)

	t.Run("a request body over 64 KiB is refused", func(t *testing.T) {
		huge := `{"name":"` + strings.Repeat("a", maxAPIRequest) + `","organization_slug":"personal"}`
		rec := b.call(http.MethodPost, "/api/v1/projects", huge,
			map[string]string{"Content-Type": "application/json", "Origin": testOrigin, csrfHeader: b.csrf})
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("status = %d, want 413", rec.Code)
		}
	})

	t.Run("a request body just under the limit is forwarded", func(t *testing.T) {
		name := strings.Repeat("b", maxAPIRequest-64)
		rec := b.call(http.MethodPost, "/api/v1/projects",
			`{"name":"`+name+`","organization_slug":"personal"}`,
			map[string]string{"Content-Type": "application/json", "Origin": testOrigin, csrfHeader: b.csrf})
		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("an answer over 4 MiB is a 502", func(t *testing.T) {
		fake := newFakeAPI(t, "console@example.com", "a good password")
		fake.hugeAnswer = true
		handler, _, _ := consoleFor(t, fake)
		big := newBrowser(t, handler).signedIn("console@example.com", "a good password")
		rec := big.json(http.MethodGet, "/api/v1/projects", nil)
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "4 MiB") {
			t.Fatalf("the refusal does not say why:\n%s", rec.Body.String())
		}
		_ = ref
	})
}

func TestUnauthorizedEndsTheSession(t *testing.T) {
	fake, _, b, _ := forwarded(t)

	t.Run("a 401 of the API ends the session and clears the cookie", func(t *testing.T) {
		fake.revokeAll()
		rec := b.json(http.MethodGet, "/api/v1/projects", nil)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401: %s", rec.Code, rec.Body.String())
		}
		if b.jar[sessionCookie] != "" {
			t.Fatalf("the session cookie survives a 401")
		}
		if after := b.get("/_console/session"); after.Code != http.StatusUnauthorized {
			t.Fatalf("the session route answered %d after a 401", after.Code)
		}
	})
}

func TestNoSessionNoAPI(t *testing.T) {
	fake, handler, _, _ := forwarded(t)

	t.Run("an API call without a session is a 401 and never reaches the API", func(t *testing.T) {
		before := len(fake.requests())
		rec := newBrowser(t, handler).json(http.MethodGet, "/api/v1/projects", nil)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
		if after := len(fake.requests()); after != before {
			t.Fatalf("a call without a session reached the API")
		}
	})
}

func TestHeaders(t *testing.T) {
	_, _, b, ref := forwarded(t)

	answers := []struct {
		name string
		rec  *httptest.ResponseRecorder
	}{
		{"the application's entry point", b.get("/projects")},
		{"a page that keeps its template", b.get("/projects/" + ref + "/site")},
		{"a static file", b.get("/static/tokens.css")},
		{"a refusal of the allow list", b.json(http.MethodGet, "/api/v1/profile", nil)},
		{"a refusal of a write", b.call(http.MethodPost, "/api/v1/projects", "", nil)},
		{"a health check", b.get("/healthz")},
		{"a redirect of a replaced page", b.get("/organizations")},
		{"an unknown path", b.get("/nowhere")},
		{"a 404 of the API", b.json(http.MethodGet, "/api/v1/projects/"+strings.Repeat("z", 20), nil)},
	}

	for _, answer := range answers {
		t.Run(answer.name+" carries the headers", func(t *testing.T) {
			header := answer.rec.Header()
			policy := header.Get("Content-Security-Policy")
			for _, directive := range []string{
				"default-src 'self'",
				"frame-src https://*.studio.sibilla.localhost:18443 https://console.sibilla.localhost:18443/_console/mail-preview;",
				"frame-ancestors 'none'",
				"base-uri 'none'",
				"form-action 'self'",
				"object-src 'none'",
			} {
				if !strings.Contains(policy, directive) {
					t.Fatalf("the policy is %q, with no %q", policy, directive)
				}
			}
			for _, forbidden := range []string{"unsafe-inline", "unsafe-eval"} {
				if strings.Contains(policy, forbidden) {
					t.Fatalf("the policy holds %q", forbidden)
				}
			}
			if got := header.Get("X-Frame-Options"); got != "DENY" {
				t.Fatalf("X-Frame-Options is %q", got)
			}
			if got := header.Get("X-Content-Type-Options"); got != "nosniff" {
				t.Fatalf("X-Content-Type-Options is %q", got)
			}
			if got := header.Get("Referrer-Policy"); got != "no-referrer" {
				t.Fatalf("Referrer-Policy is %q", got)
			}
		})
	}
}

func TestAssets(t *testing.T) {
	_, handler, b, _ := forwarded(t)

	t.Run("an asset is served with the immutable cache and its own type", func(t *testing.T) {
		name := assetName(t, handler)
		rec := b.get("/assets/" + name)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /assets/%s = %d", name, rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
			t.Fatalf("the asset has Cache-Control %q", got)
		}
		if got := rec.Header().Get("Content-Type"); got != "text/javascript; charset=utf-8" {
			t.Fatalf("the asset has Content-Type %q", got)
		}
	})

	t.Run("the compressed copy is served when it is asked for", func(t *testing.T) {
		name := assetName(t, handler)
		req := httptest.NewRequest(http.MethodGet, "/assets/"+name, nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := newBrowser(t, handler).do(req)
		if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
			t.Fatalf("a gzip request got Content-Encoding %q", got)
		}
		if got := rec.Header().Get("Vary"); got != "Accept-Encoding" {
			t.Fatalf("the answer has Vary %q", got)
		}

		plain := b.get("/assets/" + name)
		if got := plain.Header().Get("Content-Encoding"); got != "" {
			t.Fatalf("a request without gzip got %q", got)
		}
	})

	t.Run("a request that refuses gzip gets the plain copy", func(t *testing.T) {
		name := assetName(t, handler)
		for _, encoding := range []string{"gzip;q=0", "gzip;q=0, identity", "gzip; q=0.0", "identity, gzip; q=0.000"} {
			req := httptest.NewRequest(http.MethodGet, "/assets/"+name, nil)
			req.Header.Set("Accept-Encoding", encoding)
			rec := newBrowser(t, handler).do(req)
			if got := rec.Header().Get("Content-Encoding"); got != "" {
				t.Fatalf("%q got Content-Encoding %q", encoding, got)
			}
		}
	})

	t.Run("a q above zero is taken, not read as a refusal", func(t *testing.T) {
		name := assetName(t, handler)
		for _, encoding := range []string{"gzip;q=0.5", "gzip; q=0.001", "gzip", "gzip;q=1", "deflate, gzip;q=0.5"} {
			req := httptest.NewRequest(http.MethodGet, "/assets/"+name, nil)
			req.Header.Set("Accept-Encoding", encoding)
			rec := newBrowser(t, handler).do(req)
			if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
				t.Fatalf("%q got Content-Encoding %q, want gzip", encoding, got)
			}
		}
	})

	t.Run("a name that is not an asset of the build is a 404", func(t *testing.T) {
		for _, name := range []string{"..%2Findex.html", "index.html", "nothing.js", "index.js/../index.html", "..%5Cindex.html"} {
			if rec := b.get("/assets/" + name); rec.Code != http.StatusNotFound {
				t.Fatalf("GET /assets/%s = %d, want 404", name, rec.Code)
			}
		}
	})
}

// assetName is the JavaScript file the fixture's entry point loads.
func assetName(t *testing.T, handler http.Handler) string {
	t.Helper()
	body := newBrowser(t, handler).get("/projects").Body.String()
	const marker = `src="/assets/`
	start := strings.Index(body, marker)
	if start < 0 {
		t.Fatalf("the entry point loads no asset:\n%s", body)
	}
	rest := body[start+len(marker):]
	return rest[:strings.Index(rest, `"`)]
}

func TestConsoleURLDecidesThePolicy(t *testing.T) {
	fake := newFakeAPI(t, "console@example.com", "a good password")
	srv, err := newServer(newClient(fake.server.URL), newSessionStore(0), log.New(io.Discard, "", 0), nil, "https://console.sibilla.example.com", "")
	if err != nil {
		t.Fatalf("build the console: %v", err)
	}
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	policy := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(policy, "frame-src https://*.studio.sibilla.example.com https://console.sibilla.example.com/_console/mail-preview;") {
		t.Fatalf("a platform without a port gets the policy %q", policy)
	}
}

// The domain routes take a host in the path, and only a host's shape passes.
func TestAllowListTakesADomainsHost(t *testing.T) {
	ref := strings.Repeat("a", 20)
	base := "/api/platform/projects/" + ref + "/site/domains"
	for _, call := range []struct{ method, path string }{
		{http.MethodGet, base},
		{http.MethodPost, base},
		{http.MethodDelete, base + "/app.example.com"},
		{http.MethodDelete, base + "/app-1.localhost"},
	} {
		if problem := apiPathProblem(call.method, call.path); problem != "" {
			t.Errorf("%s %s is refused: %s", call.method, call.path, problem)
		}
	}
	for _, path := range []string{
		base + "/App.example.com",
		base + "/-app.example.com",
		base + "/app.example.com.",
		base + "/..",
		base + "/app%2fexample.com",
		base + "/" + strings.Repeat("a", 254),
	} {
		if problem := apiPathProblem(http.MethodDelete, path); problem == "" {
			t.Errorf("DELETE %s is forwarded", path)
		}
	}
}

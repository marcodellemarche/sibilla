package main

import (
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeAPI is the platform API the console tests run against: enough of it to
// sign in, list and create projects and tokens, and to refuse what it should.
type fakeAPI struct {
	mu       sync.Mutex
	password string
	email    string
	// tokens is every token the fake issued, by plaintext.
	tokens map[string]*fakeToken
	// projects is the project list, by ref.
	projects map[string]*project
	// revoked records the revoke calls, so a test can prove one happened.
	revoked []string
	// failNext makes the next request to a path answer with a status and a
	// message, for the error paths.
	failNext map[string]fakeFailure
	// server is the httptest server the console talks to.
	server *httptest.Server
}

type fakeToken struct {
	id      string
	name    string
	expires *time.Time
	revoked bool
}

type fakeFailure struct {
	status  int
	message string
}

func newFakeAPI(t *testing.T, email, password string) *fakeAPI {
	t.Helper()
	fake := &fakeAPI{
		email:    email,
		password: password,
		tokens:   map[string]*fakeToken{},
		projects: map[string]*project{},
		failNext: map[string]fakeFailure{},
	}
	fake.server = httptest.NewServer(http.HandlerFunc(fake.serve))
	t.Cleanup(fake.server.Close)
	return fake
}

// issue adds a token the fake knows about and returns its plaintext.
func (f *fakeAPI) issue(name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	plaintext := "sbp_" + strings.Repeat(name, 1) + strings.Repeat("0", 40-len(name))
	id := "token-" + name
	f.tokens[plaintext] = &fakeToken{id: id, name: name}
	return plaintext
}

// userOf resolves a bearer token to its plaintext, refusing unknown and
// revoked ones.
func (f *fakeAPI) userOf(r *http.Request) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	header := r.Header.Get("Authorization")
	token := strings.TrimPrefix(header, "Bearer ")
	known, ok := f.tokens[token]
	if !ok || known.revoked {
		return "", false
	}
	if known.expires != nil && !known.expires.After(time.Now()) {
		return "", false
	}
	return token, true
}

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	if failure, ok := f.failNext[r.Method+" "+r.URL.Path]; ok {
		delete(f.failNext, r.Method+" "+r.URL.Path)
		f.mu.Unlock()
		writeFakeError(w, failure.status, failure.message)
		return
	}
	f.mu.Unlock()

	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/platform/sign-in":
		f.serveSignIn(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/platform/sign-out":
		token, ok := f.userOf(r)
		if !ok {
			writeFakeError(w, http.StatusUnauthorized, "the access token is not valid")
			return
		}
		f.mu.Lock()
		f.tokens[token].revoked = true
		f.revoked = append(f.revoked, token)
		f.mu.Unlock()
		writeFakeJSON(w, http.StatusOK, map[string]string{"message": "signed out"})
	case r.URL.Path == "/v1/organizations":
		if _, ok := f.userOf(r); !ok {
			writeFakeError(w, http.StatusUnauthorized, "the access token is not valid")
			return
		}
		writeFakeJSON(w, http.StatusOK, []organization{{ID: "personal", Name: "Personal"}})
	case r.URL.Path == "/v1/projects" && r.Method == http.MethodGet:
		if _, ok := f.userOf(r); !ok {
			writeFakeError(w, http.StatusUnauthorized, "the access token is not valid")
			return
		}
		f.mu.Lock()
		list := make([]project, 0, len(f.projects))
		for _, p := range f.projects {
			list = append(list, *p)
		}
		f.mu.Unlock()
		writeFakeJSON(w, http.StatusOK, list)
	case r.URL.Path == "/v1/projects" && r.Method == http.MethodPost:
		if _, ok := f.userOf(r); !ok {
			writeFakeError(w, http.StatusUnauthorized, "the access token is not valid")
			return
		}
		var body struct {
			Name             string `json:"name"`
			OrganizationSlug string `json:"organization_slug"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		ref := "ref" + strings.Repeat("a", 17)
		created := &project{Ref: ref, Name: body.Name, Status: "COMING_UP", OrganizationSlug: body.OrganizationSlug}
		f.mu.Lock()
		f.projects[ref] = created
		f.mu.Unlock()
		writeFakeJSON(w, http.StatusCreated, created)
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/platform/projects/") &&
		strings.HasSuffix(r.URL.Path, "/studio-ticket"):
		if _, ok := f.userOf(r); !ok {
			writeFakeError(w, http.StatusUnauthorized, "the access token is not valid")
			return
		}
		ref := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/platform/projects/"), "/studio-ticket")
		f.mu.Lock()
		_, ok := f.projects[ref]
		f.mu.Unlock()
		if !ok {
			writeFakeError(w, http.StatusNotFound, "project not found")
			return
		}
		writeFakeJSON(w, http.StatusOK, map[string]string{
			"ticket": "ticket-for-" + ref,
			"url":    "http://" + ref + ".studio.sibilla.localhost:18000/_sibilla/enter?ticket=ticket-for-" + ref,
		})
	case strings.HasPrefix(r.URL.Path, "/v1/projects/") && strings.HasSuffix(r.URL.Path, "/api-keys"):
		if _, ok := f.userOf(r); !ok {
			writeFakeError(w, http.StatusUnauthorized, "the access token is not valid")
			return
		}
		ref := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/projects/"), "/api-keys")
		f.mu.Lock()
		known, ok := f.projects[ref]
		f.mu.Unlock()
		if !ok {
			writeFakeError(w, http.StatusNotFound, "project not found")
			return
		}
		if known.Status != "ACTIVE_HEALTHY" {
			writeFakeError(w, http.StatusConflict, "project "+ref+" is COMING_UP, its keys are not ready")
			return
		}
		writeFakeJSON(w, http.StatusOK, []map[string]any{
			{"name": "default", "type": "publishable", "api_key": "sb_publishable_test"},
		})
	case strings.HasPrefix(r.URL.Path, "/v1/projects/"):
		if _, ok := f.userOf(r); !ok {
			writeFakeError(w, http.StatusUnauthorized, "the access token is not valid")
			return
		}
		ref := strings.TrimPrefix(r.URL.Path, "/v1/projects/")
		f.mu.Lock()
		known, ok := f.projects[ref]
		if ok && r.Method == http.MethodDelete {
			delete(f.projects, ref)
		}
		f.mu.Unlock()
		if !ok {
			writeFakeError(w, http.StatusNotFound, "project not found")
			return
		}
		if r.Method == http.MethodDelete {
			writeFakeJSON(w, http.StatusOK, map[string]string{"ref": ref})
			return
		}
		writeFakeJSON(w, http.StatusOK, known)
	case r.URL.Path == "/platform/access-tokens" && r.Method == http.MethodGet:
		if _, ok := f.userOf(r); !ok {
			writeFakeError(w, http.StatusUnauthorized, "the access token is not valid")
			return
		}
		f.mu.Lock()
		list := make([]accessToken, 0, len(f.tokens))
		for _, token := range f.tokens {
			list = append(list, accessToken{ID: token.id, Name: token.name, CreatedAt: time.Now()})
		}
		f.mu.Unlock()
		writeFakeJSON(w, http.StatusOK, list)
	case r.URL.Path == "/platform/access-tokens" && r.Method == http.MethodPost:
		if _, ok := f.userOf(r); !ok {
			writeFakeError(w, http.StatusUnauthorized, "the access token is not valid")
			return
		}
		var body struct {
			Name string `json:"name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		plaintext := f.issue(body.Name)
		f.mu.Lock()
		token := f.tokens[plaintext]
		f.mu.Unlock()
		writeFakeJSON(w, http.StatusCreated, map[string]any{
			"id": token.id, "name": token.name, "created_at": time.Now(), "access_token": plaintext,
		})
	case strings.HasPrefix(r.URL.Path, "/platform/access-tokens/") && r.Method == http.MethodDelete:
		if _, ok := f.userOf(r); !ok {
			writeFakeError(w, http.StatusUnauthorized, "the access token is not valid")
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/platform/access-tokens/")
		f.mu.Lock()
		found := false
		for _, token := range f.tokens {
			if token.id == id {
				token.revoked = true
				f.revoked = append(f.revoked, id)
				found = true
			}
		}
		f.mu.Unlock()
		if !found {
			writeFakeError(w, http.StatusNotFound, "access token not found")
			return
		}
		writeFakeJSON(w, http.StatusOK, map[string]string{"message": "revoked"})
	default:
		writeFakeError(w, http.StatusNotFound, "no such route")
	}
}

func (f *fakeAPI) serveSignIn(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if !strings.EqualFold(body.Email, f.email) || body.Password != f.password {
		writeFakeError(w, http.StatusUnauthorized, "the email or the password is not correct")
		return
	}
	plaintext := f.issue("console")
	expiry := time.Now().Add(12 * time.Hour)
	f.mu.Lock()
	f.tokens[plaintext].expires = &expiry
	f.mu.Unlock()
	writeFakeJSON(w, http.StatusOK, map[string]any{
		"access_token": plaintext,
		"token_name":   "console",
		"expires_at":   expiry,
		"user":         map[string]string{"id": "user-1", "email": f.email},
	})
}

func writeFakeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeFakeError(w http.ResponseWriter, status int, message string) {
	writeFakeJSON(w, status, map[string]string{"message": message})
}

// consoleFor builds a console server over the fake API, with a log buffer the
// tests can read.
func consoleFor(t *testing.T, fake *fakeAPI) (http.Handler, *sessionStore, *syncBuffer) {
	t.Helper()
	logs := &syncBuffer{}
	sessions := newSessionStore(time.Hour)
	srv, err := newServer(newClient(fake.server.URL), sessions, log.New(logs, "", 0), nil, "http://console.sibilla.localhost:18000")
	if err != nil {
		t.Fatalf("build the console: %v", err)
	}
	return srv.routes(), sessions, logs
}

// syncBuffer is a concurrency-safe log sink.
type syncBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// browser is a client with a cookie jar, the way a browser behaves.
type browser struct {
	t       *testing.T
	handler http.Handler
	jar     map[string]string
}

func newBrowser(t *testing.T, handler http.Handler) *browser {
	return &browser{t: t, handler: handler, jar: map[string]string{}}
}

// get runs a GET and returns the response, following no redirect.
func (b *browser) get(path string) *httptest.ResponseRecorder {
	b.t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	return b.do(req)
}

// post runs a form POST with the jar's cookies.
func (b *browser) post(path string, form url.Values) *httptest.ResponseRecorder {
	b.t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return b.do(req)
}

func (b *browser) do(req *http.Request) *httptest.ResponseRecorder {
	b.t.Helper()
	for name, value := range b.jar {
		req.AddCookie(&http.Cookie{Name: name, Value: value})
	}
	rec := httptest.NewRecorder()
	b.handler.ServeHTTP(rec, req)
	for _, cookie := range rec.Result().Cookies() {
		if cookie.MaxAge < 0 || cookie.Value == "" {
			delete(b.jar, cookie.Name)
			continue
		}
		b.jar[cookie.Name] = cookie.Value
	}
	return rec
}

// csrfFrom reads the forgery token out of a page's forms.
func csrfFrom(t *testing.T, body string) string {
	t.Helper()
	const marker = `name="csrf" value="`
	start := strings.Index(body, marker)
	if start < 0 {
		t.Fatalf("the page carries no forgery token:\n%s", body)
	}
	rest := body[start+len(marker):]
	end := strings.Index(rest, `"`)
	if end < 0 {
		t.Fatalf("the forgery token is not quoted:\n%s", body)
	}
	return rest[:end]
}

// signIn signs the browser in through the form and returns the page it lands
// on.
func (b *browser) signIn(email, password string) *httptest.ResponseRecorder {
	b.t.Helper()
	form := b.get("/sign-in")
	if form.Code != http.StatusOK {
		b.t.Fatalf("GET /sign-in = %d", form.Code)
	}
	csrf := csrfFrom(b.t, form.Body.String())
	rec := b.post("/sign-in", url.Values{"csrf": {csrf}, "email": {email}, "password": {password}})
	return rec
}

package main

import (
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// testConsoleURL is the console's own public URL in the tests: the shape a real
// one has, on the port the local environment serves it on.
const testConsoleURL = "https://console.sibilla.localhost:18443"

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
	// sites is each project's site, by ref.
	sites map[string]*site
	// paths is the escaped path of every request the fake received, so a test
	// can prove a ref is escaped.
	paths []string
	// rollbacks is every rollback the fake was asked for, in order.
	rollbacks []fakeRollback
	// rollbackFailures makes the next rollback answer with a status and a
	// message, or with no answer at all when status is zero.
	rollbackFailures []fakeFailure
	// rollbackAnswers makes the next rollback answer 200 with this body, so a
	// test can send an answer that is not the deploy it asked for.
	rollbackAnswers []string
	// rollbackRedirects makes the next rollback answer 307 to this address.
	rollbackRedirects []string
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

// fakeRollback is one rollback the fake was asked for.
type fakeRollback struct {
	ref    string
	number int
}

func newFakeAPI(t *testing.T, email, password string) *fakeAPI {
	t.Helper()
	fake := &fakeAPI{
		email:    email,
		password: password,
		tokens:   map[string]*fakeToken{},
		projects: map[string]*project{},
		failNext: map[string]fakeFailure{},
		sites:    map[string]*site{},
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
	f.paths = append(f.paths, r.URL.EscapedPath())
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
	case strings.HasPrefix(r.URL.Path, "/platform/projects/") && strings.HasSuffix(r.URL.Path, "/site"):
		if _, ok := f.userOf(r); !ok {
			writeFakeError(w, http.StatusUnauthorized, "the access token is not valid")
			return
		}
		ref := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/platform/projects/"), "/site")
		f.mu.Lock()
		known, ok := f.projects[ref]
		shownSite := f.sites[ref]
		f.mu.Unlock()
		switch {
		case !ok:
			writeFakeError(w, http.StatusNotFound, "project not found")
		case known.Status != "ACTIVE_HEALTHY":
			writeFakeError(w, http.StatusConflict, "project "+ref+" is "+known.Status+", its site cannot be changed")
		case shownSite == nil:
			writeFakeJSON(w, http.StatusOK, site{URL: "https://" + ref + ".site.sibilla.localhost:18443"})
		default:
			writeFakeJSON(w, http.StatusOK, shownSite)
		}
	case strings.HasPrefix(r.URL.Path, "/platform/projects/") && strings.HasSuffix(r.URL.Path, "/site/rollback"):
		if _, ok := f.userOf(r); !ok {
			writeFakeError(w, http.StatusUnauthorized, "the access token is not valid")
			return
		}
		ref := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/platform/projects/"), "/site/rollback")
		var body struct {
			Number int `json:"number"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.rollbacks = append(f.rollbacks, fakeRollback{ref: ref, number: body.Number})
		if len(f.rollbackFailures) > 0 {
			failure := f.rollbackFailures[0]
			f.rollbackFailures = f.rollbackFailures[1:]
			f.mu.Unlock()
			if failure.status == 0 {
				// No answer at all: the connection dies with nothing written.
				hijacked, _, err := w.(http.Hijacker).Hijack()
				if err == nil {
					_ = hijacked.Close()
				}
				return
			}
			writeFakeError(w, failure.status, failure.message)
			return
		}
		if len(f.rollbackRedirects) > 0 {
			target := f.rollbackRedirects[0]
			f.rollbackRedirects = f.rollbackRedirects[1:]
			f.mu.Unlock()
			w.Header().Set("Location", target)
			w.WriteHeader(http.StatusTemporaryRedirect)
			return
		}
		if len(f.rollbackAnswers) > 0 {
			answer := f.rollbackAnswers[0]
			f.rollbackAnswers = f.rollbackAnswers[1:]
			f.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(answer))
			return
		}
		known, ok := f.projects[ref]
		shownSite := f.sites[ref]
		f.mu.Unlock()
		switch {
		case !ok:
			writeFakeError(w, http.StatusNotFound, "project not found")
			return
		case known.Status != "ACTIVE_HEALTHY":
			writeFakeError(w, http.StatusConflict, "project "+ref+" is "+known.Status+", its site cannot be changed")
			return
		case shownSite == nil:
			writeFakeError(w, http.StatusNotFound, "deploy "+strconv.Itoa(body.Number)+" does not exist")
			return
		}
		found := false
		for i := range shownSite.Deploys {
			deploy := &shownSite.Deploys[i]
			if deploy.Number != body.Number {
				deploy.Live = false
				continue
			}
			deploy.Live = true
			found = true
			shownSite.Live = &deploy.Number
			writeFakeJSON(w, http.StatusOK, deploy)
		}
		if !found {
			writeFakeError(w, http.StatusNotFound, "deploy "+strconv.Itoa(body.Number)+" does not exist")
		}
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
	srv, err := newServer(newClient(fake.server.URL), sessions, log.New(logs, "", 0), nil, testConsoleURL)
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

// deploySite records a site for a project, with the deploys given newest first,
// the way the API lists them. live is the number of the deploy that is serving,
// nil when none is.
func (f *fakeAPI) deploySite(ref string, live *int, deploys ...siteDeploy) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range deploys {
		deploys[i].Live = live != nil && deploys[i].Number == *live
	}
	f.sites[ref] = &site{
		URL:     "https://" + ref + ".site.sibilla.localhost:18443",
		Live:    live,
		Deploys: deploys,
	}
}

// healthiest marks every project of the fake healthy.
func (f *fakeAPI) healthiest() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.projects {
		p.Status = "ACTIVE_HEALTHY"
	}
}

// escapedPaths is the escaped path of every request the fake received.
func (f *fakeAPI) escapedPaths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.paths...)
}

// rollbacksMade is how many rollbacks the fake was asked for.
func (f *fakeAPI) rollbacksMade() []fakeRollback {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeRollback(nil), f.rollbacks...)
}

// aDeploy is one deploy of a fake site, with the fields the page shows.
func aDeploy(number int, by string, at time.Time, files int, bytes int64) siteDeploy {
	deploy := siteDeploy{Number: number, CreatedAt: at, Files: files, Bytes: bytes}
	if by != "" {
		deploy.CreatedBy = &by
	}
	return deploy
}

// newRequestWithHeader builds a GET with one header set, for the revalidation
// and cache tests.
func newRequestWithHeader(method, path, name, value string) *http.Request {
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set(name, value)
	return req
}

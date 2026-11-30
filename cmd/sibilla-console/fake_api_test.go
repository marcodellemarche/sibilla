package main

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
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
	projects map[string]*fakeProject
	// revoked records the revoke calls, so a test can prove one happened.
	revoked []string
	// failNext makes the next request to a path answer with a status and a
	// message, for the error paths.
	failNext map[string]fakeFailure
	// sites is each project's site, by ref.
	sites map[string]*fakeSite
	// paths is the escaped path of every request the fake received, so a test
	// can prove a ref is escaped.
	paths []string
	// seen is every request the fake received, so a test can prove what was
	// forwarded: the method, the path, the query and the headers.
	seen []fakeRequest
	// keys is the answer of an api-keys route, when a test sets one.
	keys []byte
	// secrets is the project's secrets, in the order the API answers them, and
	// authConfig what the config/auth routes answer.
	secrets    []fakeSecret
	authConfig fakeAuthConfig
	// authWrites is the body of every PATCH of the auth settings, in order.
	authWrites []string
	// hugeAnswer makes every list route answer more than the console reads.
	hugeAnswer bool
	// studioPaths is the page every Studio ticket was asked for, in order.
	studioPaths []string
	// ticketURL is the address the ticket route answers instead of the one it
	// builds, so a test can answer another host.
	ticketURL string
	// backendCalls is every add or removal of a backend, as the method and the
	// body that arrived.
	backendCalls []string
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
	// issued counts the tokens made, so each gets an id of its own.
	issued int
}

// fakeProject is one element of GET /v1/projects.
type fakeProject struct {
	Ref              string `json:"ref"`
	Name             string `json:"name"`
	Status           string `json:"status"`
	OrganizationSlug string `json:"organization_slug"`
}

// fakeSite is the answer of GET /platform/projects/{ref}/site.
type fakeSite struct {
	URL     string       `json:"url"`
	Live    *int         `json:"live"`
	Deploys []fakeDeploy `json:"deploys"`
}

// fakeDeploy is one deploy of that answer.
type fakeDeploy struct {
	Number    int       `json:"number"`
	CreatedAt time.Time `json:"created_at"`
	CreatedBy *string   `json:"created_by"`
	Files     int       `json:"files"`
	Bytes     int64     `json:"bytes"`
	Live      bool      `json:"live"`
}

// fakeAccessToken is one element of GET /platform/access-tokens.
type fakeAccessToken struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	ExpiresAt  *time.Time `json:"expires_at"`
	RevokedAt  *time.Time `json:"revoked_at"`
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

// fakeSecret is one element of GET /v1/projects/{ref}/secrets: the name and the
// digest of the value, never the value.
type fakeSecret struct {
	Name      string `json:"name"`
	Value     string `json:"value"`
	UpdatedAt string `json:"updated_at"`
}

// fakeAuthConfig is the answer of the auth settings' two routes.
type fakeAuthConfig struct {
	SiteURL      string `json:"site_url"`
	URIAllowList string `json:"uri_allow_list"`
}

// fakeRequest is one request the fake received.
type fakeRequest struct {
	method string
	path   string
	query  string
	header http.Header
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
		projects: map[string]*fakeProject{},
		failNext: map[string]fakeFailure{},
		sites:    map[string]*fakeSite{},
	}
	fake.server = httptest.NewServer(http.HandlerFunc(fake.serve))
	t.Cleanup(fake.server.Close)
	return fake
}

// issue adds a token the fake knows about and returns its plaintext. Its id is a
// UUID of the shape the API mints, which is what the console's allow list takes.
func (f *fakeAPI) issue(name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	plaintext := "sbp_" + name + strings.Repeat("0", 40-len(name))
	f.issued++
	id := fmt.Sprintf("00000000-0000-4000-8000-%012d", f.issued)
	f.tokens[plaintext] = &fakeToken{id: id, name: name}
	return plaintext
}

// tokenID is the id of the token issued for this name, in the shape the API
// mints.
func (f *fakeAPI) tokenID(name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, token := range f.tokens {
		if token.name == name {
			return token.id
		}
	}
	return ""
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
	f.seen = append(f.seen, fakeRequest{method: r.Method, path: r.URL.EscapedPath(), query: r.URL.RawQuery, header: r.Header.Clone()})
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
		writeFakeJSON(w, http.StatusOK, []map[string]string{{"id": "personal", "name": "Personal"}})
	case r.URL.Path == "/v1/projects" && r.Method == http.MethodGet:
		if _, ok := f.userOf(r); !ok {
			writeFakeError(w, http.StatusUnauthorized, "the access token is not valid")
			return
		}
		f.mu.Lock()
		huge := f.hugeAnswer
		f.mu.Unlock()
		if huge {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`[{"ref":"` + strings.Repeat("a", 5<<20) + `"}]`))
			return
		}
		f.mu.Lock()
		list := make([]fakeProject, 0, len(f.projects))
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
		f.mu.Lock()
		ref := fmt.Sprintf("ref%017d", len(f.projects))
		created := &fakeProject{Ref: ref, Name: body.Name, Status: "COMING_UP", OrganizationSlug: body.OrganizationSlug}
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
		var ticket struct {
			Path string `json:"path"`
		}
		_ = json.NewDecoder(r.Body).Decode(&ticket)
		f.mu.Lock()
		f.studioPaths = append(f.studioPaths, ticket.Path)
		_, ok := f.projects[ref]
		answered := f.ticketURL
		f.mu.Unlock()
		if !ok {
			writeFakeError(w, http.StatusNotFound, "project not found")
			return
		}
		if answered == "" {
			answered = "https://" + ref + ".studio.sibilla.localhost:18443/_sibilla/enter?ticket=ticket-for-" + ref
		}
		writeFakeJSON(w, http.StatusOK, map[string]string{
			"ticket": "ticket-for-" + ref,
			"url":    answered,
		})
	case strings.HasPrefix(r.URL.Path, "/platform/projects/") && strings.HasSuffix(r.URL.Path, "/backend"):
		f.serveBackend(w, r)
	case strings.HasPrefix(r.URL.Path, "/platform/projects/") && strings.HasSuffix(r.URL.Path, "/site/rollback"):
		f.serveRollback(w, r)
	case strings.HasPrefix(r.URL.Path, "/platform/projects/") && strings.Contains(r.URL.Path, "/app/"):
		f.serveApp(w, r)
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
			writeFakeJSON(w, http.StatusOK, fakeSite{URL: "https://" + ref + ".site.sibilla.localhost:18443"})
		default:
			writeFakeJSON(w, http.StatusOK, shownSite)
		}
	case strings.HasPrefix(r.URL.Path, "/v1/projects/") && strings.HasSuffix(r.URL.Path, "/config/auth"):
		if _, ok := f.userOf(r); !ok {
			writeFakeError(w, http.StatusUnauthorized, "the access token is not valid")
			return
		}
		ref := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/projects/"), "/config/auth")
		f.mu.Lock()
		_, known := f.projects[ref]
		f.mu.Unlock()
		if !known {
			writeFakeError(w, http.StatusNotFound, "project not found")
			return
		}
		if r.Method == http.MethodPatch {
			body, _ := io.ReadAll(r.Body)
			f.mu.Lock()
			f.authWrites = append(f.authWrites, string(body))
			f.mu.Unlock()
			var update fakeAuthConfig
			if err := json.Unmarshal(body, &update); err != nil {
				writeFakeError(w, http.StatusBadRequest, "the request body is not valid JSON")
				return
			}
			if strings.Contains(update.SiteURL, "refused") {
				writeFakeError(w, http.StatusBadRequest, "site_url is not a URL the platform can use")
				return
			}
			f.mu.Lock()
			f.authConfig = update
			answer := f.authConfig
			f.mu.Unlock()
			writeFakeJSON(w, http.StatusOK, answer)
			return
		}
		f.mu.Lock()
		answer := f.authConfig
		f.mu.Unlock()
		writeFakeJSON(w, http.StatusOK, answer)
	case strings.HasPrefix(r.URL.Path, "/v1/projects/") && strings.HasSuffix(r.URL.Path, "/secrets"):
		if _, ok := f.userOf(r); !ok {
			writeFakeError(w, http.StatusUnauthorized, "the access token is not valid")
			return
		}
		ref := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/projects/"), "/secrets")
		f.mu.Lock()
		_, known := f.projects[ref]
		f.mu.Unlock()
		if !known {
			writeFakeError(w, http.StatusNotFound, "project not found")
			return
		}
		switch r.Method {
		case http.MethodPost:
			var body []struct {
				Name  string `json:"name"`
				Value string `json:"value"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				writeFakeError(w, http.StatusBadRequest, "the request body is not a list of secrets")
				return
			}
			for _, secret := range body {
				if strings.HasPrefix(secret.Name, "SUPABASE_") {
					writeFakeError(w, http.StatusBadRequest, "a secret name cannot start with SUPABASE_")
					return
				}
				if strings.Contains(secret.Name, "-") {
					writeFakeError(w, http.StatusBadRequest, "a secret name must be a variable name: letters, digits and underscores, not starting with a digit")
					return
				}
			}
			f.mu.Lock()
			for _, secret := range body {
				f.putSecret(secret.Name, secret.Value)
			}
			f.mu.Unlock()
			writeFakeJSON(w, http.StatusCreated, nil)
		case http.MethodDelete:
			var names []string
			if err := json.NewDecoder(r.Body).Decode(&names); err != nil {
				writeFakeError(w, http.StatusBadRequest, "the request body is not a list of secret names")
				return
			}
			f.mu.Lock()
			kept := f.secrets[:0]
			for _, secret := range f.secrets {
				if !slices.Contains(names, secret.Name) {
					kept = append(kept, secret)
				}
			}
			f.secrets = kept
			f.mu.Unlock()
			writeFakeJSON(w, http.StatusOK, nil)
		default:
			f.mu.Lock()
			answer := append([]fakeSecret(nil), f.secrets...)
			f.mu.Unlock()
			writeFakeJSON(w, http.StatusOK, answer)
		}
	case strings.HasPrefix(r.URL.Path, "/v1/projects/") && strings.HasSuffix(r.URL.Path, "/functions") && r.Method == http.MethodGet:
		writeFakeJSON(w, http.StatusOK, []map[string]any{{"slug": "hello", "name": "hello", "status": "ACTIVE", "version": 1}})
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
		f.mu.Lock()
		answer := f.keys
		f.mu.Unlock()
		if answer != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(answer)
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
		list := make([]fakeAccessToken, 0, len(f.tokens))
		for _, token := range f.tokens {
			list = append(list, fakeAccessToken{
				ID: token.id, Name: token.name, CreatedAt: time.Now(), ExpiresAt: token.expires, RevokedAt: revokedAt(token),
			})
		}
		f.mu.Unlock()
		writeFakeJSON(w, http.StatusOK, list)
	case r.URL.Path == "/platform/access-tokens" && r.Method == http.MethodPost:
		if _, ok := f.userOf(r); !ok {
			writeFakeError(w, http.StatusUnauthorized, "the access token is not valid")
			return
		}
		var body struct {
			Name           string `json:"name"`
			ExpiresInHours int    `json:"expires_in_hours"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if strings.TrimSpace(body.Name) == "" {
			writeFakeError(w, http.StatusBadRequest, "a token needs a name")
			return
		}
		plaintext := f.issue(body.Name)
		f.mu.Lock()
		token := f.tokens[plaintext]
		if body.ExpiresInHours > 0 {
			expires := time.Now().Add(time.Duration(body.ExpiresInHours) * time.Hour)
			token.expires = &expires
		}
		f.mu.Unlock()
		writeFakeJSON(w, http.StatusCreated, map[string]any{
			"id": token.id, "name": token.name, "created_at": time.Now(),
			"expires_at": token.expires, "access_token": plaintext,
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

// revokedAt is when a token of the fake was revoked, for the list's answer.
func revokedAt(token *fakeToken) *time.Time {
	if !token.revoked {
		return nil
	}
	at := time.Now()
	return &at
}

// serveRollback makes a deploy live, with the failures and the odd answers a
// test asks for.
// serveBackend adds a backend to a project that has none, or starts removing
// the one it has, as the API's two routes do.
func (f *fakeAPI) serveBackend(w http.ResponseWriter, r *http.Request) {
	if _, ok := f.userOf(r); !ok {
		writeFakeError(w, http.StatusUnauthorized, "the access token is not valid")
		return
	}
	ref := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/platform/projects/"), "/backend")
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.backendCalls = append(f.backendCalls, r.Method+" "+string(body))
	project, ok := f.projects[ref]
	if !ok {
		writeFakeError(w, http.StatusNotFound, "project not found")
		return
	}
	switch {
	case r.Method == http.MethodPost && project.Status == "INACTIVE":
		project.Status = "COMING_UP"
	case r.Method == http.MethodDelete && project.Status != "INACTIVE" && project.Status != "PAUSING":
		project.Status = "PAUSING"
	default:
		writeFakeError(w, http.StatusConflict, "project "+project.Name+" ("+ref+") is "+project.Status)
		return
	}
	writeFakeJSON(w, http.StatusAccepted, project)
}

// serveApp answers an app's routes as the API shapes them, with nothing behind
// them: the console only forwards them.
func (f *fakeAPI) serveApp(w http.ResponseWriter, r *http.Request) {
	if _, ok := f.userOf(r); !ok {
		writeFakeError(w, http.StatusUnauthorized, "the access token is not valid")
		return
	}
	switch {
	case strings.HasSuffix(r.URL.Path, "/app/env"):
		writeFakeJSON(w, http.StatusOK, map[string]any{"variables": []map[string]string{{"name": "DATABASE_URL", "updated_at": "2026-11-30T09:00:00Z"}}})
	case strings.HasSuffix(r.URL.Path, "/app/registry") && r.Method == http.MethodDelete:
		w.WriteHeader(http.StatusNoContent)
	case strings.HasSuffix(r.URL.Path, "/app/registry"):
		writeFakeJSON(w, http.StatusOK, map[string]string{"registry": "ghcr.io", "username": "me", "updated_at": "2026-11-30T09:00:00Z"})
	case strings.HasSuffix(r.URL.Path, "/app/logs"):
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("listening on :3000\n"))
	default:
		writeFakeError(w, http.StatusNotFound, "no such route")
	}
}

func (f *fakeAPI) serveRollback(w http.ResponseWriter, r *http.Request) {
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
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range shownSite.Deploys {
		deploy := &shownSite.Deploys[i]
		if deploy.Number != body.Number {
			deploy.Live = false
			continue
		}
		deploy.Live = true
		shownSite.Live = &deploy.Number
		writeFakeJSON(w, http.StatusOK, deploy)
		return
	}
	writeFakeError(w, http.StatusNotFound, "deploy "+strconv.Itoa(body.Number)+" does not exist")
}

// fakeLockedEmail is an email the fake answers as the API answers a locked one.
const fakeLockedEmail = "locked@example.com"

func (f *fakeAPI) serveSignIn(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if body.Email == fakeLockedEmail {
		w.Header().Set("Retry-After", "840")
		writeFakeError(w, http.StatusTooManyRequests, "too many failed sign-ins for this email: try again in 14 minutes")
		return
	}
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
	srv, err := newServer(newClient(fake.server.URL), sessions, log.New(logs, "", 0), nil, testConsoleURL, "")
	if err != nil {
		t.Fatalf("build the console: %v", err)
	}
	// A clean checkout embeds no application, and the tests run before the
	// build: they get one of their own, of the shape Vite writes.
	srv.app, srv.indexHTML = testApplication()
	return srv.routes(), sessions, logs
}

// testIndex is the entry point of the fixture application, and testAsset the one
// file it loads. The asset's name carries a hash, as the build's do.
const (
	testIndex = `<!doctype html><html lang="en"><head><title>Sibilla</title>` +
		`<script type="module" crossorigin src="/assets/app-2f4a1c.js"></script>` +
		`<link rel="stylesheet" crossorigin href="/assets/app-2f4a1c.css"></head>` +
		`<body><div id="root"></div></body></html>`
	testAsset    = `console.log("the console's application")`
	testStyles   = `body { color: var(--sib-text) }`
	testAssetGz  = "\x1f\x8b\x08\x00\x00\x00\x00\x00\x00\x03\x4b\xcc\x4b\x4e\x4a\x2c\x4a\xe1\x02\x00\x9d\x8c\x9a\x0c\x0d\x00\x00\x00"
	testAssetURL = "app-2f4a1c.js"
)

func testApplication() (fs.FS, []byte) {
	files := fstest.MapFS{
		"index.html":                     &fstest.MapFile{Data: []byte(testIndex)},
		"assets/" + testAssetURL:         &fstest.MapFile{Data: []byte(testAsset)},
		"assets/" + testAssetURL + ".gz": &fstest.MapFile{Data: []byte(testAssetGz)},
		"assets/app-2f4a1c.css":          &fstest.MapFile{Data: []byte(testStyles)},
	}
	return files, []byte(testIndex)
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

// browser is a client with a cookie jar, the way a browser behaves: the
// application's routes are JSON with an Origin and a forgery token.
type browser struct {
	t       *testing.T
	handler http.Handler
	jar     map[string]string
	// origin is what every write sends as its Origin; a test that proves the
	// check can fail sets another one.
	origin string
	// csrf is the token every write carries, read from the session.
	csrf string
}

// testOrigin is the console's own origin, derived from the console URL the
// tests run it on.
const testOrigin = "https://console.sibilla.localhost:18443"

func newBrowser(t *testing.T, handler http.Handler) *browser {
	return &browser{t: t, handler: handler, jar: map[string]string{}, origin: testOrigin}
}

// json runs a call of the application's own routes: a JSON body, the Origin and
// the forgery token of the session.
func (b *browser) json(method, path string, body any) *httptest.ResponseRecorder {
	b.t.Helper()
	var payload string
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			b.t.Fatalf("encode the body: %v", err)
		}
		payload = string(encoded)
	}
	req := httptest.NewRequest(method, path, strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", b.origin)
	if b.csrf != "" {
		req.Header.Set(csrfHeader, b.csrf)
	}
	return b.do(req)
}

// call is one request of the application's routes with the headers a test names,
// so a test can leave one out on purpose.
func (b *browser) call(method, path string, body string, headers map[string]string) *httptest.ResponseRecorder {
	b.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	return b.do(req)
}

// session reads the session's forgery token, the way the application does at
// start-up.
func (b *browser) session() {
	b.t.Helper()
	rec := b.get("/_console/session")
	if rec.Code != http.StatusOK {
		b.t.Fatalf("GET /_console/session = %d: %s", rec.Code, rec.Body.String())
	}
	var answer sessionAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		b.t.Fatalf("the session answer is not JSON: %v", err)
	}
	b.csrf = answer.CSRF
}

// get runs a GET and returns the response, following no redirect.
func (b *browser) get(path string) *httptest.ResponseRecorder {
	b.t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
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

// signIn signs the browser in the way the application does, and reads the
// session it was given.
func (b *browser) signIn(email, password string) *httptest.ResponseRecorder {
	b.t.Helper()
	rec := b.json(http.MethodPost, "/_console/sign-in", map[string]string{"email": email, "password": password})
	if rec.Code == http.StatusOK {
		b.session()
	}
	return rec
}

// signedIn signs a browser in and fails when it cannot, for the tests that only
// need a session.
func (b *browser) signedIn(email, password string) *browser {
	b.t.Helper()
	if rec := b.signIn(email, password); rec.Code != http.StatusOK {
		b.t.Fatalf("sign-in = %d: %s", rec.Code, rec.Body.String())
	}
	return b
}

// createProject makes a project through the console's own route, the way the
// application does, and answers its ref.
func (b *browser) createProject(name string) string {
	b.t.Helper()
	rec := b.json(http.MethodPost, "/api/v1/projects", map[string]string{"name": name, "organization_slug": "personal"})
	if rec.Code != http.StatusCreated {
		b.t.Fatalf("POST /api/v1/projects = %d: %s", rec.Code, rec.Body.String())
	}
	var created fakeProject
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		b.t.Fatalf("the created project is not JSON: %v", err)
	}
	return created.Ref
}

// deploySite records a site for a project, with the deploys given newest first,
// the way the API lists them. live is the number of the deploy that is serving,
// nil when none is.
func (f *fakeAPI) deploySite(ref string, live *int, deploys ...fakeDeploy) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range deploys {
		deploys[i].Live = live != nil && deploys[i].Number == *live
	}
	f.sites[ref] = &fakeSite{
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

// setKeys makes the api-keys route answer this body, so a test can send one that
// is not the list the console expects. An empty body restores the default.
func (f *fakeAPI) setKeys(body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if body == "" {
		f.keys = nil
		return
	}
	f.keys = []byte(body)
}

// revokeAll revokes every token the fake issued, so the next call is a 401.
func (f *fakeAPI) revokeAll() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, token := range f.tokens {
		token.revoked = true
	}
}

// putSecret writes one secret of the fake, replacing a name it already has, and
// keeps the order of the first write. The caller holds the lock.
func (f *fakeAPI) putSecret(name, value string) {
	digest := "sha256:" + fmt.Sprintf("%064x", len(value))
	for index := range f.secrets {
		if f.secrets[index].Name == name {
			f.secrets[index].Value = digest
			f.secrets[index].UpdatedAt = time.Now().UTC().Format(time.RFC3339)
			return
		}
	}
	f.secrets = append(f.secrets, fakeSecret{Name: name, Value: digest, UpdatedAt: time.Now().UTC().Format(time.RFC3339)})
}

// backendCallsMade is every add or removal of a backend the fake was asked for.
func (f *fakeAPI) backendCallsMade() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.backendCalls...)
}

// lastRequest is the last request the fake received.
func (f *fakeAPI) lastRequest() fakeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.seen) == 0 {
		return fakeRequest{}
	}
	return f.seen[len(f.seen)-1]
}

// consoleHandler is a console over this fake, for a test that needs a second
// session over the same platform.
func consoleHandler(t *testing.T, fake *fakeAPI) http.Handler {
	t.Helper()
	handler, _, _ := consoleFor(t, fake)
	return handler
}

// lastStudioPath is the page the last Studio ticket was asked for.
func (f *fakeAPI) lastStudioPath() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.studioPaths) == 0 {
		return ""
	}
	return f.studioPaths[len(f.studioPaths)-1]
}

// studioTickets is how many Studio tickets were asked for.
func (f *fakeAPI) studioTickets() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.studioPaths)
}

// requests is every request the fake received, so a test can prove what the
// console forwarded and what it left behind.
func (f *fakeAPI) requests() []fakeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeRequest(nil), f.seen...)
}

// escapedPaths is the escaped path of every request the fake received.
func (f *fakeAPI) escapedPaths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.paths...)
}

// rollbacksMade is every rollback the fake was asked for.
func (f *fakeAPI) rollbacksMade() []fakeRollback {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeRollback(nil), f.rollbacks...)
}

// aDeploy is one deploy of a fake site, with the fields the page shows.
func aDeploy(number int, by string, at time.Time, files int, bytes int64) fakeDeploy {
	deploy := fakeDeploy{Number: number, CreatedAt: at, Files: files, Bytes: bytes}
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

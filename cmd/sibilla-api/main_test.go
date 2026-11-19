package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"sibilla/internal/pgtest"
	"sibilla/internal/store"
)

func TestMain(m *testing.M) {
	// The store-backed tests need a Postgres container.
	os.Exit(pgtest.Main(m))
}

// storeBackend adapts the store to the backend interface.
type storeBackend struct{ s *store.Store }

func (b storeBackend) Ping(ctx context.Context) error { return b.s.Ping(ctx) }

func (b storeBackend) Authenticate(ctx context.Context, token string) (store.User, store.AccessToken, error) {
	return b.s.Authenticate(ctx, token)
}

func (b storeBackend) OrganizationsForUser(ctx context.Context, userID uuid.UUID) ([]store.OrganizationMembership, error) {
	return b.s.OrganizationsForUser(ctx, userID)
}

// newTestAPI opens the store on a throwaway database and returns its handler
// and the store, for the tests that need to seed rows.
func newTestAPI(t *testing.T) (http.Handler, *store.Store) {
	t.Helper()
	s, err := store.Open(context.Background(), pgtest.New(t))
	if err != nil {
		t.Fatalf("open the store: %v", err)
	}
	t.Cleanup(s.Close)
	return newAPIHandler(storeBackend{s}, log.New(&syncBuffer{}, "", 0)), s
}

// syncBuffer is a concurrency-safe bytes.Buffer for a log.Logger.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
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

// userWithOrg creates a user in one organization and returns the user, a
// valid token and the organization.
func userWithOrg(t *testing.T, s *store.Store, email, slug string) (store.User, string, store.Organization) {
	t.Helper()
	ctx := context.Background()
	user, err := s.CreateUser(ctx, store.SystemActor, email)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	org, err := s.CreateOrganization(ctx, store.SystemActor, store.CreateOrganizationParams{
		Slug: slug, Name: slug + " org", OwnerID: user.ID, MaxProjects: 3,
	})
	if err != nil {
		t.Fatalf("create organization: %v", err)
	}
	_, token, err := s.IssueToken(ctx, store.Actor{UserID: user.ID}, store.IssueTokenParams{
		UserID: user.ID, Name: "test",
	})
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	return user, token, org
}

func TestHealthz(t *testing.T) {
	handler, s := newTestAPI(t)
	_ = s

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "ok" {
		t.Fatalf("healthz = %d %q", rec.Code, rec.Body.String())
	}

	// A store that does not answer makes healthz report unavailable.
	unreachable, err := store.Open(context.Background(), "postgres://127.0.0.1:1/none?sslmode=disable&connect_timeout=1")
	if err != nil {
		t.Skipf("cannot build a broken store on this machine: %v", err)
	}
	t.Cleanup(unreachable.Close)
	broken := newAPIHandler(storeBackend{unreachable}, log.New(io.Discard, "", 0))
	rec = httptest.NewRecorder()
	broken.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("healthz with a broken store = %d, want 503", rec.Code)
	}
}

func TestOrganizations(t *testing.T) {
	handler, s := newTestAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")

	t.Run("a valid token lists this user's organizations", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/v1/organizations", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		var got []organization
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("body %q: %v", rec.Body.String(), err)
		}
		want := []organization{{ID: org.Slug, Name: org.Name}}
		if len(got) != 1 || got[0] != want[0] {
			t.Fatalf("organizations = %+v, want %+v", got, want)
		}
	})

	t.Run("a user with no organizations gets an empty list, not null", func(t *testing.T) {
		user, err := s.CreateUser(context.Background(), store.SystemActor, "two@example.com")
		if err != nil {
			t.Fatalf("create user: %v", err)
		}
		_, token, err := s.IssueToken(context.Background(), store.Actor{UserID: user.ID},
			store.IssueTokenParams{UserID: user.ID, Name: "t"})
		if err != nil {
			t.Fatalf("issue token: %v", err)
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/v1/organizations", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		if strings.TrimSpace(rec.Body.String()) != "[]" {
			t.Fatalf("body = %q, want []", rec.Body.String())
		}
	})

	cases := []struct {
		name   string
		header string
	}{
		{"missing header", ""},
		{"not a bearer", "Basic dXNlcjpwYXNz"},
		{"no token after the scheme", "Bearer"},
		{"wrong shape", "Bearer tok_tok_tok_tok_tok_tok_tok_tok_tok_tok"},
		{"unknown token", "Bearer " + store.TokenPrefix + strings.Repeat("ab", 20)},
	}
	for _, tc := range cases {
		t.Run("401 with a JSON error body for a "+tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/v1/organizations", nil)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			handler.ServeHTTP(rec, req)

			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", rec.Code)
			}
			var body apiError
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("body %q is not JSON: %v", rec.Body.String(), err)
			}
			if body.Message == "" {
				t.Fatalf("empty error message")
			}
		})
	}

	t.Run("a revoked token gets 401", func(t *testing.T) {
		ctx := context.Background()
		user, err := s.CreateUser(ctx, store.SystemActor, "revoke@example.com")
		if err != nil {
			t.Fatalf("create user: %v", err)
		}
		tok, plaintext, err := s.IssueToken(ctx, store.Actor{UserID: user.ID}, store.IssueTokenParams{
			UserID: user.ID, Name: "revoke",
		})
		if err != nil {
			t.Fatalf("issue token: %v", err)
		}
		if err := s.RevokeToken(ctx, store.Actor{UserID: user.ID}, tok.ID); err != nil {
			t.Fatalf("revoke token: %v", err)
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/v1/organizations", nil)
		req.Header.Set("Authorization", "Bearer "+plaintext)
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})

	t.Run("an expired token gets 401", func(t *testing.T) {
		ctx := context.Background()
		user, err := s.CreateUser(ctx, store.SystemActor, "expired@example.com")
		if err != nil {
			t.Fatalf("create user: %v", err)
		}
		past := time.Now().Add(-time.Hour)
		_, plaintext, err := s.IssueToken(ctx, store.Actor{UserID: user.ID}, store.IssueTokenParams{
			UserID: user.ID, Name: "expired", ExpiresAt: &past,
		})
		if err != nil {
			t.Fatalf("issue token: %v", err)
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/v1/organizations", nil)
		req.Header.Set("Authorization", "Bearer "+plaintext)
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})

	t.Run("the token never appears in a log line", func(t *testing.T) {
		logs := &syncBuffer{}
		logged := newAPIHandler(storeBackend{s}, log.New(logs, "", 0))
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/v1/organizations", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		logged.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		// A refused request too.
		req = httptest.NewRequest(http.MethodGet, "/v1/organizations", nil)
		req.Header.Set("Authorization", "Bearer "+"sbp_"+strings.Repeat("cd", 20))
		logged.ServeHTTP(httptest.NewRecorder(), req)
		if strings.Contains(logs.String(), token) {
			t.Fatalf("the token appears in the request logs:\n%s", logs.String())
		}
		if logs.String() == "" {
			t.Fatalf("nothing was logged at all")
		}
	})
}

func TestOrganizationsOtherMethods(t *testing.T) {
	handler, _ := newTestAPI(t)
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/v1/organizations", nil)
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s status = %d, want 405", method, rec.Code)
		}
	}
}

func TestBootstrapIdempotent(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, pgtest.New(t))
	if err != nil {
		t.Fatalf("open the store: %v", err)
	}
	t.Cleanup(s.Close)

	params := bootstrapParams{Email: "admin@example.com", OrgSlug: "first", OrgName: "First", MaxProjects: 5, TokenName: "smoke"}
	first, err := runBootstrap(ctx, s, params)
	if err != nil {
		t.Fatalf("first bootstrap: %v", err)
	}
	if !strings.HasPrefix(first, store.TokenPrefix) || len(first) != len(store.TokenPrefix)+40 {
		t.Fatalf("the bootstrap token has the wrong shape: %q", first)
	}
	second, err := runBootstrap(ctx, s, params)
	if err != nil {
		t.Fatalf("second bootstrap: %v", err)
	}
	if first == second {
		t.Fatalf("the second bootstrap returned the same token; each run issues a new one")
	}

	// The user and the organization exist exactly once.
	handler := newAPIHandler(storeBackend{s}, log.New(io.Discard, "", 0))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/organizations", nil)
	req.Header.Set("Authorization", "Bearer "+second)
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var orgs []organization
	if err := json.Unmarshal(rec.Body.Bytes(), &orgs); err != nil {
		t.Fatalf("body %q: %v", rec.Body.String(), err)
	}
	if len(orgs) != 1 || orgs[0].ID != "first" {
		t.Fatalf("organizations = %+v, want one with id first", orgs)
	}
}

func TestBootstrapExistingOrganization(t *testing.T) {
	// Bootstrap twice with the same slug but different emails: the second
	// user must see the organization too.
	ctx := context.Background()
	s, err := store.Open(ctx, pgtest.New(t))
	if err != nil {
		t.Fatalf("open the store: %v", err)
	}
	t.Cleanup(s.Close)

	params := bootstrapParams{OrgSlug: "shared", OrgName: "Shared", MaxProjects: 5, TokenName: "t"}
	for _, email := range []string{"first@example.com", "second@example.com"} {
		p := params
		p.Email = email
		if _, err := runBootstrap(ctx, s, p); err != nil {
			t.Fatalf("bootstrap %s: %v", email, err)
		}
	}

	handler := newAPIHandler(storeBackend{s}, log.New(io.Discard, "", 0))
	p := params
	p.Email = "second@example.com"
	token, err := runBootstrap(ctx, s, p)
	if err != nil {
		t.Fatalf("third bootstrap: %v", err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/organizations", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	handler.ServeHTTP(rec, req)
	var orgs []organization
	if err := json.Unmarshal(rec.Body.Bytes(), &orgs); err != nil {
		t.Fatalf("body %q: %v", rec.Body.String(), err)
	}
	if len(orgs) != 1 || orgs[0].ID != "shared" {
		t.Fatalf("organizations = %+v, want one with id shared", orgs)
	}
}

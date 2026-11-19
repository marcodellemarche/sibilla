package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"testing"
	"time"

	"sibilla/internal/password"
	"sibilla/internal/pgtest"
	"sibilla/internal/store"
)

// userWithPassword creates a user with a password and returns it with the
// plaintext.
func userWithPassword(t *testing.T, s *store.Store, email, plaintext string) store.User {
	t.Helper()
	user, err := s.CreateUser(context.Background(), store.SystemActor, email)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	hash, err := password.Hash(plaintext)
	if err != nil {
		t.Fatalf("hash the password: %v", err)
	}
	if err := s.SetPassword(context.Background(), store.SystemActor, user.ID, hash); err != nil {
		t.Fatalf("set the password: %v", err)
	}
	return user
}

// signIn posts a sign-in and returns the answer.
func signIn(t *testing.T, handler http.Handler, email, plaintext string) (int, signInResponse) {
	t.Helper()
	body, _ := json.Marshal(signInBody{Email: email, Password: plaintext})
	rec := do(t, handler, http.MethodPost, "/platform/sign-in", "", string(body))
	var answer signInResponse
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
			t.Fatalf("body %q: %v", rec.Body.String(), err)
		}
	}
	return rec.Code, answer
}

func TestSignIn(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	user := userWithPassword(t, s, "console@example.com", "correct horse battery")

	t.Run("a right password answers a console token that works", func(t *testing.T) {
		code, answer := signIn(t, handler, "console@example.com", "correct horse battery")
		if code != http.StatusOK {
			t.Fatalf("status = %d, want 200", code)
		}
		if !strings.HasPrefix(answer.AccessToken, store.TokenPrefix) {
			t.Fatalf("the token %q does not start with %q", answer.AccessToken, store.TokenPrefix)
		}
		if answer.TokenName != consoleTokenName {
			t.Errorf("token_name = %q, want %q", answer.TokenName, consoleTokenName)
		}
		if answer.User.Email != user.Email || answer.User.ID != user.ID.String() {
			t.Errorf("user = %+v, want %s", answer.User, user.Email)
		}
		// Twelve hours, give or take the time the request took.
		wantExpiry := time.Now().Add(consoleTokenTTL)
		if answer.ExpiresAt.Sub(wantExpiry).Abs() > time.Minute {
			t.Errorf("expires_at = %s, want about %s", answer.ExpiresAt, wantExpiry)
		}

		// The token authenticates like any other.
		rec := do(t, handler, http.MethodGet, "/v1/organizations", answer.AccessToken, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /v1/organizations with the console token = %d, want 200: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("the email is matched regardless of case", func(t *testing.T) {
		code, answer := signIn(t, handler, "CoNsOlE@Example.com", "correct horse battery")
		if code != http.StatusOK || answer.AccessToken == "" {
			t.Fatalf("status = %d, want 200 with a token", code)
		}
	})

	t.Run("a wrong password and an unknown email get the same 401", func(t *testing.T) {
		wrongCode, wrong := signIn(t, handler, "console@example.com", "not the password")
		unknownCode, unknown := signIn(t, handler, "nobody@example.com", "whatever")
		if wrongCode != http.StatusUnauthorized || unknownCode != http.StatusUnauthorized {
			t.Fatalf("codes = %d and %d, want 401 and 401", wrongCode, unknownCode)
		}
		if wrong.AccessToken != "" || unknown.AccessToken != "" {
			t.Fatalf("a refused sign-in answered a token")
		}
		// The bodies have to be identical, not just both 401.
		bodyOf := func(email, plaintext string) string {
			payload, _ := json.Marshal(signInBody{Email: email, Password: plaintext})
			return do(t, handler, http.MethodPost, "/platform/sign-in", "", string(payload)).Body.String()
		}
		if got, want := bodyOf("console@example.com", "nope"), bodyOf("nobody@example.com", "nope"); got != want {
			t.Fatalf("the two refusals differ:\n%s\n%s", got, want)
		}
		if !strings.Contains(bodyOf("console@example.com", "nope"), signInError) {
			t.Fatalf("the refusal does not carry the one message")
		}
	})

	t.Run("a user without a password cannot sign in", func(t *testing.T) {
		if _, err := s.CreateUser(context.Background(), store.SystemActor, "nopass@example.com"); err != nil {
			t.Fatalf("create user: %v", err)
		}
		if code, _ := signIn(t, handler, "nopass@example.com", ""); code != http.StatusBadRequest {
			t.Fatalf("an empty password = %d, want 400", code)
		}
		if code, _ := signIn(t, handler, "nopass@example.com", "anything"); code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", code)
		}
	})

	t.Run("a body that is not JSON is 400", func(t *testing.T) {
		rec := do(t, handler, http.MethodPost, "/platform/sign-in", "", "{")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
}

func TestSignInAuditAndLogs(t *testing.T) {
	s, err := store.Open(context.Background(), pgtest.New(t))
	if err != nil {
		t.Fatalf("open the store: %v", err)
	}
	t.Cleanup(s.Close)
	logs := &syncBuffer{}
	handler := newAPIHandler(storeBackend{s}, newFakeEngine(), testVersions, testProjectDomain, log.New(logs, "", 0))

	user := userWithPassword(t, s, "audit@example.com", "a very secret password")
	if code, _ := signIn(t, handler, "audit@example.com", "a very secret password"); code != http.StatusOK {
		t.Fatalf("status = %d", code)
	}
	if code, _ := signIn(t, handler, "audit@example.com", "the wrong one"); code != http.StatusUnauthorized {
		t.Fatalf("status = %d", code)
	}
	if code, _ := signIn(t, handler, "ghost@example.com", "the wrong one"); code != http.StatusUnauthorized {
		t.Fatalf("status = %d", code)
	}

	// Sign-in events carry no organization, so they are read by action.
	failed, succeeded := auditActions(t, s)
	if succeeded != 1 {
		t.Errorf("sign_in.succeeded events = %d, want 1", succeeded)
	}
	if failed != 2 {
		t.Errorf("sign_in.failed events = %d, want 2", failed)
	}
	if details := auditDetails(t, s, "sign_in.failed"); !strings.Contains(details, "ghost@example.com") {
		t.Errorf("the failed sign-ins do not name the email: %s", details)
	}
	if strings.Contains(logs.String(), "a very secret password") || strings.Contains(logs.String(), "the wrong one") {
		t.Fatalf("a password reached the log:\n%s", logs.String())
	}
	if strings.Contains(auditDetails(t, s, "sign_in"), "a very secret password") {
		t.Fatalf("a password reached the audit log")
	}
	if user.Email != "audit@example.com" {
		t.Fatalf("the user is %q", user.Email)
	}
}

func TestSignOut(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	userWithPassword(t, s, "out@example.com", "a password")

	_, answer := signIn(t, handler, "out@example.com", "a password")
	if answer.AccessToken == "" {
		t.Fatalf("no token from the sign-in")
	}

	if rec := do(t, handler, http.MethodPost, "/platform/sign-out", answer.AccessToken, ""); rec.Code != http.StatusOK {
		t.Fatalf("sign-out = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	// The token is refused from now on.
	if rec := do(t, handler, http.MethodGet, "/v1/organizations", answer.AccessToken, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("the signed-out token still works: %d", rec.Code)
	}
	// A second sign-out is refused, not a server error.
	if rec := do(t, handler, http.MethodPost, "/platform/sign-out", answer.AccessToken, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("a second sign-out = %d, want 401", rec.Code)
	}
}

func TestAccessTokens(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	owner, ownerToken, _ := userWithOrg(t, s, "owner@example.com", "owner")
	_, otherToken, _ := userWithOrg(t, s, "other@example.com", "other")
	_ = owner

	t.Run("the list holds the caller's tokens and never a plaintext", func(t *testing.T) {
		rec := do(t, handler, http.MethodGet, "/platform/access-tokens", ownerToken, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		var tokens []accessTokenResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &tokens); err != nil {
			t.Fatalf("body %q: %v", rec.Body.String(), err)
		}
		if len(tokens) != 1 || tokens[0].Name != "test" {
			t.Fatalf("tokens = %+v, want the one named test", tokens)
		}
		if strings.Contains(rec.Body.String(), ownerToken) {
			t.Fatalf("the list carries a token")
		}
	})

	t.Run("creating answers the plaintext once and the list then has it", func(t *testing.T) {
		rec := do(t, handler, http.MethodPost, "/platform/access-tokens", ownerToken, `{"name":"laptop","expires_in_hours":2}`)
		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201: %s", rec.Code, rec.Body.String())
		}
		created := decodeJSON[createAccessTokenResponse](t, rec)
		if !strings.HasPrefix(created.AccessToken, store.TokenPrefix) || created.Name != "laptop" {
			t.Fatalf("answer = %+v", created)
		}
		if created.ExpiresAt == nil {
			t.Fatalf("the token has no expiry")
		}

		// The new token works.
		if rec := do(t, handler, http.MethodGet, "/v1/organizations", created.AccessToken, ""); rec.Code != http.StatusOK {
			t.Fatalf("the new token = %d, want 200", rec.Code)
		}

		rec = do(t, handler, http.MethodGet, "/platform/access-tokens", ownerToken, "")
		if strings.Contains(rec.Body.String(), created.AccessToken) {
			t.Fatalf("the list carries the plaintext")
		}
	})

	t.Run("a token without a name is 400", func(t *testing.T) {
		if rec := do(t, handler, http.MethodPost, "/platform/access-tokens", ownerToken, `{"name":"  "}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("revoking the caller's own token works and refuses it", func(t *testing.T) {
		rec := do(t, handler, http.MethodPost, "/platform/access-tokens", ownerToken, `{"name":"to revoke"}`)
		created := decodeJSON[createAccessTokenResponse](t, rec)

		rec = do(t, handler, http.MethodDelete, "/platform/access-tokens/"+created.ID, ownerToken, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		if rec := do(t, handler, http.MethodGet, "/v1/organizations", created.AccessToken, ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("the revoked token still works: %d", rec.Code)
		}
	})

	t.Run("another user's token is 404 and stays alive", func(t *testing.T) {
		rec := do(t, handler, http.MethodPost, "/platform/access-tokens", otherToken, `{"name":"theirs"}`)
		created := decodeJSON[createAccessTokenResponse](t, rec)

		rec = do(t, handler, http.MethodDelete, "/platform/access-tokens/"+created.ID, ownerToken, "")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404: %s", rec.Code, rec.Body.String())
		}
		if rec := do(t, handler, http.MethodGet, "/v1/organizations", created.AccessToken, ""); rec.Code != http.StatusOK {
			t.Fatalf("another user's token was revoked: %d", rec.Code)
		}
	})

	t.Run("an id that is not a uuid is 404", func(t *testing.T) {
		if rec := do(t, handler, http.MethodDelete, "/platform/access-tokens/not-a-uuid", ownerToken, ""); rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("every route needs a token", func(t *testing.T) {
		for _, route := range []struct{ method, path string }{
			{http.MethodGet, "/platform/access-tokens"},
			{http.MethodPost, "/platform/access-tokens"},
			{http.MethodDelete, "/platform/access-tokens/00000000-0000-0000-0000-000000000000"},
			{http.MethodPost, "/platform/sign-out"},
		} {
			if rec := do(t, handler, route.method, route.path, "", ""); rec.Code != http.StatusUnauthorized {
				t.Errorf("%s %s without a token = %d, want 401", route.method, route.path, rec.Code)
			}
		}
	})
}

// auditActions counts the sign-in events of the whole audit log.
func auditActions(t *testing.T, s *store.Store) (failed, succeeded int) {
	t.Helper()
	for _, event := range allAuditEvents(t, s) {
		switch event.Action {
		case "sign_in.failed":
			failed++
		case "sign_in.succeeded":
			succeeded++
		}
	}
	return failed, succeeded
}

// auditDetails is every details map of the events whose action starts with
// prefix, as JSON, so a test can look for something that must not be there.
func auditDetails(t *testing.T, s *store.Store, prefix string) string {
	t.Helper()
	var out strings.Builder
	for _, event := range allAuditEvents(t, s) {
		if strings.HasPrefix(event.Action, prefix) {
			body, _ := json.Marshal(event.Details)
			out.Write(body)
			out.WriteString("\n")
		}
	}
	return out.String()
}

func allAuditEvents(t *testing.T, s *store.Store) []store.AuditEvent {
	t.Helper()
	events, err := s.AllAuditEvents(context.Background())
	if err != nil {
		t.Fatalf("read the audit log: %v", err)
	}
	return events
}

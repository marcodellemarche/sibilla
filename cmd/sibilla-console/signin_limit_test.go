package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// signInFrom posts the application's sign-in from a peer, with an
// X-Forwarded-For when it is not empty.
func signInFrom(b *browser, peer, forwardedFor, email, password string) *httptest.ResponseRecorder {
	b.t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/_console/sign-in",
		strings.NewReader(`{"email":"`+email+`","password":"`+password+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", b.origin)
	req.RemoteAddr = peer
	if forwardedFor != "" {
		req.Header.Set("X-Forwarded-For", forwardedFor)
	}
	return b.do(req)
}

// lastSignInForwardedFor is the X-Forwarded-For of the last sign-in the fake
// API received.
func lastSignInForwardedFor(t *testing.T, fake *fakeAPI) []string {
	t.Helper()
	fake.mu.Lock()
	defer fake.mu.Unlock()
	for i := len(fake.seen) - 1; i >= 0; i-- {
		if fake.seen[i].path == "/platform/sign-in" {
			return fake.seen[i].header.Values("X-Forwarded-For")
		}
	}
	t.Fatalf("the API received no sign-in")
	return nil
}

func TestSignInClientAddress(t *testing.T) {
	fake := newFakeAPI(t, "console@example.com", "a good password")
	handler, _, _ := consoleFor(t, fake)

	t.Run("Traefik's header names the client to the API", func(t *testing.T) {
		rec := signInFrom(newBrowser(t, handler), "10.42.0.9:4000", "192.0.2.66, 198.51.100.1", "console@example.com", "a good password")
		if rec.Code != http.StatusOK {
			t.Fatalf("sign-in = %d: %s", rec.Code, rec.Body.String())
		}
		if got := lastSignInForwardedFor(t, fake); len(got) != 1 || got[0] != "198.51.100.1" {
			t.Fatalf("the API was told %q, want the one address Traefik wrote", got)
		}
	})

	t.Run("a forged header from outside the cluster is not passed on", func(t *testing.T) {
		signInFrom(newBrowser(t, handler), "203.0.113.7:4000", "198.51.100.1", "console@example.com", "a good password")
		if got := lastSignInForwardedFor(t, fake); len(got) != 1 || got[0] != "203.0.113.7" {
			t.Fatalf("the API was told %q, want the peer's own address", got)
		}
	})
}

func TestSignInTooMany(t *testing.T) {
	fake := newFakeAPI(t, "console@example.com", "a good password")
	handler, _, _ := consoleFor(t, fake)
	b := newBrowser(t, handler)

	rec := b.signIn(fakeLockedEmail, "anything")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Retry-After"); got != "840" {
		t.Fatalf("Retry-After = %q, want the API's 840", got)
	}
	if !strings.Contains(rec.Body.String(), "try again in 14 minutes") {
		t.Fatalf("the refusal is not the API's own:\n%s", rec.Body.String())
	}
	if b.jar[sessionCookie] != "" {
		t.Fatalf("a refused sign-in set a session cookie")
	}
}

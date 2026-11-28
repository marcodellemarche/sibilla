package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"sibilla/internal/pgtest"
	"sibilla/internal/store"
)

// clock is a time a test moves by hand.
type clock struct{ at time.Time }

func (c *clock) now() time.Time           { return c.at }
func (c *clock) advance(by time.Duration) { c.at = c.at.Add(by) }

func limiterAt(c *clock) *signInLimiter {
	l := newSignInLimiter(defaultSignInLimits)
	l.now = c.now
	return l
}

func TestSignInLimiterEmail(t *testing.T) {
	t.Run("the fifth failure in the window locks the email for the lockout", func(t *testing.T) {
		c := &clock{at: time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)}
		l := limiterAt(c)
		for i := 1; i <= 4; i++ {
			if lockout := l.failed("a@example.com"); lockout != 0 {
				t.Fatalf("failure %d locked the email", i)
			}
			c.advance(time.Minute)
		}
		if l.locked("a@example.com") != 0 {
			t.Fatalf("four failures locked the email")
		}
		if lockout := l.failed("A@Example.com "); lockout != 15*time.Minute {
			t.Fatalf("the fifth failure answered %s, want 15m", lockout)
		}
		if wait := l.locked("a@example.com"); wait != 15*time.Minute {
			t.Fatalf("locked for %s, want 15m", wait)
		}
		c.advance(10 * time.Minute)
		if wait := l.locked("a@example.com"); wait != 5*time.Minute {
			t.Fatalf("locked for %s after 10 minutes, want 5m", wait)
		}
		c.advance(5 * time.Minute)
		if wait := l.locked("a@example.com"); wait != 0 {
			t.Fatalf("still locked for %s when the lockout ended", wait)
		}
		// The count starts again after a lockout.
		if lockout := l.failed("a@example.com"); lockout != 0 {
			t.Fatalf("the first failure after the lockout locked again")
		}
	})

	t.Run("failures older than the window are forgotten", func(t *testing.T) {
		c := &clock{at: time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)}
		l := limiterAt(c)
		for range 4 {
			l.failed("b@example.com")
		}
		c.advance(15*time.Minute + time.Second)
		if lockout := l.failed("b@example.com"); lockout != 0 {
			t.Fatalf("a fifth failure 15 minutes after the others locked the email")
		}
	})

	t.Run("a success resets the count", func(t *testing.T) {
		c := &clock{at: time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)}
		l := limiterAt(c)
		for range 4 {
			l.failed("c@example.com")
		}
		l.succeeded("C@example.com")
		for i := 1; i <= 4; i++ {
			if lockout := l.failed("c@example.com"); lockout != 0 {
				t.Fatalf("failure %d after a success locked the email", i)
			}
		}
	})

	t.Run("emails are counted apart", func(t *testing.T) {
		c := &clock{at: time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)}
		l := limiterAt(c)
		for range 5 {
			l.failed("d@example.com")
		}
		if l.locked("e@example.com") != 0 {
			t.Fatalf("another email is locked")
		}
	})
}

func TestSignInLimiterAddress(t *testing.T) {
	c := &clock{at: time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)}
	l := limiterAt(c)
	addr := netip.MustParseAddr("203.0.113.7")
	for i := 1; i <= 20; i++ {
		if wait, _ := l.attempt(addr); wait != 0 {
			t.Fatalf("attempt %d was refused", i)
		}
		c.advance(time.Second)
	}
	wait, first := l.attempt(addr)
	if wait != 40*time.Second || !first {
		t.Fatalf("the 21st attempt = %s, first %v; want 40s and the first refusal", wait, first)
	}
	if _, first := l.attempt(addr); first {
		t.Fatalf("the 22nd attempt is a first refusal again")
	}
	if wait, _ := l.attempt(netip.MustParseAddr("203.0.113.8")); wait != 0 {
		t.Fatalf("another address was refused")
	}
	// The oldest attempt leaves the window and makes room for one.
	c.advance(40 * time.Second)
	if wait, _ := l.attempt(addr); wait != 0 {
		t.Fatalf("an attempt after the oldest one left the window was refused: %s", wait)
	}
	if wait, first := l.attempt(addr); wait == 0 || !first {
		t.Fatalf("the window is full again: wait %s, first %v", wait, first)
	}
}

func TestSignInLimiterSweep(t *testing.T) {
	c := &clock{at: time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)}
	l := limiterAt(c)
	l.attempt(netip.MustParseAddr("203.0.113.7"))
	l.failed("swept@example.com")
	c.advance(16 * time.Minute)
	l.attempt(netip.MustParseAddr("203.0.113.8"))
	if len(l.emails) != 0 || len(l.addresses) != 1 {
		t.Fatalf("after the sweep: %d emails and %d addresses, want 0 and 1", len(l.emails), len(l.addresses))
	}
}

func TestRefuseTooMany(t *testing.T) {
	cases := []struct {
		wait        time.Duration
		retryAfter  string
		messageTail string
	}{
		{15 * time.Minute, "900", "try again in 15 minutes"},
		{40 * time.Second, "40", "try again in 1 minute"},
		{61*time.Second + time.Millisecond, "62", "try again in 2 minutes"},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		refuseTooMany(rec, c.wait, "too many")
		if rec.Code != http.StatusTooManyRequests {
			t.Errorf("%s: status = %d", c.wait, rec.Code)
		}
		if got := rec.Header().Get("Retry-After"); got != c.retryAfter {
			t.Errorf("%s: Retry-After = %q, want %q", c.wait, got, c.retryAfter)
		}
		if !strings.Contains(rec.Body.String(), c.messageTail) {
			t.Errorf("%s: body %s does not say %q", c.wait, rec.Body.String(), c.messageTail)
		}
	}
}

// countingBackend counts the password hashes read, which is what every
// sign-in that reaches argon2id does first.
type countingBackend struct {
	backend
	hashReads atomic.Int32
}

func (b *countingBackend) PasswordHash(ctx context.Context, email string) (store.User, string, error) {
	b.hashReads.Add(1)
	return b.backend.PasswordHash(ctx, email)
}

// limitedAPI is the routes over a counting backend, with the limiter's clock
// in the test's hands and the log in a buffer.
func limitedAPI(t *testing.T) (http.Handler, *store.Store, *countingBackend, *clock, *syncBuffer) {
	t.Helper()
	s, err := store.Open(context.Background(), pgtest.New(t))
	if err != nil {
		t.Fatalf("open the store: %v", err)
	}
	t.Cleanup(s.Close)
	counting := &countingBackend{backend: storeBackend{s}}
	logs := &syncBuffer{}
	a, handler := newAPIWithURL(counting, newFakeEngine(), testVersions,
		publicURL{Scheme: "http", Domain: testProjectDomain}, log.New(logs, "", 0))
	c := &clock{at: time.Now()}
	a.signInLimiter.now = c.now
	return handler, s, counting, c, logs
}

// signInFrom posts a sign-in from a peer, with an X-Forwarded-For when it is
// not empty.
func signInFrom(t *testing.T, handler http.Handler, peer, forwardedFor, email, plaintext string) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(signInBody{Email: email, Password: plaintext})
	req := httptest.NewRequest(http.MethodPost, "/platform/sign-in", strings.NewReader(string(body)))
	req.RemoteAddr = peer
	if forwardedFor != "" {
		req.Header.Set("X-Forwarded-For", forwardedFor)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestSignInLockout(t *testing.T) {
	handler, s, counting, c, logs := limitedAPI(t)
	userWithPassword(t, s, "locked@example.com", "the right password")
	userWithPassword(t, s, "other@example.com", "the other password")
	const peer = "203.0.113.7:4000"

	for i := 1; i <= 5; i++ {
		if rec := signInFrom(t, handler, peer, "", "locked@example.com", "wrong"); rec.Code != http.StatusUnauthorized {
			t.Fatalf("wrong password %d = %d, want 401", i, rec.Code)
		}
	}
	reads := counting.hashReads.Load()
	sixth := signInFrom(t, handler, peer, "", "locked@example.com", "wrong")
	if sixth.Code != http.StatusTooManyRequests || sixth.Header().Get("Retry-After") != "900" {
		t.Fatalf("the sixth = %d with Retry-After %q, want 429 and 900: %s", sixth.Code, sixth.Header().Get("Retry-After"), sixth.Body.String())
	}
	right := signInFrom(t, handler, peer, "", "locked@example.com", "the right password")
	if right.Code != http.StatusTooManyRequests {
		t.Fatalf("the right password during the lockout = %d, want 429", right.Code)
	}
	if counting.hashReads.Load() != reads {
		t.Fatalf("a locked email's sign-in read the password hash")
	}
	if rec := signInFrom(t, handler, peer, "", "other@example.com", "the other password"); rec.Code != http.StatusOK {
		t.Fatalf("another email = %d, want 200", rec.Code)
	}

	// An email nobody has locks the same way, with the same answer.
	for range 5 {
		signInFrom(t, handler, "203.0.113.8:4000", "", "nobody@example.com", "wrong")
	}
	unknown := signInFrom(t, handler, "203.0.113.8:4000", "", "nobody@example.com", "wrong")
	known := signInFrom(t, handler, "203.0.113.8:4000", "", "locked@example.com", "wrong")
	if unknown.Code != http.StatusTooManyRequests || unknown.Body.String() != known.Body.String() ||
		unknown.Header().Get("Retry-After") != known.Header().Get("Retry-After") {
		t.Fatalf("an unknown email's lockout differs:\n%d %s\n%d %s", unknown.Code, unknown.Body.String(), known.Code, known.Body.String())
	}

	c.advance(15 * time.Minute)
	if rec := signInFrom(t, handler, peer, "", "locked@example.com", "the right password"); rec.Code != http.StatusOK {
		t.Fatalf("the right password after the lockout = %d, want 200", rec.Code)
	}

	line := `sign-in locked: "locked@example.com" is locked for 15m0s after 5 failed sign-ins, the last from 203.0.113.7`
	if !strings.Contains(logs.String(), line) {
		t.Fatalf("no lockout line in the log:\n%s", logs.String())
	}
	if strings.Contains(logs.String(), "the right password") || strings.Contains(logs.String(), "wrong") {
		t.Fatalf("a password reached the log:\n%s", logs.String())
	}
}

func TestSignInThrottle(t *testing.T) {
	handler, s, counting, c, logs := limitedAPI(t)
	userWithPassword(t, s, "flood@example.com", "the right password")
	// Traefik's pod is trusted, and its header names the client.
	const traefik = "10.42.0.9:4000"

	for i := 1; i <= 20; i++ {
		email := "flood" + string(rune('a'+i)) + "@example.com"
		if rec := signInFrom(t, handler, traefik, "198.51.100.1", email, "wrong"); rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d = %d, want 401", i, rec.Code)
		}
	}
	reads := counting.hashReads.Load()
	rec := signInFrom(t, handler, traefik, "198.51.100.1", "flood@example.com", "the right password")
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "60" {
		t.Fatalf("the 21st = %d with Retry-After %q, want 429 and 60", rec.Code, rec.Header().Get("Retry-After"))
	}
	if counting.hashReads.Load() != reads {
		t.Fatalf("the 21st attempt read the password hash")
	}
	if !strings.Contains(logs.String(), `sign-in throttled: 198.51.100.1 tried more than 20 sign-ins in a minute, the last for "flood@example.com"`) {
		t.Fatalf("no throttle line in the log:\n%s", logs.String())
	}

	// Another client behind the same Traefik is counted on its own.
	if rec := signInFrom(t, handler, traefik, "198.51.100.2", "flood@example.com", "the right password"); rec.Code != http.StatusOK {
		t.Fatalf("another client = %d, want 200", rec.Code)
	}

	// A peer outside the cluster cannot claim another address: the forged
	// header is ignored, so its own address is the one that runs out.
	const outsider = "203.0.113.9:4000"
	for i := 1; i <= 20; i++ {
		forged := "192.0.2." + string(rune('0'+i%10))
		signInFrom(t, handler, outsider, forged, "nobody@example.com", "wrong")
	}
	if rec := signInFrom(t, handler, outsider, "192.0.2.200", "flood@example.com", "the right password"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("an outsider with a forged X-Forwarded-For = %d, want 429", rec.Code)
	}

	c.advance(time.Minute)
	if rec := signInFrom(t, handler, traefik, "198.51.100.1", "flood@example.com", "the right password"); rec.Code != http.StatusOK {
		t.Fatalf("a minute later = %d, want 200", rec.Code)
	}
}

package main

import (
	"net/netip"
	"strings"
	"sync"
	"time"
)

// signInLimits are how many sign-ins the API takes before it refuses them.
type signInLimits struct {
	// maxFailures wrong sign-ins within lockout lock the email for lockout.
	maxFailures int
	lockout     time.Duration
	// attemptsPerMinute is how many sign-ins one client address may try in a
	// minute, right or wrong.
	attemptsPerMinute int
}

var defaultSignInLimits = signInLimits{maxFailures: 5, lockout: 15 * time.Minute, attemptsPerMinute: 20}

const addressWindow = time.Minute

// signInLimiter counts sign-ins in memory. A restart forgets the counts, and
// only an operator can restart the API.
type signInLimiter struct {
	limits signInLimits
	now    func() time.Time

	mu        sync.Mutex
	emails    map[string]*emailRecord
	addresses map[netip.Addr]*addressRecord
	sweptAt   time.Time
}

type emailRecord struct {
	failures    []time.Time
	lockedUntil time.Time
}

type addressRecord struct {
	attempts []time.Time
	// throttled is set once the address is refused, so a flood logs one line
	// per window and not one per request.
	throttled bool
}

func newSignInLimiter(limits signInLimits) *signInLimiter {
	return &signInLimiter{
		limits:    limits,
		now:       time.Now,
		emails:    map[string]*emailRecord{},
		addresses: map[netip.Addr]*addressRecord{},
	}
}

// emailKey is how an email is counted: the store matches emails regardless of
// case, so the limiter does too.
func emailKey(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// attempt counts one sign-in from an address. It answers how long the address
// has to wait when it is over the limit, and whether this is the attempt that
// put it over.
func (l *signInLimiter) attempt(addr netip.Addr) (wait time.Duration, firstRefusal bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.sweep(now)

	record := l.addresses[addr]
	if record == nil {
		record = &addressRecord{}
		l.addresses[addr] = record
	}
	record.attempts = since(record.attempts, now.Add(-addressWindow))
	if len(record.attempts) < l.limits.attemptsPerMinute {
		record.attempts = append(record.attempts, now)
		record.throttled = false
		return 0, false
	}
	firstRefusal = !record.throttled
	record.throttled = true
	return record.attempts[0].Add(addressWindow).Sub(now), firstRefusal
}

// locked answers how long an email stays locked, zero when it is not.
func (l *signInLimiter) locked(email string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	record := l.emails[emailKey(email)]
	if record == nil {
		return 0
	}
	return max(record.lockedUntil.Sub(l.now()), 0)
}

// failed counts a wrong sign-in for an email, known or not. It answers the
// lockout when this failure is the one that locks it, zero otherwise.
func (l *signInLimiter) failed(email string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	key := emailKey(email)
	record := l.emails[key]
	if record == nil {
		record = &emailRecord{}
		l.emails[key] = record
	}
	record.failures = append(since(record.failures, now.Add(-l.limits.lockout)), now)
	if len(record.failures) < l.limits.maxFailures {
		return 0
	}
	record.failures = nil
	record.lockedUntil = now.Add(l.limits.lockout)
	return l.limits.lockout
}

// succeeded forgets an email's failures.
func (l *signInLimiter) succeeded(email string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.emails, emailKey(email))
}

// sweep drops the records that cannot refuse anything, at most once a minute,
// so the maps hold only the last lockout's worth of emails and addresses.
func (l *signInLimiter) sweep(now time.Time) {
	if now.Sub(l.sweptAt) < addressWindow {
		return
	}
	l.sweptAt = now
	for key, record := range l.emails {
		if !record.lockedUntil.After(now) && len(since(record.failures, now.Add(-l.limits.lockout))) == 0 {
			delete(l.emails, key)
		}
	}
	for addr, record := range l.addresses {
		if len(since(record.attempts, now.Add(-addressWindow))) == 0 {
			delete(l.addresses, addr)
		}
	}
}

// since keeps the times after a moment; they are in order, oldest first.
func since(times []time.Time, after time.Time) []time.Time {
	for i, at := range times {
		if at.After(after) {
			return times[i:]
		}
	}
	return times[:0]
}

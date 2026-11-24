package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"sync"
	"time"
)

// session is one signed-in person: the access token the API gave us, the
// forgery token every write of this session must carry, and the person's email
// for the shell to show. The token never leaves the server.
type session struct {
	id       string
	token    string
	csrf     string
	email    string
	expires  time.Time
	lastUsed time.Time
}

// sessionStore keeps the sessions in memory, like the console does: a restart
// signs everyone out, which is acceptable with one replica.
type sessionStore struct {
	mu       sync.Mutex
	sessions map[string]*session
	now      func() time.Time
	ttl      time.Duration
}

func newSessionStore(ttl time.Duration) *sessionStore {
	return &sessionStore{
		sessions: make(map[string]*session),
		now:      time.Now,
		ttl:      ttl,
	}
}

// create opens a session for a token the API just issued.
func (s *sessionStore) create(token, email string) (*session, error) {
	id, err := randomToken()
	if err != nil {
		return nil, err
	}
	csrf, err := randomToken()
	if err != nil {
		return nil, err
	}
	now := s.now()
	opened := &session{
		id:       id,
		token:    token,
		csrf:     csrf,
		email:    email,
		expires:  now.Add(s.ttl),
		lastUsed: now,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[id] = opened
	return opened, nil
}

// get answers the session an id names, and drops it when it has expired.
func (s *sessionStore) get(id string) (*session, bool) {
	if id == "" {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	found, ok := s.sessions[id]
	if !ok {
		return nil, false
	}
	now := s.now()
	if !found.expires.After(now) {
		delete(s.sessions, id)
		return nil, false
	}
	found.lastUsed = now
	return found, true
}

// drop ends one session, which is what signing out does.
func (s *sessionStore) drop(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, id)
}

// checkCSRF compares a forgery token with the session's in constant time.
func (s *session) checkCSRF(given string) bool {
	if given == "" || s.csrf == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(given), []byte(s.csrf)) == 1
}

// randomToken is 32 random bytes in base64url: a session id, a forgery token.
func randomToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

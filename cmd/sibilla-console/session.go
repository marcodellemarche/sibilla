package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"sync"
	"time"
)

// session is one signed-in browser. The platform access token lives here, on
// the server, and never in the cookie.
type session struct {
	id        string
	token     string
	email     string
	csrf      string
	expiresAt time.Time

	// mu guards the one-time token hand-off: two requests of one browser can
	// reach the same session at once.
	mu       sync.Mutex
	newToken string
	newName  string
}

// keepToken remembers a just-created token for the next page load.
func (s *session) keepToken(plaintext, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.newToken, s.newName = plaintext, name
}

// takeToken returns the remembered token and forgets it.
func (s *session) takeToken() (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	plaintext, name := s.newToken, s.newName
	s.newToken, s.newName = "", ""
	return plaintext, name
}

// sessionStore keeps the sessions in memory: a restart signs everyone out,
// which decision 0014 accepts with one replica.
type sessionStore struct {
	mu       sync.Mutex
	sessions map[string]*session
	ttl      time.Duration
	now      func() time.Time
}

func newSessionStore(ttl time.Duration) *sessionStore {
	return &sessionStore{sessions: make(map[string]*session), ttl: ttl, now: time.Now}
}

// create records a new session for a token and returns it.
func (s *sessionStore) create(token, email string) (*session, error) {
	id, err := randomID()
	if err != nil {
		return nil, err
	}
	csrf, err := randomID()
	if err != nil {
		return nil, err
	}
	session := &session{id: id, token: token, email: email, csrf: csrf, expiresAt: s.now().Add(s.ttl)}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[id] = session
	return session, nil
}

// get returns the session with this id, dropping it when it has expired.
func (s *sessionStore) get(id string) (*session, bool) {
	if id == "" {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.sessions[id]
	if !ok {
		return nil, false
	}
	if !session.expiresAt.After(s.now()) {
		delete(s.sessions, id)
		return nil, false
	}
	return session, true
}

// remove forgets a session.
func (s *sessionStore) remove(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, id)
}

// validCSRF compares a submitted forgery token with the session's, in constant
// time.
func (s *session) validCSRF(submitted string) bool {
	if submitted == "" || s.csrf == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(submitted), []byte(s.csrf)) == 1
}

// randomID draws a URL-safe 32 byte identifier.
func randomID() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

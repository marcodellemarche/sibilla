package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// The application's session routes: the JSON answers it works with, since it has
// no form to carry a forgery token in.

// maxSignInBody bounds the body of a sign-in, which holds an email and a
// password and nothing else.
const maxSignInBody = 64 << 10

// writeJSON answers a JSON body with the status and the type every one of the
// application's routes uses.
func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if body == nil {
		return
	}
	_ = json.NewEncoder(w).Encode(body)
}

// writeRefusal answers the API's own message, so a page shows it as it is.
func writeRefusal(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"message": message})
}

// handleSession answers who is signed in and the token a write has to carry.
func (s *server) handleSession(w http.ResponseWriter, r *http.Request) {
	session, ok := s.currentSession(r)
	if !ok {
		writeRefusal(w, http.StatusUnauthorized, "this console has no session: sign in again")
		return
	}
	s.writeSession(w, session)
}

// sessionAnswer is what the application reads about its own session.
type sessionAnswer struct {
	Email string `json:"email"`
	CSRF  string `json:"csrf"`
	// Platform is the platform's own address, which every project's URL and the
	// commands on the pages are built from.
	Platform string `json:"platform"`
}

func (s *server) writeSession(w http.ResponseWriter, session *session) {
	writeJSON(w, http.StatusOK, sessionAnswer{
		Email: session.email, CSRF: session.csrf, Platform: s.platform.String(),
	})
}

// handleSignIn signs a person in. There is no session yet, so the forgery check
// is the origin's: a JSON body from another site is refused.
func (s *server) handleSignIn(w http.ResponseWriter, r *http.Request) {
	if !s.ownOrigin(r) {
		s.logger.Printf("POST %s refused: the origin is not the console's", r.URL.Path)
		writeRefusal(w, http.StatusForbidden, "the sign-in has to come from the console's own page")
		return
	}
	if contentType(r) != "application/json" {
		writeRefusal(w, http.StatusBadRequest, "the sign-in takes a JSON body with an email and a password")
		return
	}
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	reader := http.MaxBytesReader(w, r.Body, maxSignInBody)
	if err := json.NewDecoder(reader).Decode(&body); err != nil {
		writeRefusal(w, http.StatusBadRequest, "the sign-in takes a JSON body with an email and a password")
		return
	}
	email := strings.TrimSpace(body.Email)
	if email == "" || body.Password == "" {
		writeRefusal(w, http.StatusBadRequest, "an email and a password are required")
		return
	}

	token, err := s.api.signIn(r.Context(), email, body.Password)
	if err != nil {
		var refused *apiError
		if errors.As(err, &refused) && refused.Status >= 400 && refused.Status < 500 {
			writeRefusal(w, refused.Status, refused.Message)
			return
		}
		s.logger.Printf("sign in: %v", err)
		writeRefusal(w, http.StatusBadGateway, err.Error())
		return
	}

	session, err := s.sessions.create(token, email)
	if err != nil {
		s.logger.Printf("create a session: %v", err)
		writeRefusal(w, http.StatusInternalServerError, "the console cannot sign you in right now")
		return
	}
	s.setCookie(w, r, sessionCookie, session.id)
	s.writeSession(w, session)
}

// handleSignOut revokes the session's token and forgets the session.
func (s *server) handleSignOut(w http.ResponseWriter, r *http.Request) {
	if !s.ownOrigin(r) {
		s.logger.Printf("POST %s refused: the origin is not the console's", r.URL.Path)
		writeRefusal(w, http.StatusForbidden, "the sign-out has to come from the console's own page")
		return
	}
	session, ok := s.currentSession(r)
	if !ok {
		s.clearCookie(w, sessionCookie)
		writeRefusal(w, http.StatusUnauthorized, "this console has no session: sign in again")
		return
	}
	if !session.validCSRF(r.Header.Get(csrfHeader)) {
		writeRefusal(w, http.StatusForbidden, "this request carries no forgery token")
		return
	}
	// Revoking the token is what ends the session: a forgotten session here
	// would leave a working token behind.
	if err := s.api.signOut(r.Context(), session.token); err != nil {
		s.logger.Printf("sign out: %v", err)
		writeRefusal(w, http.StatusBadGateway, "the platform API could not sign you out: "+err.Error())
		return
	}
	s.endSession(w, session)
	writeJSON(w, http.StatusOK, map[string]string{"message": "signed out"})
}

// handleSignOutForm is the sign-out of the template pages' header.
func (s *server) handleSignOutForm(w http.ResponseWriter, r *http.Request, session *session) {
	if err := s.api.signOut(r.Context(), session.token); err != nil {
		s.logger.Printf("sign out: %v", err)
		s.render(w, r, session, http.StatusBadGateway, "error.html", page{
			Error: "the platform API could not sign you out: " + err.Error(),
		})
		return
	}
	s.endSession(w, session)
	http.Redirect(w, r, "/sign-in", http.StatusSeeOther)
}

// ownOrigin reports whether a request comes from the console's own page, which
// is what a browser sends and another site cannot forge without the browser
// refusing to send its body.
func (s *server) ownOrigin(r *http.Request) bool {
	return r.Header.Get("Origin") == s.origin
}

// contentType is the media type of a request's body, without its parameters.
func contentType(r *http.Request) string {
	value, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")
	return strings.ToLower(strings.TrimSpace(value))
}

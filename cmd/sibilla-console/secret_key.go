package main

import (
	"errors"
	"net/http"
)

// The one answer the browser may see a project's secret key in. The keys route
// the proxy forwards holds the publishable key only, so the secret one is asked
// for here, once, when a person presses Reveal.

// handleSecretKey answers one project's secret key and nothing else of the keys.
// It is checked like a write: a session, its forgery token and the console's
// own origin, so another site cannot read the key through an open page.
func (s *server) handleSecretKey(w http.ResponseWriter, r *http.Request) {
	session, ok := s.currentSession(r)
	if !ok {
		writeRefusal(w, http.StatusUnauthorized, "this console has no session: sign in again")
		return
	}
	if !s.ownOrigin(r) {
		s.logger.Printf("POST %s refused: the origin is not the console's", r.URL.Path)
		writeRefusal(w, http.StatusForbidden, "this request does not come from the console's own page")
		return
	}
	if !session.validCSRF(r.Header.Get(csrfHeader)) {
		s.logger.Printf("POST %s refused: no forgery token", r.URL.Path)
		writeRefusal(w, http.StatusForbidden, "this request carries no forgery token")
		return
	}
	ref := r.PathValue("ref")
	if !refShape.MatchString(ref) {
		writeRefusal(w, http.StatusNotFound, "there is no project with that ref")
		return
	}

	key, err := s.api.secretKey(r.Context(), session.token, ref)
	if err != nil {
		// The key itself never reaches the log: the message of a failure is the
		// API's own, and a failure is never about the key's value.
		s.logger.Printf("read the secret key of %q: %v", ref, err)
		var refused *apiError
		switch {
		case errors.As(err, &refused) && refused.unauthorized():
			s.endSession(w, session)
			writeRefusal(w, http.StatusUnauthorized, refused.Message)
		case errors.As(err, &refused) && refused.Status == http.StatusNotFound:
			writeRefusal(w, http.StatusNotFound, refused.Message)
		case errors.As(err, &refused) && refused.Status == http.StatusConflict:
			writeRefusal(w, http.StatusConflict, refused.Message)
		case errors.As(err, &refused):
			writeRefusal(w, http.StatusBadGateway, refused.Message)
		default:
			writeRefusal(w, http.StatusBadGateway, err.Error())
		}
		return
	}
	// writeJSON sets no-store: the answer is about one session's project and is
	// worth nothing to a cache.
	writeJSON(w, http.StatusOK, map[string]string{"api_key": key})
}

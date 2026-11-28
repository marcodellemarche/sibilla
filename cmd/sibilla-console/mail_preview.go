package main

import (
	"net/http"
	"strings"
)

// mailPreviewPath is the preview's address, the one path of the console a page may frame.
const mailPreviewPath = "/_console/mail-preview"

// maxMailPreview bounds a preview's form: a template is at most 100 KiB, and
// the sample data and the form's own encoding fit in the rest.
const maxMailPreview = 512 << 10

// mailPreviewPolicy is the preview's own policy. The page's would block the
// template's inline styles, and a frame of the page's origin inherits it, so the
// preview is a document of its own: sandboxed, with nothing to fetch, no form
// to send and no page but the console's to frame it.
const mailPreviewPolicy = "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:; form-action 'none'; base-uri 'none'; frame-ancestors 'self'"

// handleMailPreview answers the HTML a mail page posts, as a document of its
// own for the preview frame. It is a form's post, so the forgery token is a
// field of it.
func (s *server) handleMailPreview(w http.ResponseWriter, r *http.Request) {
	session, ok := s.currentSession(r)
	if !ok {
		writeRefusal(w, http.StatusUnauthorized, "this console has no session: sign in again")
		return
	}
	if !s.ownOrigin(r) && !sameOriginForm(r) {
		s.logger.Printf("POST %s refused: the origin is not the console's", r.URL.Path)
		writeRefusal(w, http.StatusForbidden, "this request does not come from the console's own page")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxMailPreview)
	if contentType(r) != "application/x-www-form-urlencoded" || r.ParseForm() != nil {
		writeRefusal(w, http.StatusBadRequest, "a preview is a form with the mail's HTML")
		return
	}
	if !session.validCSRF(r.PostForm.Get("csrf")) {
		s.logger.Printf("POST %s refused: no forgery token", r.URL.Path)
		writeRefusal(w, http.StatusForbidden, "this request carries no forgery token")
		return
	}
	header := w.Header()
	header.Set("Content-Security-Policy", mailPreviewPolicy)
	header.Set("X-Frame-Options", "SAMEORIGIN")
	header.Set("Content-Type", "text/html; charset=utf-8")
	header.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(strings.TrimSpace(r.PostForm.Get("html"))))
}

// sameOriginForm says a form of the console's own page sent the request. The
// console's Referrer-Policy is no-referrer, under which a browser sends a form's
// post with "Origin: null", so the browser's own Sec-Fetch-Site, which a page
// cannot set, says where it came from.
func sameOriginForm(r *http.Request) bool {
	return r.Header.Get("Origin") == "null" && r.Header.Get("Sec-Fetch-Site") == "same-origin"
}

package main

// The internal listener: what only the cluster reaches, on a port no Ingress
// names. A project's auth fetches its mail templates from here with a plain
// GET and no credentials, so the URL itself carries the template's digest.

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"log"
	"net/http"
	"slices"

	"sibilla/internal/engine"
	"sibilla/internal/store"
)

// internalPort is the internal listener's port, on the API's Service too.
const internalPort = 8081

func mailTemplateDigest(template string) string {
	sum := sha256.Sum256([]byte(template))
	return hex.EncodeToString(sum[:])
}

// newInternalHandler builds the internal listener's one route.
func newInternalHandler(b backend, logger *log.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+engine.MailTemplatePath("{ref}", "{kind}", "{digest}"), func(w http.ResponseWriter, r *http.Request) {
		serveMailTemplate(w, r, b, logger)
	})
	return mux
}

// serveMailTemplate answers a project's template only while it is the one the
// digest names: a template that changed is a new URL in a new rollout, and the
// old URL answers 404, on which GoTrue keeps the copy it has.
func serveMailTemplate(w http.ResponseWriter, r *http.Request, b backend, logger *log.Logger) {
	ref, kind, digest := r.PathValue("ref"), r.PathValue("kind"), r.PathValue("digest")
	if engine.ValidateRef(ref) != nil || !slices.Contains(store.MailKinds, kind) {
		http.NotFound(w, r)
		return
	}
	template, err := b.ProjectMailTemplate(r.Context(), ref, kind)
	if err != nil {
		logger.Printf("read the %s template of %s: %v", kind, ref, err)
		http.Error(w, "cannot read the template", http.StatusInternalServerError)
		return
	}
	if template == "" || subtle.ConstantTimeCompare([]byte(mailTemplateDigest(template)), []byte(digest)) != 1 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(template))
}

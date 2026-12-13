package main

// The internal listener: what only the cluster reaches, on a port no Ingress
// names. A project's auth fetches its mail templates from here with a plain
// GET and no credentials, so the URL itself carries the template's digest.

import (
	"context"
	"crypto/subtle"
	"errors"
	"log"
	"net/http"
	"slices"

	"sibilla/internal/engine"
	"sibilla/internal/store"
)

// internalPort is the internal listener's port, on the API's Service too.
const internalPort = 8081

// newInternalHandler builds the internal listener's one route.
func newInternalHandler(b backend, logger *log.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+engine.MailTemplatePath("{ref}", "{kind}", "{digest}"), func(w http.ResponseWriter, r *http.Request) {
		serveMailTemplate(w, r, b, logger)
	})
	return mux
}

// serveMailTemplate answers a project's template only while the digest names it:
// a changed one is a new URL, and on the old URL's 404 GoTrue keeps its copy.
func serveMailTemplate(w http.ResponseWriter, r *http.Request, b backend, logger *log.Logger) {
	ref, kind, digest := r.PathValue("ref"), r.PathValue("kind"), r.PathValue("digest")
	if engine.ValidateRef(ref) != nil || !slices.Contains(store.MailKinds, kind) {
		http.NotFound(w, r)
		return
	}
	template, err := projectMailTemplate(r.Context(), b, ref, kind)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		logger.Printf("read the %s template of %s: %v", kind, ref, err)
		http.Error(w, "cannot read the template", http.StatusInternalServerError)
		return
	}
	if subtle.ConstantTimeCompare([]byte(engine.MailTemplateDigest(template)), []byte(digest)) != 1 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(template))
}

// projectMailTemplate is the HTML GoTrue sends for one of a project's mails:
// the project's own, or the platform's default in the project's name.
func projectMailTemplate(ctx context.Context, b backend, ref, kind string) (string, error) {
	own, err := b.ProjectMailTemplate(ctx, ref, kind)
	if err != nil || own != "" {
		return own, err
	}
	project, err := b.ProjectByRef(ctx, ref)
	if err != nil {
		return "", err
	}
	if project.DeletedAt != nil {
		return "", store.ErrNotFound
	}
	_, html, err := engine.DefaultMail(kind, project.Name)
	return html, err
}

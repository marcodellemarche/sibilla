// Package main is the console: a React application served as static files, with
// the session and the access token kept on the server, plus the pages that have
// not moved into it yet.
package main

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"sibilla/docs/design"
	platformconfig "sibilla/internal/config"
)

// appFiles is the application Vite built. A clean checkout holds a placeholder
// only, so the binary compiles without Node; the console then says so.
//
//go:embed all:web/dist
var appFiles embed.FS

//go:embed templates/*.html
var templateFiles embed.FS

//go:embed static/console.css
var staticFiles embed.FS

// sessionCookie is the host-only cookie holding the session id. The access
// token itself never leaves the server.
const sessionCookie = "sibilla_session"

// csrfHeader carries the forgery token of a request the application makes.
const csrfHeader = "X-Sibilla-CSRF"

// page is what every remaining template receives.
type page struct {
	Title  string
	Email  string
	CSRF   string
	Error  string
	Notice string
	// NoticeKind is the notice's kind: info, success, warning or danger.
	NoticeKind string
	Data       any
	Path       string
	Console    string
}

// server is the console's HTTP side.
type server struct {
	api      *client
	sessions *sessionStore
	tmpl     *template.Template
	logger   *log.Logger
	// app is the built application, and indexHTML its entry point. Both are
	// empty in a binary built without the application.
	app       fs.FS
	indexHTML []byte
	// secureCookies is nil to decide per request from the scheme.
	secureCookies *bool
	// consoleURL is the console's own public URL, from SIBILLA_CONSOLE_URL.
	consoleURL string
	// origin is that URL's scheme and host with its port: what the Origin
	// header of a write has to be.
	origin string
	// platform is where the platform answers, derived from consoleURL.
	platform platformconfig.Address
	// policy is the Content-Security-Policy on every answer.
	policy string
}

func newServer(api *client, sessions *sessionStore, logger *log.Logger, secureCookies *bool, consoleURL string) (*server, error) {
	platform, err := parseConsoleURL(consoleURL)
	if err != nil {
		return nil, err
	}
	tmpl, err := template.New("").Funcs(template.FuncMap{
		"when":       formatTime,
		"statusText": statusText,
		"statusKind": statusKind,
		"size":       formatSize,
		"noticeWord": noticeWord,
		"plural":     plural,
		"dict":       dict,
	}).ParseFS(templateFiles, "templates/*.html")
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimRight(consoleURL, "/")
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return nil, err
	}
	srv := &server{
		api: api, sessions: sessions, tmpl: tmpl, logger: logger,
		secureCookies: secureCookies, consoleURL: trimmed,
		origin: parsed.Scheme + "://" + parsed.Host, platform: platform,
	}
	srv.policy = contentSecurityPolicy(platform)
	srv.app, srv.indexHTML = builtApplication(appFiles)
	return srv, nil
}

// builtApplication reads the application Vite wrote, when it is there. The
// placeholder a clean checkout carries has no index.html, and the console says
// so instead of serving an empty page.
func builtApplication(files fs.FS) (fs.FS, []byte) {
	app, err := fs.Sub(files, "web/dist")
	if err != nil {
		return nil, nil
	}
	index, err := fs.ReadFile(app, "index.html")
	if err != nil {
		return app, nil
	}
	return app, index
}

// contentSecurityPolicy is the policy on every answer: nothing from outside the
// console, no inline script and no eval, and the only thing a console page may
// frame is a project's Studio.
func contentSecurityPolicy(platform platformconfig.Address) string {
	studio := "https://*.studio." + platform.Host()
	if platform.Port() != "" {
		studio += ":" + platform.Port()
	}
	return "default-src 'self'; frame-src " + studio + "; frame-ancestors 'none'; base-uri 'none'; form-action 'self'; object-src 'none'"
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)

	// The application's own routes: its entry point, and the API and session
	// routes it calls.
	mux.HandleFunc("GET /{$}", s.handleApp)
	mux.HandleFunc("GET /sign-in", s.handleApp)
	mux.HandleFunc("GET /projects", s.handleApp)
	mux.HandleFunc("GET /projects/{ref}", s.handleApp)
	mux.HandleFunc("GET /projects/{ref}/{section}", s.handleApp)
	mux.HandleFunc("GET /_console/session", s.handleSession)
	mux.HandleFunc("POST /_console/sign-in", s.handleSignIn)
	mux.HandleFunc("POST /_console/sign-out", s.handleSignOut)

	// The application's own files, and the design system's.
	mux.HandleFunc("GET /assets/{file...}", s.handleAsset)
	mux.HandleFunc("GET /static/{name}", s.handleStatic)

	// The pages that keep their templates.
	mux.HandleFunc("GET /projects/{ref}/site", s.withSession(s.handleSite))
	mux.HandleFunc("POST /projects/{ref}/site/rollback", s.withSession(s.handleSiteRollback))
	mux.HandleFunc("GET /projects/{ref}/studio", s.withSession(s.handleStudio))
	mux.HandleFunc("GET /access-tokens", s.withSession(s.handleAccessTokens))
	mux.HandleFunc("POST /access-tokens", s.withSession(s.handleAccessTokenCreate))
	mux.HandleFunc("POST /access-tokens/{id}/revoke", s.withSession(s.handleAccessTokenRevoke))
	mux.HandleFunc("POST /sign-out", s.withSession(s.handleSignOutForm))

	// The pages the application replaced.
	mux.HandleFunc("GET /organizations", redirectToProjects)
	mux.HandleFunc("GET /organizations/{slug}/projects", redirectToProjects)

	// Anything else is not a page of the application, so it is a 404 with a page
	// of its own rather than the application's entry point.
	mux.HandleFunc("/", s.handleNotFound)

	return s.withHeaders(s.logRequests(s.dispatch(mux)))
}

// dispatch sends the API's paths to the allow list before the mux sees them: the
// mux cleans a path and answers a redirect for one that climbs, and a path the
// console does not forward has to be a refusal, never a redirect.
func (s *server) dispatch(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		escaped := r.URL.EscapedPath()
		if escaped == "/api" || strings.HasPrefix(escaped, "/api/") {
			s.handleAPI(w, r)
			return
		}
		// A path under /assets/ that climbs or escapes is not a file, and the
		// mux would answer it with a redirect to a cleaned path: it is a 404.
		if strings.HasPrefix(escaped, "/assets/") && suspiciousPath(escaped) != "" {
			http.NotFound(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func redirectToProjects(w http.ResponseWriter, r *http.Request) {
	// 303, not 301: a browser keeps a permanent redirect forever, and the page
	// the application serves moves again as soon as a task moves it.
	http.Redirect(w, r, "/projects", http.StatusSeeOther)
}

// withHeaders puts the headers every answer carries on it, refusals included.
func (s *server) withHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		header.Set("Content-Security-Policy", s.policy)
		header.Set("X-Frame-Options", "DENY")
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

func (s *server) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte("ok"))
}

// --- the application --------------------------------------------------------------

// handleApp answers one of the application's pages with its entry point. The
// routes above are the shapes a page has, so the API, the session routes, the
// static files and the assets never fall back to the application.
func (s *server) handleApp(w http.ResponseWriter, r *http.Request) {
	if s.indexHTML == nil {
		http.Error(w, "this console was built without its application: build it with make console-web", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Every page is about one session, so no page is worth caching.
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(s.indexHTML)
}

// handleNotFound answers a path that is not a page of the application. It is not
// the application's entry point: a person who mistyped an address gets a page
// that says so, and a browser never mistakes a wrong address for a route.
func (s *server) handleNotFound(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNotFound)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = io.WriteString(w, notFoundHTML)
}

// notFoundHTML is that page: the design system's look, with no script and no
// stylesheet of the application, since there is nothing of it to run.
const notFoundHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="dark light">
<title>Not found · Sibilla</title>
<link rel="stylesheet" href="/static/tokens.css">
<link rel="stylesheet" href="/static/console.css">
</head>
<body>
<header class="site-header"><a class="brand" href="/projects"><img src="/static/mark.svg" alt="" width="16" height="16">Sibilla</a></header>
<div class="page-header"><h1>This page does not exist</h1></div>
<p>The console has no page at this address.</p>
<p><a href="/projects">Go to your projects</a></p>
</body>
</html>
`

// assetTypes is the type of every file the build writes, by extension. It is
// written here rather than read from the host, so a container without a mime
// database answers the same.
var assetTypes = map[string]string{
	".css":   "text/css; charset=utf-8",
	".js":    "text/javascript; charset=utf-8",
	".json":  "application/json",
	".map":   "application/json",
	".svg":   "image/svg+xml",
	".txt":   "text/plain; charset=utf-8",
	".woff2": "font/woff2",
}

// handleAsset serves one file the build wrote. Its name carries a hash of its
// bytes, so it never changes: a browser may keep it for a year. The build also
// writes a gzipped copy, which is what a browser asking for one gets.
func (s *server) handleAsset(w http.ResponseWriter, r *http.Request) {
	// The route's own prefix is part of the file's name in the build's output,
	// which is what the entry point asks for.
	name := path.Clean("/" + r.PathValue("file"))
	name = strings.TrimPrefix(name, "/")
	if name == "" || name == "." || strings.HasPrefix(name, "..") || !fs.ValidPath(name) {
		http.NotFound(w, r)
		return
	}
	name = path.Join("assets", name)
	contentType, known := assetTypes[strings.ToLower(path.Ext(name))]
	if !known {
		http.NotFound(w, r)
		return
	}
	body, err := fs.ReadFile(s.app, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	compressed := false
	if acceptsGzip(r) {
		if gzipped, err := fs.ReadFile(s.app, name+".gz"); err == nil {
			body, compressed = gzipped, true
		}
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("Vary", "Accept-Encoding")
	if compressed {
		w.Header().Set("Content-Encoding", "gzip")
	}
	http.ServeContent(w, r, path.Base(name), time.Time{}, bytes.NewReader(body))
}

// acceptsGzip reads the encodings a request takes, honouring a refusal: a q of
// zero is a refusal, and anything else above zero is not.
func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		encoding, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if !strings.EqualFold(strings.TrimSpace(encoding), "gzip") {
			continue
		}
		return qualityOf(params) > 0
	}
	return false
}

// qualityOf reads a parameter list's q, which is 1 when it says nothing.
func qualityOf(params string) float64 {
	for _, param := range strings.Split(params, ";") {
		name, value, ok := strings.Cut(strings.TrimSpace(param), "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(name), "q") {
			continue
		}
		quality, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		if err != nil {
			// A q we cannot read is no refusal we can honour, so it is taken.
			return 1
		}
		return quality
	}
	return 1
}

// --- the design system's files ----------------------------------------------------

// staticFile is one file the console serves itself: the design system's tokens
// and mark, and its own stylesheet.
type staticFile struct {
	body        []byte
	contentType string
	etag        string
}

// static is what /static/ serves, by name. The bodies come from the design
// system's own files, embedded at build time, so there is no copy to drift.
var static = map[string]staticFile{
	"tokens.css":  newStaticFile(design.TokensCSS, "text/css; charset=utf-8"),
	"mark.svg":    newStaticFile(design.MarkSVG, "image/svg+xml"),
	"console.css": newStaticFile(mustReadStatic("static/console.css"), "text/css; charset=utf-8"),
}

func mustReadStatic(name string) []byte {
	body, err := staticFiles.ReadFile(name)
	if err != nil {
		panic("the console embeds no " + name + ": " + err.Error())
	}
	return body
}

func newStaticFile(body []byte, contentType string) staticFile {
	sum := sha256.Sum256(body)
	return staticFile{body: body, contentType: contentType, etag: `"` + hex.EncodeToString(sum[:16]) + `"`}
}

// handleStatic serves one of those files without a session: a stylesheet is
// fetched before there is one. Every use revalidates, so a deploy of a new
// console is visible at once.
func (s *server) handleStatic(w http.ResponseWriter, r *http.Request) {
	file, ok := static[r.PathValue("name")]
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", file.contentType)
	w.Header().Set("Cache-Control", "public, max-age=0, must-revalidate")
	w.Header().Set("ETag", file.etag)
	// ServeContent answers the If-None-Match against the tag above, and a HEAD
	// as well as a GET. A zero time is no modification time, so no
	// Last-Modified is sent.
	http.ServeContent(w, r, r.PathValue("name"), time.Time{}, bytes.NewReader(file.body))
}

// --- sessions ---------------------------------------------------------------------

// currentSession reads the session the request's cookie names.
func (s *server) currentSession(r *http.Request) (*session, bool) {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil, false
	}
	return s.sessions.get(cookie.Value)
}

// withSession refuses a request without a live session, and checks the forgery
// token of a state-changing one. It is the template pages' guard: the
// application asks for JSON and gets a 401 instead.
func (s *server) withSession(next func(http.ResponseWriter, *http.Request, *session)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		session, ok := s.currentSession(r)
		if !ok {
			s.clearCookie(w, sessionCookie)
			http.Redirect(w, r, signInPath(r.URL.RequestURI()), http.StatusSeeOther)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if err := r.ParseForm(); err != nil {
				s.render(w, r, session, http.StatusBadRequest, "error.html", page{Error: "the form is not readable"})
				return
			}
			if !session.validCSRF(r.PostFormValue("csrf")) {
				s.render(w, r, session, http.StatusForbidden, "error.html", page{
					Error: "the form had no valid cross-site request forgery token, so nothing was changed",
				})
				return
			}
		}
		next(w, r, session)
	}
}

// signInPath is where a person without a session is sent: the sign-in page,
// carrying the page they asked for so they land there afterwards.
func signInPath(requestURI string) string {
	if requestURI == "" || requestURI == "/" || strings.HasPrefix(requestURI, "/sign-in") {
		return "/sign-in"
	}
	return "/sign-in?next=" + url.QueryEscape(requestURI)
}

// setCookie writes a host-only cookie. Secure is on when the console is served
// over HTTPS, which the configuration can force.
func (s *server) setCookie(w http.ResponseWriter, r *http.Request, name, value string) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.isSecure(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *server) clearCookie(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *server) isSecure(r *http.Request) bool {
	if s.secureCookies != nil {
		return *s.secureCookies
	}
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// --- the pages that keep their templates ------------------------------------------

// sitePage is what site.html receives.
type sitePage struct {
	Project  project
	Platform string
	URL      string
	// Live is the number of the deploy that is serving, nil when none is.
	Live *int
	// LiveDeploy is the live deploy when it is among the listed ones.
	LiveDeploy *siteDeploy
	Rows       []deployRow
	// Truncated says the API listed only its newest deploys.
	Truncated bool
	// Healthy says the site can be changed: a project that is not healthy
	// answers 409 on both routes.
	Healthy bool
}

// deployRow is one deploy of the list and the button that moves to it, empty on
// the deploy that is live.
type deployRow struct {
	Deploy siteDeploy
	Button string
}

// handleSite shows a project's site: where it answers, which deploy is live and
// the list of its deploys.
func (s *server) handleSite(w http.ResponseWriter, r *http.Request, session *session) {
	ref := r.PathValue("ref")
	shown, err := s.api.project(r.Context(), session.token, ref)
	if err != nil {
		s.apiFailure(w, r, session, err, "the project")
		return
	}
	view := sitePage{
		Project:  shown,
		Platform: s.platform.String(),
		Healthy:  shown.Status == "ACTIVE_HEALTHY",
	}
	if !view.Healthy {
		// Both site routes answer 409 before that, so the page offers no
		// command that would only fail.
		s.render(w, r, session, http.StatusOK, "site.html", page{Data: view})
		return
	}
	shownSite, err := s.api.site(r.Context(), session.token, ref)
	if err != nil {
		s.apiFailure(w, r, session, err, "the site")
		return
	}
	view.URL = shownSite.URL
	view.Live = shownSite.Live
	view.Truncated = len(shownSite.Deploys) >= siteLimit
	view.Rows = make([]deployRow, 0, len(shownSite.Deploys))
	for _, deploy := range shownSite.Deploys {
		row := deployRow{Deploy: deploy}
		switch {
		case deploy.Live:
			live := deploy
			view.LiveDeploy = &live
		case shownSite.Live != nil && deploy.Number < *shownSite.Live:
			row.Button = fmt.Sprintf("Roll back to deploy %d", deploy.Number)
		default:
			row.Button = fmt.Sprintf("Make deploy %d live", deploy.Number)
		}
		view.Rows = append(view.Rows, row)
	}
	s.render(w, r, session, http.StatusOK, "site.html", page{Data: view})
}

// unconfirmedRollback is what the Site page says when the platform did not
// confirm the rollback: a 5xx, no answer, or an answer about another deploy.
const unconfirmedRollback = "the platform did not confirm the rollback, so it may have happened: the list below says which deploy is live"

// handleSiteRollback makes a deploy live. No confirmation is asked: a rollback
// is undone by a rollback. Both a success and a refusal land on the Site page,
// which says what happened once.
func (s *server) handleSiteRollback(w http.ResponseWriter, r *http.Request, session *session) {
	ref := r.PathValue("ref")
	target := "/projects/" + url.PathEscape(ref) + "/site"

	number, err := deployNumber(r.PostFormValue("number"))
	if err != nil {
		session.keepNotice("danger", err.Error())
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	deployed, err := s.api.rollbackSite(r.Context(), session.token, ref, number)
	if err != nil {
		var refused *apiError
		switch {
		case errors.As(err, &refused) && refused.unauthorized():
			s.apiFailure(w, r, session, err, "the rollback")
			return
		case errors.As(err, &refused) && refused.Status >= 400 && refused.Status < 500:
			session.keepNotice("danger", refused.Message)
		default:
			s.logger.Printf("roll back the site of %q: %v", ref, err)
			session.keepNotice("warning", unconfirmedRollback)
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}
	// A 2xx that does not name the deploy asked for leaves the same doubt as
	// no answer at all: something moved, but not what the form said.
	if deployed.Number != number {
		s.logger.Printf("roll back the site of %q: the answer names deploy %d, not %d", ref, deployed.Number, number)
		session.keepNotice("warning", unconfirmedRollback)
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}
	session.keepNotice("success", fmt.Sprintf("deploy %d is live", deployed.Number))
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// studioSections is the Studio page each section of the project's menu opens.
// The paths are the ones self-hosted Studio answers, which are not the hosted
// dashboard's.
var studioSections = map[string]string{
	"database":  "/project/default/editor",
	"sql":       "/project/default/sql/new",
	"policies":  "/project/default/database/policies",
	"users":     "/project/default/auth/users",
	"storage":   "/project/default/storage/files",
	"functions": "/project/default/functions",
	"realtime":  "/project/default/realtime/inspector",
}

// handleStudio hands the browser to the project's Studio: the API makes a
// one-time ticket and the redirect carries it to the Studio host, which turns it
// into a session cookie of its own.
func (s *server) handleStudio(w http.ResponseWriter, r *http.Request, session *session) {
	ref := r.PathValue("ref")
	studioPath := ""
	if raw := r.URL.Query().Get("section"); raw != "" {
		known, ok := studioSections[raw]
		if !ok {
			s.render(w, r, session, http.StatusBadRequest, "error.html", page{
				Error: "there is no Studio section called " + strconv.Quote(raw) + ": the sections are database, sql, policies, users, storage, functions and realtime",
			})
			return
		}
		studioPath = known
	}
	target, err := s.api.studioTicket(r.Context(), session.token, ref, studioPath)
	if err != nil {
		s.apiFailure(w, r, session, err, "the Studio hand-off")
		return
	}
	// The address is the API's, not the user's: no open redirect.
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (s *server) handleAccessTokens(w http.ResponseWriter, r *http.Request, session *session) {
	tokens, err := s.api.accessTokens(r.Context(), session.token)
	if err != nil {
		s.apiFailure(w, r, session, err, "the access tokens")
		return
	}
	// The newly created token is shown once, on the page this same session
	// renders next, and forgotten as soon as it has been rendered.
	plaintext, name := session.takeToken()
	s.render(w, r, session, http.StatusOK, "access-tokens.html", page{
		Data: struct {
			Tokens   []accessToken
			NewToken string
			NewName  string
		}{
			Tokens:   tokens,
			NewToken: plaintext,
			NewName:  name,
		},
	})
}

func (s *server) handleAccessTokenCreate(w http.ResponseWriter, r *http.Request, session *session) {
	name := strings.TrimSpace(r.PostFormValue("name"))
	if name == "" {
		session.keepNotice("danger", "a token needs a name")
		http.Redirect(w, r, "/access-tokens", http.StatusSeeOther)
		return
	}
	_, plaintext, err := s.api.createAccessToken(r.Context(), session.token, name)
	if err != nil {
		s.apiFailure(w, r, session, err, "the access token")
		return
	}
	session.keepToken(plaintext, name)
	http.Redirect(w, r, "/access-tokens", http.StatusSeeOther)
}

func (s *server) handleAccessTokenRevoke(w http.ResponseWriter, r *http.Request, session *session) {
	id := r.PathValue("id")
	if err := s.api.revokeAccessToken(r.Context(), session.token, id); err != nil {
		s.apiFailure(w, r, session, err, "the access token")
		return
	}
	session.keepNotice("success", "the access token is revoked")
	http.Redirect(w, r, "/access-tokens", http.StatusSeeOther)
}

// --- rendering --------------------------------------------------------------------

// apiFailure shows the API's own message on the page instead of swallowing it.
// A refused token ends the session: nothing else would work with it.
func (s *server) apiFailure(w http.ResponseWriter, r *http.Request, session *session, err error, what string) {
	var refused *apiError
	if errors.As(err, &refused) && refused.unauthorized() {
		s.endSession(w, session)
		http.Redirect(w, r, "/sign-in", http.StatusSeeOther)
		return
	}
	s.logger.Printf("read %s: %v", what, err)
	s.render(w, r, session, http.StatusBadGateway, "error.html", page{Error: err.Error()})
}

// endSession forgets a session and its cookie.
func (s *server) endSession(w http.ResponseWriter, session *session) {
	s.sessions.remove(session.id)
	s.clearCookie(w, sessionCookie)
}

func (s *server) render(w http.ResponseWriter, r *http.Request, session *session, status int, name string, p page) {
	p.Path = r.URL.Path
	if session != nil {
		p.CSRF = session.csrf
		p.Email = session.email
		// A notice is shown once, on the next page this session renders.
		kept := session.takeNotice()
		p.Notice, p.NoticeKind = kept.Message, kept.Kind
	}
	if p.Console == "" {
		p.Console = s.consoleURL
	}
	if p.Title == "" {
		p.Title = pageTitle(name)
	}
	if name == "site.html" {
		if data, ok := p.Data.(sitePage); ok {
			p.Title = "Site of " + data.Project.Name
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// No page is worth caching: every one of them is about one session.
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := s.tmpl.ExecuteTemplate(w, name, p); err != nil {
		s.logger.Printf("render %s: %v", name, err)
	}
}

// --- logging ----------------------------------------------------------------------

// logRequests writes one line per request: method, path, status, duration. The
// cookie, the token and the body never reach it.
func (s *server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		recorder := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(recorder, r)
		s.logger.Printf("%s %s %d %s", r.Method, r.URL.Path, recorder.status, time.Since(started).Round(time.Microsecond))
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

// --- helpers ----------------------------------------------------------------------

// formatTime is a time as a person reads it: in UTC, saying so, so the same
// deploy reads the same in every browser and every log.
func formatTime(at *time.Time) string {
	if at == nil {
		return ""
	}
	return at.UTC().Format("2006-01-02 15:04") + " UTC"
}

// formatSize is a byte count in B, KiB or MiB, with one decimal at most.
func formatSize(bytes int64) string {
	const (
		kib = 1024
		mib = 1024 * kib
	)
	switch {
	case bytes >= mib:
		return trimZero(fmt.Sprintf("%.1f", float64(bytes)/mib)) + " MiB"
	case bytes >= kib:
		return trimZero(fmt.Sprintf("%.1f", float64(bytes)/kib)) + " KiB"
	default:
		return strconv.FormatInt(bytes, 10) + " B"
	}
}

// trimZero drops a decimal that says nothing: 12.0 MiB is 12 MiB.
func trimZero(value string) string {
	return strings.TrimSuffix(value, ".0")
}

// deployNumber reads the number a rollback form named: digits only, from 1.
func deployNumber(raw string) (int, error) {
	number, err := strconv.Atoi(raw)
	if raw == "" || err != nil || number < 1 || strings.TrimLeft(raw, "0123456789") != "" {
		return 0, fmt.Errorf("%q is not a deploy number: a deploy is a whole number from 1", raw)
	}
	return number, nil
}

// statusKind is the design system's class for a status' color, from the word
// the page shows. Every kind it can answer is a rule in console.css, which the
// design step of make check holds the stylesheet to.
func statusKind(status string) string {
	switch status {
	case "ACTIVE_HEALTHY":
		return "healthy"
	case "COMING_UP":
		return "coming-up"
	case "UPGRADING":
		return "upgrading"
	case "GOING_DOWN":
		return "going-down"
	case "INIT_FAILED":
		return "failed"
	case "REMOVED":
		return "removed"
	default:
		return "removed"
	}
}

// plural is the word that agrees with a count: one file, three files.
func plural(count int, one, many string) string {
	if count == 1 {
		return one
	}
	return many
}

// dict builds a value for a template that needs a few fields, which is how the
// project menu is rendered from both of the pages that carry it.
func dict(fields ...any) (map[string]any, error) {
	if len(fields)%2 != 0 {
		return nil, fmt.Errorf("dict needs a name and a value for each field")
	}
	built := make(map[string]any, len(fields)/2)
	for i := 0; i < len(fields); i += 2 {
		name, ok := fields[i].(string)
		if !ok {
			return nil, fmt.Errorf("dict got a field name that is not a string")
		}
		built[name] = fields[i+1]
	}
	return built, nil
}

// noticeWord is the kind's word, in bold before the message, so the color is
// never the only thing that says which kind a notice is.
func noticeWord(kind string) string {
	switch kind {
	case "success":
		return "Success."
	case "warning":
		return "Warning."
	case "danger":
		return "Error."
	default:
		return "Info."
	}
}

// pageTitle is the page's title in the browser's tab, from the template's name.
func pageTitle(templateName string) string {
	switch templateName {
	case "site.html":
		return "Site"
	case "access-tokens.html":
		return "Access tokens"
	case "error.html":
		return "Error"
	default:
		return "Sibilla"
	}
}

// statusText is the project status as a person reads it.
func statusText(status string) string {
	switch status {
	case "COMING_UP":
		return "coming up"
	case "ACTIVE_HEALTHY":
		return "healthy"
	case "INIT_FAILED":
		return "failed"
	case "UPGRADING":
		return "upgrading"
	case "GOING_DOWN":
		return "going down"
	case "REMOVED":
		return "removed"
	default:
		return strings.ToLower(status)
	}
}

// parseSecureCookies reads the setting: "true" and "false" force it, anything
// else decides per request.
func parseSecureCookies(value string) *bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true":
		yes := true
		return &yes
	case "false":
		no := false
		return &no
	}
	return nil
}

// parseInt reads an integer setting with a default.
func parseInt(value string, fallback int) int {
	number, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || number <= 0 {
		return fallback
	}
	return number
}

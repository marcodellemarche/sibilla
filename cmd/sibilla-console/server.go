// Package main is the console: a React application served as static files, with
// the session and the access token kept on the server, plus the Studio hand-off.
package main

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"sibilla/docs/design"
	"sibilla/internal/clientaddr"
	platformconfig "sibilla/internal/config"
)

// appFiles is the application Vite built. A clean checkout holds a placeholder
// only, so the binary compiles without Node; the console then says so.
//
//go:embed all:web/dist
var appFiles embed.FS

//go:embed static/page.css
var staticFiles embed.FS

// sessionCookie is the host-only cookie holding the session id. The access
// token itself never leaves the server.
const sessionCookie = "sibilla_session"

// csrfHeader carries the forgery token of a request the application makes.
const csrfHeader = "X-Sibilla-CSRF"

// server is the console's HTTP side.
type server struct {
	api      *client
	sessions *sessionStore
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
	// cliDir holds the CLI binaries /cli/ serves, from SIBILLA_CLI_DIR; empty
	// when the image carries none.
	cliDir string
	// policy is the Content-Security-Policy on every answer.
	policy string
	// trustedProxies are the peers whose X-Forwarded-For names the client of a
	// sign-in: Traefik, in the pod network, and the proxies in front of it.
	trustedProxies clientaddr.Trusted
	// releases knows the newest release; nil asks nothing.
	releases *releases
}

func newServer(api *client, sessions *sessionStore, logger *log.Logger, secureCookies *bool, consoleURL, cliDir string) (*server, error) {
	platform, err := parseConsoleURL(consoleURL)
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimRight(consoleURL, "/")
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return nil, err
	}
	srv := &server{
		api: api, sessions: sessions, logger: logger,
		secureCookies: secureCookies, consoleURL: trimmed,
		origin: parsed.Scheme + "://" + parsed.Host, platform: platform,
		cliDir: cliDir, trustedProxies: clientaddr.Trusted{clientaddr.PodNetwork},
	}
	srv.policy = contentSecurityPolicy(platform, srv.origin)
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
func contentSecurityPolicy(platform platformconfig.Address, origin string) string {
	studio := "https://*.studio." + platform.Host()
	if platform.Port() != "" {
		studio += ":" + platform.Port()
	}
	// The mail preview is the one answer of the console a page of it frames, so
	// the source names its path and not the whole origin.
	return "default-src 'self'; frame-src " + studio + " " + origin + mailPreviewPath + "; frame-ancestors 'none'; base-uri 'none'; form-action 'self'; object-src 'none'"
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)

	// The application's own routes: its entry point, and the API and session
	// routes it calls.
	mux.HandleFunc("GET /{$}", s.handleApp)
	mux.HandleFunc("GET /sign-in", s.handleApp)
	mux.HandleFunc("GET /projects", s.handleApp)
	mux.HandleFunc("GET /access-tokens", s.handleApp)
	mux.HandleFunc("GET /projects/{ref}", s.handleApp)
	mux.HandleFunc("GET /projects/{ref}/site", s.handleApp)
	mux.HandleFunc("GET /projects/{ref}/settings", s.handleApp)
	mux.HandleFunc("GET /projects/{ref}/mail", s.handleApp)
	mux.HandleFunc("GET /projects/{ref}/functions", s.handleApp)
	// A backend section is a page of the application too: the router owns its
	// address, so a reload and a link both land on it.
	mux.HandleFunc("GET /projects/{ref}/{section}", s.handleSection)
	mux.HandleFunc("GET /projects/{ref}/{section}/{page}", s.handleSection)
	mux.HandleFunc("GET /_console/session", s.handleSession)
	mux.HandleFunc("POST /_console/sign-in", s.handleSignIn)
	mux.HandleFunc("POST /_console/sign-out", s.handleSignOut)
	mux.HandleFunc("GET /_console/version", s.handleVersion)
	mux.HandleFunc("POST "+mailPreviewPath, s.handleMailPreview)
	// The address a section's frame loads, as JSON: the application asks for it
	// and shows a refusal as it is.
	mux.HandleFunc("POST /_console/projects/{ref}/studio", s.handleStudioSection)
	// The one answer a project's secret key is ever in: asked for by Reveal, and
	// kept by the component that asked.
	mux.HandleFunc("POST /_console/projects/{ref}/secret-key", s.handleSecretKey)

	// The application's own files, and the design system's.
	mux.HandleFunc("GET /assets/{file...}", s.handleAsset)
	mux.HandleFunc("GET /static/{name}", s.handleStatic)

	// The CLI binaries, for a runner that deploys a site: no session, no token.
	mux.HandleFunc("GET /cli/{name}", s.handleCLI)

	// The Studio hand-off: a redirect to the project's own Studio host, which
	// the router cannot own.
	mux.HandleFunc("GET /projects/{ref}/studio", s.withSession(s.handleStudio))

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
		// A path under /assets/ or /cli/ that climbs or escapes is not a file, and
		// the mux would answer it with a redirect to a cleaned path: it is a 404.
		if (strings.HasPrefix(escaped, "/assets/") || strings.HasPrefix(escaped, "/cli/")) && suspiciousPath(escaped) != "" {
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
		// The version the image was built from, which is what its CLI binaries
		// say they are: a runner checks the two agree before it runs one.
		header.Set("X-Sibilla-Version", version)
		next.ServeHTTP(w, r)
	})
}

func (s *server) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte("ok"))
}

// --- the application --------------------------------------------------------------

// handleSection answers one of the backend sections, whose addresses are the
// application's: anything else under a project is the console's own 404, so a
// path of another kind never reaches the application's entry point.
func (s *server) handleSection(w http.ResponseWriter, r *http.Request) {
	path := r.PathValue("section")
	if page := r.PathValue("page"); page != "" {
		path += "/" + page
	}
	if !isASectionPage(path) {
		s.handleNotFound(w, r)
		return
	}
	s.handleApp(w, r)
}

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
	s.writeSmallPage(w, r, http.StatusNotFound, "Not found",
		"This page does not exist", "The console has no page at this address.", "/projects", "Go to your projects")
}

// smallPageHTML is the shape of the console's own pages: the design system's
// look, and no script of the application, since there is nothing of it to run.
const smallPageHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="dark light">
<title>%s · Sibilla</title>
<link rel="stylesheet" href="/static/tokens.css">
<link rel="stylesheet" href="/static/page.css">
</head>
<body>
<header class="page-header"><a class="brand" href="/projects"><img src="/static/mark.svg" alt="" width="16" height="16">Sibilla</a></header>
<main class="page">
<h1>%s</h1>
<p>%s</p>
<p><a href="%s">%s</a></p>
</main>
</body>
</html>
`

// writeSmallPage answers one of the console's own pages. Everything it is given
// is escaped here, so no caller has to remember to.
func (s *server) writeSmallPage(w http.ResponseWriter, r *http.Request, status int, title, heading, message, href, label string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = fmt.Fprintf(w, smallPageHTML,
		html.EscapeString(title), html.EscapeString(heading), html.EscapeString(message),
		html.EscapeString(href), html.EscapeString(label))
}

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
// and mark, and the small pages' stylesheet.
type staticFile struct {
	body        []byte
	contentType string
	etag        string
}

// static is what /static/ serves, by name. The bodies come from the design
// system's own files, embedded at build time, so there is no copy to drift.
var static = map[string]staticFile{
	"tokens.css": newStaticFile(design.TokensCSS, "text/css; charset=utf-8"),
	"mark.svg":   newStaticFile(design.MarkSVG, "image/svg+xml"),
	"page.css":   newStaticFile(mustReadStatic("static/page.css"), "text/css; charset=utf-8"),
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

// withSession refuses a request without a live session. It is the Studio
// hand-off's guard: the application asks for JSON and gets a 401 instead.
func (s *server) withSession(next func(http.ResponseWriter, *http.Request, *session)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		session, ok := s.currentSession(r)
		if !ok {
			s.clearCookie(w, sessionCookie)
			http.Redirect(w, r, signInPath(r.URL.RequestURI()), http.StatusSeeOther)
			return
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

// --- the Studio hand-off ----------------------------------------------------------

// studioSections is the seven pages of a project's backend, in the menu's order:
// the name a ticket asks for, the Studio page it opens, and the console's address.
var studioSections = []struct {
	name   string
	studio string
	page   string
}{
	{"database", "/project/default/editor", "database"},
	{"sql", "/project/default/sql/new", "database/sql"},
	{"policies", "/project/default/database/policies", "database/policies"},
	{"users", "/project/default/auth/users", "authentication"},
	{"storage", "/project/default/storage/files", "storage"},
	{"functions", "/project/default/functions", "functions"},
	{"realtime", "/project/default/realtime/inspector", "realtime"},
}

// studioPage is the Studio page a section opens, and whether it is one.
func studioPage(section string) (string, bool) {
	for _, known := range studioSections {
		if known.name == section {
			return known.studio, true
		}
	}
	return "", false
}

// isASectionPage says whether a path under a project is one of the application's
// backend pages: the settings are the application's own route, above.
func isASectionPage(path string) bool {
	for _, known := range studioSections {
		if known.page == path {
			return true
		}
	}
	return false
}

// sectionNames is the sections a refusal lists, as a sentence reads them.
func sectionNames() string {
	names := make([]string, len(studioSections))
	for index, known := range studioSections {
		names[index] = known.name
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// handleStudioSection answers the address a section's frame loads. The ticket is
// asked for here and never kept: it works once, so every frame gets its own.
func (s *server) handleStudioSection(w http.ResponseWriter, r *http.Request) {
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
	if contentType(r) != "application/json" {
		writeRefusal(w, http.StatusBadRequest, `the Studio section takes a JSON body of {"section": "database"}`)
		return
	}
	var body struct {
		Section string `json:"section"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxSignInBody)).Decode(&body); err != nil {
		writeRefusal(w, http.StatusBadRequest, `the Studio section takes a JSON body of {"section": "database"}`)
		return
	}
	studioPath, known := studioPage(body.Section)
	if !known {
		writeRefusal(w, http.StatusBadRequest,
			"there is no Studio section called "+strconv.Quote(body.Section)+": the sections are "+sectionNames())
		return
	}

	ref := r.PathValue("ref")
	if !refShape.MatchString(ref) {
		writeRefusal(w, http.StatusNotFound, "there is no project with that ref")
		return
	}
	target, err := s.api.studioTicket(r.Context(), session.token, ref, studioPath)
	if err != nil {
		s.logger.Printf("open the Studio of %q: %v", ref, err)
		var refused *apiError
		switch {
		case errors.As(err, &refused) && refused.unauthorized():
			s.endSession(w, session)
			writeRefusal(w, http.StatusUnauthorized, refused.Message)
		case errors.As(err, &refused) && refused.Status == http.StatusNotFound:
			writeRefusal(w, http.StatusNotFound, refused.Message)
		case errors.As(err, &refused) && refused.Status == http.StatusConflict:
			writeRefusal(w, http.StatusConflict, refused.Message)
		default:
			writeRefusal(w, http.StatusBadGateway, err.Error())
		}
		return
	}
	// The frame loads one address, and it is the project's own Studio host: an
	// address anywhere else is a ticket handed to another site.
	if !s.isStudioAddress(ref, target) {
		s.logger.Printf("POST %s: the platform API answered %q, which is not the Studio of %s", r.URL.Path, target, ref)
		writeRefusal(w, http.StatusBadGateway, "the platform API answered an address that is not this project's Studio")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"url": target})
}

// studioOrigin is the origin a project's Studio answers on: the platform's own
// scheme and port, with the ref and studio in front of its host.
func (s *server) studioOrigin(ref string) string {
	platform, err := url.Parse(s.platform.String())
	if err != nil {
		return ""
	}
	return platform.Scheme + "://" + ref + ".studio." + platform.Host
}

// isStudioAddress says whether a ticket's address is on that project's Studio
// host and nowhere else.
func (s *server) isStudioAddress(ref, target string) bool {
	parsed, err := url.Parse(target)
	if err != nil {
		return false
	}
	return parsed.Scheme+"://"+parsed.Host == s.studioOrigin(ref)
}

// handleStudio hands the browser to the project's Studio: the API makes a
// one-time ticket and the redirect carries it to the Studio host, which turns it
// into a session cookie of its own. A hand-off that fails is a page of its own
// that says what happened, since a redirect to nowhere is not one.
func (s *server) handleStudio(w http.ResponseWriter, r *http.Request, session *session) {
	ref := r.PathValue("ref")
	back := "/projects/" + url.PathEscape(ref)
	studioPath := ""
	if raw := r.URL.Query().Get("section"); raw != "" {
		known, ok := studioPage(raw)
		if !ok {
			s.writeSmallPage(w, r, http.StatusBadRequest, "Studio", "There is no Studio section called "+strconv.Quote(raw),
				"The sections are "+sectionNames()+".", back, "Back to the project")
			return
		}
		studioPath = known
	}
	target, err := s.api.studioTicket(r.Context(), session.token, ref, studioPath)
	if err != nil {
		s.logger.Printf("open the Studio of %q: %v", ref, err)
		var refused *apiError
		switch {
		case errors.As(err, &refused) && refused.unauthorized():
			// The token the API refuses ends the session, so the person lands on
			// the sign-in form rather than on a page nobody can act on.
			s.endSession(w, session)
			http.Redirect(w, r, signInPath(r.URL.RequestURI()), http.StatusSeeOther)
		case errors.As(err, &refused) && refused.Status == http.StatusNotFound:
			s.writeSmallPage(w, r, http.StatusNotFound, "Studio", "The Studio did not open", refused.Message, back, "Back to the project")
		case errors.As(err, &refused) && refused.Status == http.StatusConflict:
			s.writeSmallPage(w, r, http.StatusConflict, "Studio", "The Studio did not open", refused.Message, back, "Back to the project")
		default:
			s.writeSmallPage(w, r, http.StatusBadGateway, "Studio", "The Studio did not open", err.Error(), back, "Back to the project")
		}
		return
	}
	// The address is the API's, not the user's: no open redirect to another host.
	if !s.isStudioAddress(ref, target) {
		s.logger.Printf("GET %s: the platform API answered %q, which is not the Studio of %s", r.URL.Path, target, ref)
		s.writeSmallPage(w, r, http.StatusBadGateway, "Studio", "The Studio did not open",
			"The platform API answered an address that is not this project's Studio.", back, "Back to the project")
		return
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// endSession forgets a session and its cookie.
func (s *server) endSession(w http.ResponseWriter, session *session) {
	s.sessions.remove(session.id)
	s.clearCookie(w, sessionCookie)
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

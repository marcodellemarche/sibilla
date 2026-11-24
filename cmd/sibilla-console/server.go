package main

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"sibilla/docs/design"
)

//go:embed templates/*.html
var templateFiles embed.FS

//go:embed static/console.css
var staticFiles embed.FS

// page is what every template receives.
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

// sessionCookie is the host-only cookie holding the session id. The access
// token itself never leaves the server.
const sessionCookie = "sibilla_session"

// signInCookie carries the forgery token of the sign-in form, which has no
// session to tie one to.
const signInCookie = "sibilla_signin"

// server is the console's HTTP side.
type server struct {
	api      *client
	sessions *sessionStore
	tmpl     *template.Template
	logger   *log.Logger
	// secureCookies is nil to decide per request from the scheme.
	secureCookies *bool
	// consoleURL is the console's own public URL, from SIBILLA_CONSOLE_URL.
	consoleURL string
	// platform is where the platform answers, derived from consoleURL.
	platform platformAddress
}

func newServer(api *client, sessions *sessionStore, logger *log.Logger, secureCookies *bool, consoleURL string) (*server, error) {
	platform, err := parsePlatformAddress(consoleURL)
	if err != nil {
		return nil, err
	}
	tmpl, err := template.New("").Funcs(template.FuncMap{
		"when":       formatTime,
		"statusText": statusText,
		"statusKind": statusKind,
		"size":       formatSize,
		"noticeWord": noticeWord,
		"dict":       dict,
	}).ParseFS(templateFiles, "templates/*.html")
	if err != nil {
		return nil, err
	}
	return &server{
		api: api, sessions: sessions, tmpl: tmpl, logger: logger,
		secureCookies: secureCookies, consoleURL: strings.TrimRight(consoleURL, "/"), platform: platform,
	}, nil
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /static/{name}", s.handleStatic)
	mux.HandleFunc("GET /{$}", s.handleIndex)
	mux.HandleFunc("GET /sign-in", s.handleSignInForm)
	mux.HandleFunc("POST /sign-in", s.handleSignIn)
	mux.HandleFunc("POST /sign-out", s.withSession(s.handleSignOut))
	mux.HandleFunc("GET /organizations", s.withSession(s.handleOrganizations))
	mux.HandleFunc("GET /organizations/{slug}/projects", s.withSession(s.handleProjects))
	mux.HandleFunc("POST /organizations/{slug}/projects", s.withSession(s.handleProjectCreate))
	mux.HandleFunc("GET /organizations/{slug}/projects/{ref}/delete", s.withSession(s.handleProjectDeleteConfirm))
	mux.HandleFunc("POST /organizations/{slug}/projects/{ref}/delete", s.withSession(s.handleProjectDelete))
	mux.HandleFunc("GET /projects/{ref}", s.withSession(s.handleProject))
	mux.HandleFunc("GET /projects/{ref}/site", s.withSession(s.handleSite))
	mux.HandleFunc("POST /projects/{ref}/site/rollback", s.withSession(s.handleSiteRollback))
	mux.HandleFunc("GET /projects/{ref}/studio", s.withSession(s.handleStudio))
	mux.HandleFunc("GET /access-tokens", s.withSession(s.handleAccessTokens))
	mux.HandleFunc("POST /access-tokens", s.withSession(s.handleAccessTokenCreate))
	mux.HandleFunc("POST /access-tokens/{id}/revoke", s.withSession(s.handleAccessTokenRevoke))
	return s.logRequests(mux)
}

func (s *server) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("ok"))
}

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
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=0, must-revalidate")
	w.Header().Set("ETag", file.etag)
	if etagMatches(r.Header.Get("If-None-Match"), file.etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(file.body)
}

// etagMatches reads an If-None-Match header, which may name several tags and
// may say "any".
func etagMatches(header, etag string) bool {
	if header == "" {
		return false
	}
	if strings.TrimSpace(header) == "*" {
		return true
	}
	for _, candidate := range strings.Split(header, ",") {
		if strings.TrimPrefix(strings.TrimSpace(candidate), "W/") == etag {
			return true
		}
	}
	return false
}

func (s *server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.currentSession(r); !ok {
		http.Redirect(w, r, "/sign-in", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/organizations", http.StatusSeeOther)
}

// --- sessions -------------------------------------------------------------------

// currentSession reads the session the request's cookie names.
func (s *server) currentSession(r *http.Request) (*session, bool) {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil, false
	}
	return s.sessions.get(cookie.Value)
}

// withSession refuses a request without a live session, and checks the
// forgery token of a state-changing one.
func (s *server) withSession(next func(http.ResponseWriter, *http.Request, *session)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		session, ok := s.currentSession(r)
		if !ok {
			s.clearCookie(w, sessionCookie)
			http.Redirect(w, r, "/sign-in", http.StatusSeeOther)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if err := r.ParseForm(); err != nil {
				s.render(w, r, session, http.StatusBadRequest, "sign-in.html", page{Error: "the form is not readable"})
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

// --- sign-in --------------------------------------------------------------------

func (s *server) handleSignInForm(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.currentSession(r); ok {
		http.Redirect(w, r, "/organizations", http.StatusSeeOther)
		return
	}
	csrf, err := randomID()
	if err != nil {
		s.logger.Printf("draw a sign-in token: %v", err)
		http.Error(w, "the console cannot sign you in right now", http.StatusInternalServerError)
		return
	}
	s.setCookie(w, r, signInCookie, csrf)
	s.render(w, r, nil, http.StatusOK, "sign-in.html", page{CSRF: csrf})
}

func (s *server) handleSignIn(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.render(w, r, nil, http.StatusBadRequest, "sign-in.html", page{Error: "the form is not readable"})
		return
	}
	// The sign-in form has no session yet, so its forgery token is the one the
	// form's own cookie carries: a double submit.
	cookie, err := r.Cookie(signInCookie)
	if err != nil || cookie.Value == "" || cookie.Value != r.PostFormValue("csrf") {
		s.render(w, r, nil, http.StatusForbidden, "sign-in.html", page{
			Error: "the form had no valid cross-site request forgery token, so the sign-in was refused",
			CSRF:  s.newSignInCSRF(w, r),
		})
		return
	}

	email := strings.TrimSpace(r.PostFormValue("email"))
	password := r.PostFormValue("password")
	if email == "" || password == "" {
		s.render(w, r, nil, http.StatusBadRequest, "sign-in.html", page{
			Error: "an email and a password are required", CSRF: s.newSignInCSRF(w, r),
		})
		return
	}

	token, err := s.api.signIn(r.Context(), email, password)
	if err != nil {
		var refused *apiError
		if errors.As(err, &refused) && refused.Status == http.StatusUnauthorized {
			s.render(w, r, nil, http.StatusUnauthorized, "sign-in.html", page{
				Error: refused.Message, CSRF: s.newSignInCSRF(w, r),
			})
			return
		}
		s.logger.Printf("sign in: %v", err)
		s.render(w, r, nil, http.StatusBadGateway, "sign-in.html", page{
			Error: err.Error(), CSRF: s.newSignInCSRF(w, r),
		})
		return
	}

	session, err := s.sessions.create(token, email)
	if err != nil {
		s.logger.Printf("create a session: %v", err)
		http.Error(w, "the console cannot sign you in right now", http.StatusInternalServerError)
		return
	}
	s.setCookie(w, r, sessionCookie, session.id)
	s.clearCookie(w, signInCookie)
	http.Redirect(w, r, "/organizations", http.StatusSeeOther)
}

// newSignInCSRF draws a forgery token, stores it in the form's cookie and
// returns it for the form to carry.
func (s *server) newSignInCSRF(w http.ResponseWriter, r *http.Request) string {
	csrf, err := randomID()
	if err != nil {
		return ""
	}
	s.setCookie(w, r, signInCookie, csrf)
	return csrf
}

func (s *server) handleSignOut(w http.ResponseWriter, r *http.Request, session *session) {
	// Revoking the token is what ends the session: a forgotten session here
	// would leave a working token behind.
	if err := s.api.signOut(r.Context(), session.token); err != nil {
		s.logger.Printf("sign out: %v", err)
		s.render(w, r, session, http.StatusBadGateway, "error.html", page{
			Error: "the platform API could not sign you out: " + err.Error(),
		})
		return
	}
	s.sessions.remove(session.id)
	s.clearCookie(w, sessionCookie)
	http.Redirect(w, r, "/sign-in", http.StatusSeeOther)
}

// --- organizations and projects --------------------------------------------------

func (s *server) handleOrganizations(w http.ResponseWriter, r *http.Request, session *session) {
	organizations, err := s.api.organizations(r.Context(), session.token)
	if err != nil {
		s.apiFailure(w, r, session, err, "the organizations")
		return
	}
	s.render(w, r, session, http.StatusOK, "organizations.html", page{Data: organizations})
}

func (s *server) handleProjects(w http.ResponseWriter, r *http.Request, session *session) {
	slug := r.PathValue("slug")
	projects, err := s.api.projects(r.Context(), session.token)
	if err != nil {
		s.apiFailure(w, r, session, err, "the projects")
		return
	}
	visible := make([]project, 0, len(projects))
	for _, p := range projects {
		if p.OrganizationSlug == slug {
			visible = append(visible, p)
		}
	}
	s.render(w, r, session, http.StatusOK, "projects.html", page{
		Data: struct {
			Slug     string
			Projects []project
			URLs     map[string]string
		}{Slug: slug, Projects: visible, URLs: s.projectURLs(visible)},
	})
}

// projectURLs is every project's own URL, from the platform's address.
func (s *server) projectURLs(projects []project) map[string]string {
	urls := make(map[string]string, len(projects))
	for _, p := range projects {
		urls[p.Ref] = s.platform.projectURL(p.Ref)
	}
	return urls
}

func (s *server) handleProjectCreate(w http.ResponseWriter, r *http.Request, session *session) {
	slug := r.PathValue("slug")
	name := strings.TrimSpace(r.PostFormValue("name"))
	if name == "" {
		session.keepNotice("danger", "a project needs a name")
		http.Redirect(w, r, "/organizations/"+url.PathEscape(slug)+"/projects", http.StatusSeeOther)
		return
	}
	created, err := s.api.createProject(r.Context(), session.token, slug, name)
	if err != nil {
		s.apiFailure(w, r, session, err, "the project")
		return
	}
	http.Redirect(w, r, "/projects/"+url.PathEscape(created.Ref), http.StatusSeeOther)
}

func (s *server) handleProjectDeleteConfirm(w http.ResponseWriter, r *http.Request, session *session) {
	ref := r.PathValue("ref")
	shown, err := s.api.project(r.Context(), session.token, ref)
	if err != nil {
		s.apiFailure(w, r, session, err, "the project")
		return
	}
	s.render(w, r, session, http.StatusOK, "project-delete.html", page{
		Data: struct {
			Slug    string
			Project project
		}{Slug: r.PathValue("slug"), Project: shown},
	})
}

func (s *server) handleProjectDelete(w http.ResponseWriter, r *http.Request, session *session) {
	slug := r.PathValue("slug")
	ref := r.PathValue("ref")
	if err := s.api.deleteProject(r.Context(), session.token, ref); err != nil {
		s.apiFailure(w, r, session, err, "the project")
		return
	}
	session.keepNotice("success", "project "+ref+" is being deleted")
	http.Redirect(w, r, "/organizations/"+url.PathEscape(slug)+"/projects", http.StatusSeeOther)
}

func (s *server) handleProject(w http.ResponseWriter, r *http.Request, session *session) {
	ref := r.PathValue("ref")
	shown, err := s.api.project(r.Context(), session.token, ref)
	if err != nil {
		s.apiFailure(w, r, session, err, "the project")
		return
	}
	// The key is only there once the project is healthy; the API's refusal is
	// the message the page shows. It is read only then, because a project that
	// is coming up says so on its own and has nothing else to add.
	publishableKey, keyMessage := "", ""
	if shown.Status == "ACTIVE_HEALTHY" {
		key, keyErr := s.api.publishableKey(r.Context(), session.token, ref)
		publishableKey = key
		if keyErr != nil {
			var refused *apiError
			if errors.As(keyErr, &refused) {
				keyMessage = refused.Message
			} else {
				keyMessage = keyErr.Error()
			}
		}
	}
	s.render(w, r, session, http.StatusOK, "project.html", page{
		Data: struct {
			Project        project
			ProjectURL     string
			Platform       string
			PublishableKey string
			KeyMessage     string
		}{Project: shown, ProjectURL: s.platform.projectURL(ref), Platform: s.platform.address(),
			PublishableKey: publishableKey, KeyMessage: keyMessage},
	})
}

// sitePage is what site.html receives.
type sitePage struct {
	Project project
	// ProjectURL is where the project's API answers, the link the menu's
	// Project entry goes to and the ref the commands carry.
	ProjectURL string
	Platform   string
	URL        string
	// Live is the number of the deploy that is serving, nil when none is.
	Live *int
	// LiveDeploy is the live deploy when it is among the listed ones.
	LiveDeploy *siteDeploy
	Deploys    []siteDeploy
	// Truncated says the API listed only its newest deploys.
	Truncated bool
	// Rollback is the deploy each row's button names. A nil entry is a row
	// with no button, which is the deploy that is live.
	Rollback map[int]*rollbackAction
	// Healthy says the site can be changed: a project that is not healthy
	// answers 409 on both routes.
	Healthy bool
	// Status is the project's status as a person reads it.
	Status string
}

// rollbackAction is the button of one row.
type rollbackAction struct {
	Label   string
	Confirm bool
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
		Project:    shown,
		ProjectURL: s.platform.projectURL(ref),
		Platform:   s.platform.address(),
		Rollback:   map[int]*rollbackAction{},
		Healthy:    shown.Status == "ACTIVE_HEALTHY",
		Status:     statusText(shown.Status),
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
	view.Deploys = shownSite.Deploys
	view.Truncated = len(shownSite.Deploys) >= siteLimit
	for i := range view.Deploys {
		d := &view.Deploys[i]
		if shownSite.Live != nil && d.Number == *shownSite.Live {
			view.LiveDeploy = d
			continue
		}
		if shownSite.Live != nil && d.Number < *shownSite.Live {
			view.Rollback[d.Number] = &rollbackAction{Label: fmt.Sprintf("Roll back to deploy %d", d.Number)}
			continue
		}
		view.Rollback[d.Number] = &rollbackAction{Label: fmt.Sprintf("Make deploy %d live", d.Number)}
	}
	s.render(w, r, session, http.StatusOK, "site.html", page{Data: view})
}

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

	// A number that is not a deploy of this project is a mistyped form, not
	// the platform's answer, and the API's message says nothing a person can
	// act on.
	if number < 1 {
		session.keepNotice("danger", "the rollback named no deploy")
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
			// No answer or a 5xx: the row may have moved anyway, and the list
			// is the only thing that says which deploy is live now.
			s.logger.Printf("roll back the site of %s: %v", ref, err)
			session.keepNotice("warning",
				"the rollback may have happened: the platform did not answer, so the list below is what says which deploy is live")
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}
	session.keepNotice("success", fmt.Sprintf("deploy %d is live", deployed.Number))
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// handleStudio hands the browser to the project's Studio: the API makes a
// one-time ticket and the redirect carries it to the Studio host, which turns it
// into a session cookie of its own.
func (s *server) handleStudio(w http.ResponseWriter, r *http.Request, session *session) {
	ref := r.PathValue("ref")
	target, err := s.api.studioTicket(r.Context(), session.token, ref)
	if err != nil {
		s.apiFailure(w, r, session, err, "the Studio hand-off")
		return
	}
	// The address is the API's, not the user's: no open redirect.
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// --- access tokens --------------------------------------------------------------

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

// --- rendering ------------------------------------------------------------------

// apiFailure shows the API's own message on the page instead of swallowing it.
// A refused token ends the session: nothing else would work with it.
func (s *server) apiFailure(w http.ResponseWriter, r *http.Request, session *session, err error, what string) {
	var refused *apiError
	if errors.As(err, &refused) && refused.unauthorized() {
		s.sessions.remove(session.id)
		s.clearCookie(w, sessionCookie)
		s.render(w, r, nil, http.StatusUnauthorized, "sign-in.html", page{
			Error: "the session is over, sign in again", CSRF: s.newSignInCSRF(w, r),
		})
		return
	}
	s.logger.Printf("read %s: %v", what, err)
	s.render(w, r, session, http.StatusBadGateway, "error.html", page{Error: err.Error()})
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
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// Another site must not frame the delete confirmation and trick a click.
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
	// No page is worth caching: every one of them is about one session.
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := s.tmpl.ExecuteTemplate(w, name, p); err != nil {
		s.logger.Printf("render %s: %v", name, err)
	}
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

// logRequests writes one line per request: method, path, status, duration. The
// cookie, the token and the form body never reach it.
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

// --- template helpers -----------------------------------------------------------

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

// deployNumber reads the number a rollback form named: a whole number from 1.
func deployNumber(raw string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	number, err := strconv.Atoi(trimmed)
	if trimmed == "" || err != nil || number < 1 || strings.HasPrefix(trimmed, "+") {
		return 0, fmt.Errorf("%q is not a deploy number: a deploy is a whole number from 1", raw)
	}
	return number, nil
}

// statusKind is the design system's class for a status' color, from the word
// the page shows.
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
	case "project.html":
		return "Project"
	case "projects.html":
		return "Projects"
	case "organizations.html":
		return "Organizations"
	case "access-tokens.html":
		return "Access tokens"
	case "sign-in.html":
		return "Sign in"
	case "project-delete.html":
		return "Delete"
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

package main

import (
	"embed"
	"errors"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

//go:embed templates/*.html
var templateFiles embed.FS

// page is what every template receives.
type page struct {
	Title   string
	Email   string
	CSRF    string
	Error   string
	Notice  string
	Data    any
	Path    string
	Console string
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
	// consoleURL is where the CLI profile sends a user, shown on a project page.
	consoleURL string
}

func newServer(api *client, sessions *sessionStore, logger *log.Logger, secureCookies *bool, consoleURL string) (*server, error) {
	tmpl, err := template.New("").Funcs(template.FuncMap{
		"when":       formatTime,
		"statusText": statusText,
	}).ParseFS(templateFiles, "templates/*.html")
	if err != nil {
		return nil, err
	}
	return &server{api: api, sessions: sessions, tmpl: tmpl, logger: logger, secureCookies: secureCookies, consoleURL: consoleURL}, nil
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)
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
			Error    string
			Notice   string
		}{Slug: slug, Projects: visible, Error: r.URL.Query().Get("error"), Notice: r.URL.Query().Get("notice")},
	})
}

func (s *server) handleProjectCreate(w http.ResponseWriter, r *http.Request, session *session) {
	slug := r.PathValue("slug")
	name := strings.TrimSpace(r.PostFormValue("name"))
	if name == "" {
		http.Redirect(w, r, "/organizations/"+url.PathEscape(slug)+"/projects?error="+url.QueryEscape("a project needs a name"), http.StatusSeeOther)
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
	http.Redirect(w, r, "/organizations/"+url.PathEscape(slug)+"/projects?notice="+url.QueryEscape("project "+ref+" is being deleted"), http.StatusSeeOther)
}

func (s *server) handleProject(w http.ResponseWriter, r *http.Request, session *session) {
	ref := r.PathValue("ref")
	shown, err := s.api.project(r.Context(), session.token, ref)
	if err != nil {
		s.apiFailure(w, r, session, err, "the project")
		return
	}
	// The key is only there once the project is healthy; the API's refusal is
	// the message the page shows.
	publishableKey, keyErr := s.api.publishableKey(r.Context(), session.token, ref)
	keyMessage := ""
	if keyErr != nil {
		var refused *apiError
		if errors.As(keyErr, &refused) {
			keyMessage = refused.Message
		} else {
			keyMessage = keyErr.Error()
		}
	}
	s.render(w, r, session, http.StatusOK, "project.html", page{
		Data: struct {
			Project        project
			PublishableKey string
			KeyMessage     string
			APIURL         string
		}{Project: shown, PublishableKey: publishableKey, KeyMessage: keyMessage, APIURL: s.consoleURL},
	})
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
			Error    string
			Notice   string
		}{
			Tokens:   tokens,
			NewToken: plaintext,
			NewName:  name,
			Error:    r.URL.Query().Get("error"),
			Notice:   r.URL.Query().Get("notice"),
		},
	})
}

func (s *server) handleAccessTokenCreate(w http.ResponseWriter, r *http.Request, session *session) {
	name := strings.TrimSpace(r.PostFormValue("name"))
	if name == "" {
		http.Redirect(w, r, "/access-tokens?error="+url.QueryEscape("a token needs a name"), http.StatusSeeOther)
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
	http.Redirect(w, r, "/access-tokens?notice="+url.QueryEscape("the access token is revoked"), http.StatusSeeOther)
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
	}
	if p.Console == "" {
		p.Console = s.consoleURL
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

func formatTime(at *time.Time) string {
	if at == nil {
		return ""
	}
	return at.Local().Format("2006-01-02 15:04")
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

package main

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"time"
)

// The console's own cookie, and the header a write carries the forgery token in.
const (
	sessionCookie = "sibilla_console_spike"
	csrfHeader    = "X-Sibilla-CSRF"
)

// studioCookie is the cookie the API sets on a project's Studio host for its own
// session. The spike's Studio proxy carries it, never the console's own.
const studioCookie = "sibilla_studio"

// frameTargetQuery names the Studio page a frame asked for, so the proxy can
// land the hand-off redirect there instead of on Studio's own home page.
const frameTargetQuery = "sibilla_frame"

// app is the whole stand-in: the shell, the session routes, the API proxy and
// the Studio host proxy.
type app struct {
	cfg      config
	static   http.Handler
	sessions *sessionStore
	client   *http.Client
	logger   *log.Logger
	studio   *httputil.ReverseProxy
}

func newApp(cfg config, static http.Handler) (*app, error) {
	transport, err := transportFor(cfg.caFile)
	if err != nil {
		return nil, err
	}
	a := &app{
		cfg:      cfg,
		static:   static,
		sessions: newSessionStore(12 * time.Hour),
		client:   &http.Client{Transport: transport, Timeout: 60 * time.Second},
		logger:   log.Default(),
	}
	a.studio = a.newStudioProxy(transport)
	return a, nil
}

// transportFor trusts the local authority when one is named, so the API's
// certificate verifies without touching the host's trust store.
func transportFor(caFile string) (*http.Transport, error) {
	transport := &http.Transport{
		Proxy:                 nil,
		ForceAttemptHTTP2:     true,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 120 * time.Second,
	}
	if caFile == "" {
		return transport, nil
	}
	pem, err := os.ReadFile(caFile)
	if err != nil {
		return nil, err
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(pem) {
		return nil, errors.New("the CA file holds no certificate")
	}
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}
	return transport, nil
}

// ServeHTTP decides the shape of a request: a Studio host of ours, a forwarded
// API path, or the shell.
func (a *app) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")

	if _, ok := a.cfg.studioRef(r.Host); ok {
		// The Studio proxy builds an upstream request from this path, so the
		// shapes the API proxy refuses are refused here too.
		if reason := suspiciousPath(r.URL.EscapedPath()); reason != "" {
			a.logger.Printf("studio %s refused: %s", r.URL.Path, reason)
			writeError(w, http.StatusForbidden, reason)
			return
		}
		a.studio.ServeHTTP(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		a.serveAPI(w, r)
		return
	}
	a.serveShell(w, r)
}

// serveAPI forwards one request to the platform API once the allow list, the
// session and the forgery check have had their say.
func (a *app) serveAPI(w http.ResponseWriter, r *http.Request) {
	// The escaped path, not the decoded one: Go has already turned %2f into "/"
	// in URL.Path, and the allow list has to see what the browser sent.
	escaped := r.URL.EscapedPath()
	path := strings.TrimPrefix(escaped, "/api")
	if ok, reason := forwardable(r.Method, path); !ok {
		a.logger.Printf("%s %s refused: %s", r.Method, r.URL.Path, reason)
		writeError(w, http.StatusForbidden, reason)
		return
	}
	if path == "/platform/sign-in" {
		a.serveSignIn(w, r)
		return
	}

	current, ok := a.currentSession(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "this console has no session: sign in again")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		if !current.checkCSRF(r.Header.Get(csrfHeader)) {
			a.logger.Printf("%s %s refused: no forgery token", r.Method, r.URL.Path)
			writeError(w, http.StatusForbidden, "this request carries no forgery token")
			return
		}
	}

	status, header, body, err := a.forward(r, path, current.token)
	if err != nil {
		a.logger.Printf("%s %s: %v", r.Method, r.URL.Path, err)
		writeError(w, http.StatusBadGateway, "the platform API did not answer")
		return
	}
	if status == http.StatusOK && strings.HasSuffix(path, "/studio-ticket") {
		body = a.rewriteStudioTicket(body)
	}
	if status == http.StatusOK && strings.HasSuffix(path, "/api-keys") {
		body = stripSecretKeys(body)
	}
	if status == http.StatusUnauthorized {
		// A token the API refuses ends the session, so the shell lands on the
		// sign-in page instead of an error nobody can act on.
		a.sessions.drop(current.id)
		a.clearSessionCookie(w)
	}
	copyResponse(w, status, header, body)
}

// stripSecretKeys takes the secret keys out of an api-keys answer. The Overview
// needs the publishable key, which only reveal=true answers, and reveal=true
// answers the secret key in the same body: the console never has a reason to see
// that one, so it stops here.
func stripSecretKeys(body []byte) []byte {
	var keys []map[string]any
	if err := json.Unmarshal(body, &keys); err != nil {
		return body
	}
	kept := make([]map[string]any, 0, len(keys))
	for _, key := range keys {
		if kind, _ := key["type"].(string); kind == "secret" {
			continue
		}
		kept = append(kept, key)
	}
	stripped, err := json.Marshal(kept)
	if err != nil {
		return body
	}
	return stripped
}

// rewriteStudioTicket points the address the API answers at this server: the
// spike stands in for the API's Studio proxy too, so the frame has to reach the
// Studio host here, where the two framing headers can be dropped.
func (a *app) rewriteStudioTicket(body []byte) []byte {
	var answer struct {
		Ticket string `json:"ticket"`
		URL    string `json:"url"`
	}
	if err := json.Unmarshal(body, &answer); err != nil || answer.URL == "" {
		return body
	}
	parsed, err := url.Parse(answer.URL)
	if err != nil {
		return body
	}
	if port := a.cfg.port(); port != "" {
		parsed.Host = net.JoinHostPort(parsed.Hostname(), port)
	}
	parsed.Scheme = a.cfg.scheme()
	rewritten, err := json.Marshal(map[string]string{"ticket": answer.Ticket, "url": parsed.String()})
	if err != nil {
		return body
	}
	return rewritten
}

// serveSignIn exchanges an email and a password for a console token and opens a
// session around it.
func (a *app) serveSignIn(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<16))
	if err != nil {
		writeError(w, http.StatusBadRequest, "the sign-in body could not be read")
		return
	}
	status, header, answer, err := a.forwardBody(r, "/platform/sign-in", "", body)
	if err != nil {
		a.logger.Printf("sign in: %v", err)
		writeError(w, http.StatusBadGateway, "the platform API did not answer")
		return
	}
	if status != http.StatusOK {
		copyResponse(w, status, header, answer)
		return
	}

	var issued struct {
		AccessToken string `json:"access_token"`
		User        struct {
			Email string `json:"email"`
		} `json:"user"`
	}
	if err := json.Unmarshal(answer, &issued); err != nil || issued.AccessToken == "" {
		a.logger.Printf("sign in: the API answer holds no access token")
		writeError(w, http.StatusBadGateway, "the platform API answered a sign-in we cannot read")
		return
	}

	opened, err := a.sessions.create(issued.AccessToken, issued.User.Email)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot open a session")
		return
	}
	a.setSessionCookie(w, opened)
	writeJSON(w, http.StatusOK, map[string]any{"email": opened.email, "csrf": opened.csrf})
}

// serveConfig answers where the platform's own hosts are. A page must not guess
// the domain out of its own address: the console is not on the platform's domain
// in this spike, and a real install may put it anywhere.
func (a *app) serveConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"projectBase": a.cfg.projectBase(),
	})
}

// serveSession answers who the person is and the forgery token of the session.
func (a *app) serveSession(w http.ResponseWriter, r *http.Request) {
	current, ok := a.currentSession(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "no session")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"email": current.email, "csrf": current.csrf})
}

// serveSignOut revokes the session's token at the API and forgets the session.
func (a *app) serveSignOut(w http.ResponseWriter, r *http.Request) {
	current, ok := a.currentSession(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "no session")
		return
	}
	if !current.checkCSRF(r.Header.Get(csrfHeader)) {
		writeError(w, http.StatusForbidden, "this request carries no forgery token")
		return
	}
	if _, _, _, err := a.forward(r, "/platform/sign-out", current.token); err != nil {
		a.logger.Printf("sign out: %v", err)
	}
	a.sessions.drop(current.id)
	a.clearSessionCookie(w)
	w.WriteHeader(http.StatusNoContent)
}

// serveShell answers the built application and the two session routes, with the
// headers that keep the console out of every frame but its own.
func (a *app) serveShell(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/_console/session":
		a.serveSession(w, r)
		return
	case "/_console/sign-out":
		a.serveSignOut(w, r)
		return
	case "/_console/config":
		a.serveConfig(w, r)
		return
	}
	w.Header().Set("Content-Security-Policy", a.contentSecurityPolicy())
	w.Header().Set("X-Frame-Options", "SAMEORIGIN")
	a.static.ServeHTTP(w, r)
}

// contentSecurityPolicy names the Studio hosts in frame-src and nothing else:
// the application loads every asset from its own origin, and a Studio frame is
// the only other origin a page of ours may show.
func (a *app) contentSecurityPolicy() string {
	frames := "'self'"
	if origin := a.cfg.studioOrigin(); origin != "" {
		frames += " " + origin
	}
	return strings.Join([]string{
		"default-src 'self'",
		"script-src 'self'",
		// Tailwind and the Radix components set inline styles.
		"style-src 'self' 'unsafe-inline'",
		"img-src 'self' data:",
		"font-src 'self'",
		"connect-src 'self'",
		"frame-src " + frames,
		"frame-ancestors 'self'",
		"base-uri 'none'",
		"form-action 'self'",
		"object-src 'none'",
	}, "; ")
}

// forward sends one request to the API with the session's token and answers the
// status, the headers worth keeping and the body.
func (a *app) forward(r *http.Request, path, token string) (int, http.Header, []byte, error) {
	var body []byte
	var err error
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		body, err = io.ReadAll(http.MaxBytesReader(nil, r.Body, 4<<20))
		if err != nil {
			return 0, nil, nil, err
		}
	}
	return a.forwardBody(r, path, token, body)
}

func (a *app) forwardBody(r *http.Request, path, token string, body []byte) (int, http.Header, []byte, error) {
	target := *a.cfg.apiURL
	target.Path = path
	target.RawQuery = r.URL.RawQuery

	out, err := http.NewRequestWithContext(r.Context(), r.Method, target.String(), strings.NewReader(string(body)))
	if err != nil {
		return 0, nil, nil, err
	}
	if contentType := r.Header.Get("Content-Type"); contentType != "" {
		out.Header.Set("Content-Type", contentType)
	}
	if token != "" {
		out.Header.Set("Authorization", "Bearer "+token)
	}
	out.Header.Set("Accept", "application/json")

	answer, err := a.client.Do(out)
	if err != nil {
		return 0, nil, nil, err
	}
	defer answer.Body.Close()
	answerBody, err := io.ReadAll(io.LimitReader(answer.Body, 8<<20))
	if err != nil {
		return 0, nil, nil, err
	}
	return answer.StatusCode, answer.Header, answerBody, nil
}

// copyResponse writes what the API answered, without its cookies and without
// the headers that describe its own connection.
func copyResponse(w http.ResponseWriter, status int, header http.Header, body []byte) {
	for _, name := range []string{"Content-Type", "Content-Language"} {
		if value := header.Get(name); value != "" {
			w.Header().Set(name, value)
		}
	}
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/json")
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// newStudioProxy builds the proxy a Studio host of ours goes through. The stock
// Studio answers X-Frame-Options: DENY and frame-ancestors 'none', which no
// frame of another origin can satisfy: the proxy drops exactly those two and
// passes everything else through, which is what question 3 asks of the API.
func (a *app) newStudioProxy(transport http.RoundTripper) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Transport:     transport,
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = a.cfg.apiURL.Scheme
			pr.Out.URL.Host = a.cfg.apiURL.Host
			pr.Out.Host = pr.In.Host
			// Only the Studio cookie crosses to the API: the console's own
			// session id never leaves the console's host.
			pr.Out.Header.Del("Cookie")
			if cookie, err := pr.In.Cookie(studioCookie); err == nil {
				pr.Out.AddCookie(cookie)
			}
			pr.Out.Header.Del(csrfHeader)
		},
		ModifyResponse: func(response *http.Response) error {
			// A Set-Cookie from Studio would be planted on the console's own
			// origin, where the frame lives. Only the Studio session cookie is
			// the proxy's to pass, and it is host-only and HttpOnly already.
			if cookies := response.Header.Values("Set-Cookie"); len(cookies) > 0 {
				kept := make([]string, 0, len(cookies))
				for _, cookie := range cookies {
					if strings.HasPrefix(cookie, studioCookie+"=") {
						kept = append(kept, cookie)
					}
				}
				response.Header.Del("Set-Cookie")
				for _, cookie := range kept {
					response.Header.Add("Set-Cookie", cookie)
				}
			}
			response.Header.Del("X-Frame-Options")
			if policy := response.Header.Get("Content-Security-Policy"); policy != "" {
				response.Header.Set("Content-Security-Policy", dropFrameAncestors(policy))
			}
			// The hand-off redirects to "/" and Studio sends that on to
			// /project/default. The frame asked for one page, so the redirect
			// goes straight there instead: the menu entry then lands where it
			// says it does, in one hop.
			if wanted := response.Request.URL.Query().Get(frameTargetQuery); wanted != "" {
				if location := response.Header.Get("Location"); location == "/" || location == "" {
					response.Header.Set("Location", wanted)
				}
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			a.logger.Printf("studio %s: %v", r.URL.Path, err)
			writeError(w, http.StatusBadGateway, "the project's Studio did not answer")
		},
	}
}

// dropFrameAncestors takes the frame-ancestors directive out of a policy and
// keeps the rest of it, so the Studio's own rules still hold.
func dropFrameAncestors(policy string) string {
	parts := strings.Split(policy, ";")
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		if strings.HasPrefix(strings.TrimSpace(part), "frame-ancestors") {
			continue
		}
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			kept = append(kept, trimmed)
		}
	}
	return strings.Join(kept, "; ")
}

// validRef reports whether a host's first label is a project ref: twenty lower
// case letters, the shape the platform generates.
func validRef(ref string) bool {
	if len(ref) != 20 {
		return false
	}
	for _, r := range ref {
		if r < 'a' || r > 'z' {
			return false
		}
	}
	return true
}

// splitHostPort takes a port off a host, and answers the host whole when it
// carries none.
func splitHostPort(host string) (string, string) {
	if h, p, err := net.SplitHostPort(host); err == nil {
		return h, p
	}
	return host, ""
}

func (a *app) currentSession(r *http.Request) (*session, bool) {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil, false
	}
	return a.sessions.get(cookie.Value)
}

func (a *app) setSessionCookie(w http.ResponseWriter, opened *session) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    opened.id,
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
		Expires:  opened.expires,
	})
}

func (a *app) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"message": message})
}

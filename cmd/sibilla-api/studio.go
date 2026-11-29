package main

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"sibilla/internal/store"
)

// The Studio hand-off: the console asks for a one-time ticket for a project,
// the browser takes it to that project's Studio host, and the ticket becomes a
// host-only session cookie there.
const (
	// studioTicketTTL is how long a ticket can be redeemed. The browser follows
	// the redirect right away, so a minute is generous.
	studioTicketTTL = 60 * time.Second
	// studioSessionTTL caps a Studio session. A session also ends as soon as
	// the console token behind it stops working; this is the backstop for a
	// token that never expires.
	studioSessionTTL = 12 * time.Hour
	// studioRecheckAfter is how long a session is trusted before its console
	// token and membership are checked again. Signing out of the console ends
	// the Studio session within this window.
	studioRecheckAfter = 30 * time.Second
	// studioCookie is the host-only cookie holding the Studio session id. It is
	// set on the Studio host, never on a parent domain the tenant hosts share.
	studioCookie = "sibilla_studio"
	// studioEnterPath is where the browser lands with its ticket.
	studioEnterPath = "/_sibilla/enter"
)

// studioTicket is one hand-off: a project, the user it was made for, the
// console token that asked for it and the page the browser lands on.
type studioTicket struct {
	userID  uuid.UUID
	orgID   uuid.UUID
	ref     string
	token   string
	path    string
	expires time.Time
}

// studioSession is one open Studio. It is tied to the user, the project and
// the console token, so ending any of them ends it.
type studioSession struct {
	userID  uuid.UUID
	orgID   uuid.UUID
	ref     string
	token   string
	expires time.Time
	// checkedAt and valid are the last answer about the console token.
	checkedAt time.Time
	valid     bool
}

// studioStore keeps the tickets and the sessions in memory, like the console's
// own sessions: an API restart signs everyone out of Studio too.
type studioStore struct {
	mu       sync.Mutex
	tickets  map[string]*studioTicket
	sessions map[string]*studioSession
	now      func() time.Time
}

func newStudioStore() *studioStore {
	return &studioStore{
		tickets:  make(map[string]*studioTicket),
		sessions: make(map[string]*studioSession),
		now:      time.Now,
	}
}

// issue makes a ticket for a project and returns it with the address the
// browser has to take it to.
func (s *studioStore) issue(t studioTicket) (string, error) {
	ticket, err := randomToken()
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t.expires = s.now().Add(studioTicketTTL)
	s.tickets[ticket] = &t
	return ticket, nil
}

// redeem spends a ticket: it answers the session it describes and removes the
// ticket, so a second attempt finds nothing.
func (s *studioStore) redeem(ticket string) (studioTicket, bool) {
	if ticket == "" {
		return studioTicket{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	found, ok := s.tickets[ticket]
	if !ok {
		return studioTicket{}, false
	}
	delete(s.tickets, ticket)
	if !found.expires.After(s.now()) {
		return studioTicket{}, false
	}
	return *found, true
}

// open records a Studio session and returns its id.
func (s *studioStore) open(t studioTicket) (string, error) {
	id, err := randomToken()
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[id] = &studioSession{
		userID:    t.userID,
		orgID:     t.orgID,
		ref:       t.ref,
		token:     t.token,
		expires:   s.now().Add(studioSessionTTL),
		checkedAt: s.now(),
		valid:     true,
	}
	return id, nil
}

// get answers the session with this id, and whether it is still there at all.
func (s *studioStore) get(id string) (studioSession, bool) {
	if id == "" {
		return studioSession{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	found, ok := s.sessions[id]
	if !ok {
		return studioSession{}, false
	}
	if !found.expires.After(s.now()) {
		delete(s.sessions, id)
		return studioSession{}, false
	}
	return *found, true
}

// record stores the answer of a check. It answers the session as it stands now,
// and false when it was ended in the meantime.
func (s *studioStore) record(id string, valid bool) (studioSession, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	found, ok := s.sessions[id]
	if !ok {
		return studioSession{}, false
	}
	if !valid {
		delete(s.sessions, id)
		return studioSession{}, false
	}
	found.valid = valid
	found.checkedAt = s.now()
	return *found, true
}

// endProject ends every Studio session and ticket of a project, whose stack is
// going away.
func (s *studioStore) endProject(ref string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, session := range s.sessions {
		if session.ref == ref {
			delete(s.sessions, id)
		}
	}
	for ticket, found := range s.tickets {
		if found.ref == ref {
			delete(s.tickets, ticket)
		}
	}
}

// due reports whether a session's console token is worth checking again.
func (s *studioStore) due(session studioSession) bool {
	return !session.checkedAt.Add(studioRecheckAfter).After(s.now())
}

// randomToken draws a URL-safe 32 byte identifier.
func randomToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// studioHost is the host name a project's Studio answers on, and studioRef
// reads the project back out of it. A host that is not one of ours is not a
// Studio host.
func (a *api) studioHost(ref string) string {
	return ref + ".studio." + a.publicURL.Domain
}

func (a *api) studioRef(host string) (string, bool) {
	return hostRef(host, studioLabel, a.publicURL.Domain)
}

// The labels a project's own hosts carry, between the ref and the domain.
const (
	studioLabel = "studio"
	siteLabel   = "site"
	// refLength is the length of a project's ref, as the schema and the engine
	// spell it.
	refLength = 20
)

// hostRef reads the project a host names: exactly <ref>.<label>.<domain>, or
// <ref>.<domain> for an empty label, with a ref of 20 lowercase letters. Hosts
// compare case-insensitively, and a port is not part of the name.
func hostRef(host, label, domain string) (string, bool) {
	name, _, _ := strings.Cut(host, ":")
	suffix := "." + domain
	if label != "" {
		suffix = "." + label + suffix
	}
	ref, found := strings.CutSuffix(strings.ToLower(name), strings.ToLower(suffix))
	if !found || len(ref) != refLength {
		return "", false
	}
	for _, r := range ref {
		if r < 'a' || r > 'z' {
			return "", false
		}
	}
	return ref, true
}

// studioURL is the address a browser takes a ticket to.
func (a *api) studioURL(ref, ticket string) string {
	host := a.studioHost(ref)
	path := studioEnterPath + "?ticket=" + url.QueryEscape(ticket)
	if a.publicURL.Port == 0 {
		return a.publicURL.Scheme + "://" + host + path
	}
	return a.publicURL.Scheme + "://" + host + ":" + strconv.Itoa(a.publicURL.Port) + path
}

// studioTicketResponse is the answer to the ticket route: the ticket and the
// address to take it to, so the console needs to know neither the Studio domain
// nor the path.
type studioTicketResponse struct {
	Ticket string `json:"ticket"`
	URL    string `json:"url"`
}

// handleStudioTicket makes a one-time ticket for a project the user may see.
// Another organization's project is 404, like every other project route.
func (a *api) handleStudioTicket(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.backendProject(w, r, user)
	if !ok {
		return
	}
	if project.Status != store.ProjectHealthy {
		writeError(w, http.StatusConflict,
			"project "+project.Ref+" is "+managementStatus(project.Status)+", its Studio is not ready")
		return
	}

	path, ok := studioTicketPath(w, r)
	if !ok {
		return
	}

	ticket, err := a.studio.issue(studioTicket{
		userID: user.ID,
		orgID:  project.OrganizationID,
		ref:    project.Ref,
		token:  bearerOf(r),
		path:   path,
	})
	if err != nil {
		a.logger.Printf("issue a Studio ticket for %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot open Studio right now")
		return
	}
	if err := a.backend.RecordAudit(r.Context(), store.Actor{UserID: user.ID},
		project.OrganizationID, project.Ref, "studio.ticket_issued", nil); err != nil {
		a.logger.Printf("audit the Studio ticket of %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot record the Studio hand-off")
		return
	}
	writeJSON(w, http.StatusOK, studioTicketResponse{Ticket: ticket, URL: a.studioURL(project.Ref, ticket)})
}

// bearerOf returns the token the request authenticated with. The handlers that
// need it again later get it here rather than from a second parse.
func bearerOf(r *http.Request) string {
	token, err := bearerToken(r)
	if err != nil {
		return ""
	}
	return token
}

// serveStudio is the whole Studio host: a ticket becomes a session, and every
// other request is proxied once the session checks out. A request the session
// does not cover gets 403, never a redirect, which would say the project exists.
// Every answer of the host, a refusal included, is one the console may frame.
func (a *api) serveStudio(w http.ResponseWriter, r *http.Request) {
	framed := &frameWriter{ResponseWriter: w, origin: a.consoleOrigin()}
	w = framed
	ref, ok := a.studioRef(r.Host)
	if !ok {
		writeError(w, http.StatusNotFound, "no such Studio host")
		return
	}

	if asset, ok := studioFrameAssetFor(r.URL.Path); ok {
		serveStudioFrameAsset(w, asset)
		return
	}

	if r.URL.Path == studioEnterPath {
		a.handleStudioEnter(w, r, ref)
		return
	}

	session, ok := a.studioSessionFor(w, r, ref)
	if !ok {
		return
	}
	a.proxyStudio(w, r, session)
}

// handleStudioEnter spends a ticket and sets the Studio session cookie.
func (a *api) handleStudioEnter(w http.ResponseWriter, r *http.Request, ref string) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "the Studio hand-off is a GET")
		return
	}
	ticket, ok := a.studio.redeem(r.URL.Query().Get("ticket"))
	if !ok || ticket.ref != ref {
		writeError(w, http.StatusForbidden, "this Studio ticket is not valid any more")
		return
	}

	// The console token is checked once here as well: a ticket for a session
	// that was already signed out must not open Studio.
	user, _, err := a.backend.Authenticate(r.Context(), ticket.token)
	if err != nil || user.ID != ticket.userID {
		writeError(w, http.StatusForbidden, "this Studio ticket is not valid any more")
		return
	}
	member, err := a.backend.UserIsMember(r.Context(), ticket.orgID, user.ID)
	if err != nil || !member {
		writeError(w, http.StatusForbidden, "this Studio ticket is not valid any more")
		return
	}

	id, err := a.studio.open(ticket)
	if err != nil {
		a.logger.Printf("open a Studio session for %s: %v", ref, err)
		writeError(w, http.StatusInternalServerError, "cannot open Studio right now")
		return
	}
	if err := a.backend.RecordAudit(r.Context(), store.Actor{UserID: user.ID},
		ticket.orgID, ref, "studio.signed_in", nil); err != nil {
		// The session is open either way; an audit line that could not be
		// written must not take it away from the user who is already there.
		a.logger.Printf("audit the Studio sign-in of %s: %v", ref, err)
	}
	a.setStudioCookie(w, id)
	http.Redirect(w, r, ticket.path, http.StatusSeeOther)
}

// studioSessionFor answers the session the request's cookie names, checking
// the console token behind it when the last check is old enough.
func (a *api) studioSessionFor(w http.ResponseWriter, r *http.Request, ref string) (studioSession, bool) {
	cookie, err := r.Cookie(studioCookie)
	if err != nil {
		writeError(w, http.StatusForbidden, "this page needs a Studio session")
		return studioSession{}, false
	}
	session, ok := a.studio.get(cookie.Value)
	if !ok || session.ref != ref {
		a.clearStudioCookie(w)
		writeError(w, http.StatusForbidden, "this page needs a Studio session")
		return studioSession{}, false
	}

	if a.studio.due(session) {
		valid, err := a.studioSessionValid(r, session)
		if err != nil {
			// A store that does not answer neither opens nor closes the
			// session: the next request asks again.
			a.logger.Printf("check the Studio session of %s: %v", ref, err)
			writeError(w, http.StatusServiceUnavailable, "cannot check the Studio session right now")
			return studioSession{}, false
		}
		checked, ok := a.studio.record(cookie.Value, valid)
		if !ok {
			a.clearStudioCookie(w)
			writeError(w, http.StatusForbidden, "this Studio session is over")
			return studioSession{}, false
		}
		session = checked
	}
	if !session.valid {
		writeError(w, http.StatusForbidden, "this Studio session is over")
		return studioSession{}, false
	}
	return session, true
}

// studioSessionValid is the check a Studio session survives: the console token
// still works, it still belongs to the same user, that user is still in the
// project's organization, and the project is still healthy. An error is the
// store failing, not a refusal.
func (a *api) studioSessionValid(r *http.Request, session studioSession) (bool, error) {
	user, _, err := a.backend.Authenticate(r.Context(), session.token)
	switch {
	case errors.Is(err, store.ErrNotFound), errors.Is(err, store.ErrTokenRevoked), errors.Is(err, store.ErrTokenExpired):
		return false, nil
	case err != nil:
		return false, err
	}
	if user.ID != session.userID {
		return false, nil
	}
	member, err := a.backend.UserIsMember(r.Context(), session.orgID, session.userID)
	if err != nil || !member {
		return false, err
	}
	project, err := a.backend.ProjectByRef(r.Context(), session.ref)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return false, nil
	case err != nil:
		return false, err
	}
	return project.Status == store.ProjectHealthy, nil
}

// proxyStudio forwards one request to the project's Envoy with the basic auth
// credential added and the Studio cookie taken out. Nothing the browser gets
// back carries the credential or a WWW-Authenticate.
func (a *api) proxyStudio(w http.ResponseWriter, r *http.Request, session studioSession) {
	upstream, err := url.Parse(a.engine.EnvoyURL(session.ref))
	if err != nil {
		a.logger.Printf("build the Envoy address of %s: %v", session.ref, err)
		writeError(w, http.StatusInternalServerError, "cannot open Studio right now")
		return
	}
	auth, err := a.envoyAuth.get(r.Context(), session.ref, a.engine.EnvoyAuth)
	if err != nil {
		a.logger.Printf("read the Envoy credential of %s: %v", session.ref, err)
		writeError(w, http.StatusBadGateway, "the project's Studio does not answer")
		return
	}
	header := "Basic " + base64.StdEncoding.EncodeToString([]byte(auth.Username+":"+auth.Password))
	// Only a page loaded into a frame is ours to restyle. A tab of its own is
	// the whole Studio, and a WebSocket or a stream is never a page.
	framed := frameRequest(r) && r.Method == http.MethodGet

	proxy := &httputil.ReverseProxy{
		// -1 flushes every write straight through, for streaming and upgrades.
		FlushInterval: -1,
		Transport:     retryUnavailable{http.DefaultTransport},
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = upstream.Scheme
			pr.Out.URL.Host = upstream.Host
			pr.Out.Host = upstream.Host
			pr.Out.Header.Set("Authorization", header)
			// Envoy strips the Authorization header before Studio sees it.
			withoutStudioCookie(pr.Out)
			if framed {
				askForPlainBody(pr.Out)
			}
		},
		ModifyResponse: func(response *http.Response) error {
			response.Header.Del("WWW-Authenticate")
			if !framed {
				return nil
			}
			if err := framePage(response); err != nil {
				// The page is still the page: it goes out as Studio answered it,
				// and the one line says why it is not ours.
				a.logger.Printf("frame the Studio page of %s: %v", session.ref, err)
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if errors.Is(err, http.ErrAbortHandler) {
				panic(err)
			}
			a.logger.Printf("proxy to the Studio of %s: %v", session.ref, err)
			writeError(w, http.StatusBadGateway, "the project's Studio does not answer")
		},
	}
	proxy.ServeHTTP(w, r)
}

// retryUnavailable asks again, once, for a read that Envoy answered 503: it does so when
// Studio closes a connection it was reusing, and a lost script leaves Studio's page blank.
type retryUnavailable struct {
	next http.RoundTripper
}

func (t retryUnavailable) RoundTrip(r *http.Request) (*http.Response, error) {
	response, err := t.next.RoundTrip(r)
	if err != nil || response.StatusCode != http.StatusServiceUnavailable {
		return response, err
	}
	if (r.Method != http.MethodGet && r.Method != http.MethodHead) || r.Body != nil || r.Header.Get("Upgrade") != "" {
		return response, nil
	}
	_ = response.Body.Close()
	return t.next.RoundTrip(r)
}

// withoutStudioCookie takes our session cookie out of a request to Envoy and
// keeps any cookie Studio set for itself.
func withoutStudioCookie(r *http.Request) {
	cookies := r.Cookies()
	r.Header.Del("Cookie")
	for _, cookie := range cookies {
		if cookie.Name != studioCookie {
			r.AddCookie(cookie)
		}
	}
}

// setStudioCookie writes the host-only Studio session cookie. No Domain
// attribute: the tenant hosts share the parent domain and must never get it.
func (a *api) setStudioCookie(w http.ResponseWriter, id string) {
	http.SetCookie(w, &http.Cookie{
		Name:     studioCookie,
		Value:    id,
		Path:     "/",
		HttpOnly: true,
		Secure:   a.publicURL.Scheme == "https",
		SameSite: http.SameSiteLaxMode,
	})
}

func (a *api) clearStudioCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     studioCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   a.publicURL.Scheme == "https",
		SameSite: http.SameSiteLaxMode,
	})
}

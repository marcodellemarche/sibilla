package main

// serve-sites: the process that serves every project's static site, a
// Deployment of its own with no Kubernetes account and a read-only session.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"sibilla/internal/clientaddr"
	"sibilla/internal/engine"
	"sibilla/internal/store"
)

// sitesConfig is everything serve-sites takes from its environment: no engine
// setting, because it reads the platform database and answers on a host.
type sitesConfig struct {
	DatabaseURL   string
	ListenAddr    string
	ProjectDomain string
	// TrustedProxies are the hops an app's X-Forwarded-For is kept through.
	TrustedProxies clientaddr.Trusted
}

// sitesPoolSize bounds the connections this process holds. A request takes one
// for the moment of its reads and a client reading a body slowly holds none.
const sitesPoolSize = 10

func fromSitesEnv() (sitesConfig, error) {
	config := sitesConfig{
		DatabaseURL:   strings.TrimSpace(os.Getenv("SIBILLA_DATABASE_URL")),
		ListenAddr:    strings.TrimSpace(os.Getenv("SIBILLA_LISTEN_ADDR")),
		ProjectDomain: strings.TrimSpace(os.Getenv("SIBILLA_PROJECT_DOMAIN")),
	}
	var missing []string
	for name, value := range map[string]string{
		"SIBILLA_DATABASE_URL":   config.DatabaseURL,
		"SIBILLA_LISTEN_ADDR":    config.ListenAddr,
		"SIBILLA_PROJECT_DOMAIN": config.ProjectDomain,
	} {
		if value == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return sitesConfig{}, fmt.Errorf("serve-sites needs SIBILLA_DATABASE_URL, SIBILLA_LISTEN_ADDR and SIBILLA_PROJECT_DOMAIN; missing: %s",
			strings.Join(missing, ", "))
	}
	trusted, err := trustedProxiesFromEnv()
	if err != nil {
		return sitesConfig{}, err
	}
	config.TrustedProxies = trusted
	return config, nil
}

// runServeSites is the entry point of the subcommand.
func runServeSites(args []string) {
	log.SetFlags(log.LstdFlags | log.LUTC)

	config, err := fromSitesEnv()
	if err != nil {
		log.Fatalf("%v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// The migrations are the API's: this process opens the database read-only
	// and answers not ready until they are there.
	s, err := store.OpenReadOnly(ctx, config.DatabaseURL, sitesPoolSize)
	if err != nil {
		log.Fatalf("%v", err)
	}
	defer s.Close()

	server := &http.Server{
		Addr:              config.ListenAddr,
		Handler:           newSitesHandler(s, config.ProjectDomain, config.TrustedProxies, log.Default()),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()

	log.Printf("serving sites on %s for *.site.%s", config.ListenAddr, config.ProjectDomain)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("%v", err)
	}
}

// siteStore is the part of the store the site server reads.
type siteStore interface {
	SiteServes(ctx context.Context) error
	LiveSiteFor(ctx context.Context, projectRef string) (store.LiveSite, error)
	SiteFileAt(ctx context.Context, projectRef string, deploy int, path string) (store.SiteFile, error)
	SiteBodyAt(ctx context.Context, projectRef, sha string, offset, length int64) ([]byte, error)
	SiteDomainProject(ctx context.Context, host string) (string, error)
	ProjectByRef(ctx context.Context, ref string) (store.Project, error)
}

// sitesServer answers one project's site on its host.
type sitesServer struct {
	store         siteStore
	projectDomain string
	logger        *log.Logger
	// proxy sends the requests of a site whose live deploy is an image to
	// the project's app.
	proxy http.Handler
}

// newSitesHandler builds the whole handler: the health check on every host that
// is not a site host, and the site itself on the ones that are.
func newSitesHandler(s siteStore, projectDomain string, trusted clientaddr.Trusted, logger *log.Logger) http.Handler {
	return newSitesHandlerWithApps(s, projectDomain, trusted, logger, engine.AppHost)
}

// newSitesHandlerWithApps is newSitesHandler with where each project's app
// answers, which the tests point at a server of their own.
func newSitesHandlerWithApps(s siteStore, projectDomain string, trusted clientaddr.Trusted, logger *log.Logger, appAddress func(ref string) string) http.Handler {
	return &sitesServer{store: s, projectDomain: projectDomain, logger: logger, proxy: newAppProxy(appAddress, trusted, logger)}
}

func (s *sitesServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ref, ok := hostRef(r.Host, siteLabel, s.projectDomain)
	if !ok {
		if apiRef, isAPI := hostRef(r.Host, "", s.projectDomain); isAPI {
			s.serveAbsentBackend(w, r, apiRef)
			return
		}
		ref, ok = s.customDomainRef(w, r)
		if ref != "" {
			s.serveSite(w, r, ref)
			return
		}
		if !ok {
			return
		}
		// A host that is not a site's answers the probe and nothing else: a
		// wildcard certificate or a stray DNS record must not make this server
		// look like it serves anything there.
		if r.URL.Path == healthPath && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			s.handleHealth(w, r)
			return
		}
		s.notFound(w, r, "there is no site at this address")
		return
	}
	s.serveSite(w, r, ref)
}

// customDomainRef is the project a host outside the platform's domain is a
// custom domain of, read on every request so a new domain needs no restart. It
// answers "" and true for a host nobody has, and false once it has answered the
// request itself because the store could not be read.
func (s *sitesServer) customDomainRef(w http.ResponseWriter, r *http.Request) (string, bool) {
	host := customHost(r.Host)
	if host == "" {
		return "", true
	}
	domain := strings.ToLower(s.projectDomain)
	if host == domain || strings.HasSuffix(host, "."+domain) {
		return "", true
	}
	ref, err := s.store.SiteDomainProject(r.Context(), host)
	switch {
	case err == nil:
		return ref, true
	case errors.Is(err, store.ErrNotFound):
		return "", true
	default:
		s.logger.Printf("read the custom domain %s: %v", host, err)
		writePlain(w, http.StatusServiceUnavailable, "the site is not available right now")
		return "", false
	}
}

// customHost is the Host header as the store keeps a domain: lower case, with
// no port and no final dot. Anything that cannot be a host name is "", which no
// domain is.
func customHost(header string) string {
	name, _, _ := strings.Cut(header, ":")
	name = strings.TrimSuffix(strings.ToLower(name), ".")
	// The probe asks on the pod's address, and an address is never a domain.
	if name == "" || len(name) > 253 || net.ParseIP(name) != nil {
		return ""
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '.') {
			return ""
		}
	}
	return name
}

// healthPath is what the probe asks for.
const healthPath = "/healthz"

// handleHealth answers ok once the platform database has the schema this server
// reads, so a pod that comes up before the API has migrated is not ready.
func (s *sitesServer) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if err := s.store.SiteServes(ctx); err != nil {
		s.logger.Printf("health: %v", err)
		writePlain(w, http.StatusServiceUnavailable, "the platform database is not ready for this server")
		return
	}
	writePlain(w, http.StatusOK, "ok")
}

func writePlain(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

// absentBackendAnswer is the body a client of a project's API gets while the
// project has no backend: supabase-js turns its message into the error.
type absentBackendAnswer struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// serveAbsentBackend answers <ref>.<domain>, which reaches this server only
// through the site Ingress of a project with no backend. Any method is
// answered, with the CORS headers a browser needs to let the app read it.
func (s *sitesServer) serveAbsentBackend(w http.ResponseWriter, r *http.Request, ref string) {
	project, err := s.store.ProjectByRef(r.Context(), ref)
	switch {
	case errors.Is(err, store.ErrNotFound):
		s.notFound(w, r, "there is no project at this address")
		return
	case err != nil:
		s.logger.Printf("read the project %s: %v", ref, err)
		writePlain(w, http.StatusServiceUnavailable, "the project is not available right now")
		return
	case project.Status.GoingAway():
		s.notFound(w, r, "there is no project at this address")
		return
	}

	header := w.Header()
	header.Set("Access-Control-Allow-Origin", "*")
	header.Set("Cache-Control", "no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	if r.Method == http.MethodOptions {
		allowMethods := r.Header.Get("Access-Control-Request-Method")
		if allowMethods == "" {
			allowMethods = "GET, HEAD, POST, PUT, PATCH, DELETE, OPTIONS"
		}
		header.Set("Access-Control-Allow-Methods", allowMethods)
		if headers := r.Header.Get("Access-Control-Request-Headers"); headers != "" {
			header.Set("Access-Control-Allow-Headers", headers)
		}
		header.Set("Access-Control-Max-Age", "600")
		w.WriteHeader(http.StatusNoContent)
		return
	}

	answer := absentBackendAnswer{Code: "no_backend", Message: "project " + ref + " has no backend"}
	// A project with a backend meets this host only for the moment its
	// Ingress takes to change, which for a new backend is while it comes up.
	switch {
	case project.Status == store.ProjectAwaitingRestore:
		answer = absentBackendAnswer{Code: "backend_awaiting_restore", Message: "the backend of project " + ref + " is waiting to be restored"}
	case project.Status.HasBackend():
		answer = absentBackendAnswer{Code: "backend_coming_up", Message: "the backend of project " + ref + " is coming up"}
	}
	body, _ := json.Marshal(answer)
	header.Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusServiceUnavailable)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

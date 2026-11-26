package main

// serve-sites: the process that serves every project's static site, a
// Deployment of its own with no Kubernetes account and a read-only session.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"sibilla/internal/store"
)

// sitesConfig is everything serve-sites takes from its environment: no engine
// setting, because it reads the platform database and answers on a host.
type sitesConfig struct {
	DatabaseURL   string
	ListenAddr    string
	ProjectDomain string
}

// sitesDrainDelay is how long a stopping sites server keeps answering, which is
// longer than the ingress takes to stop sending it requests.
const sitesDrainDelay = 5 * time.Second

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
		Handler:           newSitesHandler(s, config.ProjectDomain, log.Default()),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	go func() {
		<-ctx.Done()
		// The ingress takes a few seconds to drop a pod that is going, and a
		// request that lands on it meanwhile would wait on a server that is
		// gone: it keeps answering until it has been dropped (decision 0022).
		time.Sleep(sitesDrainDelay)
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
}

// sitesServer answers one project's site on its host.
type sitesServer struct {
	store         siteStore
	projectDomain string
	logger        *log.Logger
}

// newSitesHandler builds the whole handler: the health check on every host that
// is not a site host, and the site itself on the ones that are.
func newSitesHandler(s siteStore, projectDomain string, logger *log.Logger) http.Handler {
	return &sitesServer{store: s, projectDomain: projectDomain, logger: logger}
}

func (s *sitesServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ref, ok := hostRef(r.Host, siteLabel, s.projectDomain)
	if !ok {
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

// healthPath is what the probe asks for.
const healthPath = "/healthz"

// handleHealth answers ok when the sites tables can be read, so a pod that comes
// up before the API has migrated is not ready.
func (s *sitesServer) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if err := s.store.SiteServes(ctx); err != nil {
		s.logger.Printf("health: %v", err)
		writePlain(w, http.StatusServiceUnavailable, "the sites tables are not readable")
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

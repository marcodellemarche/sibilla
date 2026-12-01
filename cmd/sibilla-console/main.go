// Command sibilla-console renders the console: sign-in, organizations,
// projects, their site and access tokens, all through the platform API.
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"sibilla/internal/clientaddr"
)

// config is everything the console takes from its environment.
type config struct {
	ListenAddr string
	// APIURL is the platform API's base URL, without a trailing slash.
	APIURL string
	// ConsoleURL is the console's own public URL, https://console.<domain>[:port].
	ConsoleURL string
	// CLIDir is the folder the CLI binaries are served from, SIBILLA_CLI_DIR.
	// Empty is a console that serves none, which is a binary built by hand.
	CLIDir string
	// SessionTTL is how long a session lives; it never outlives the token.
	SessionTTL time.Duration
	// SecureCookies is nil to decide from the request's scheme.
	SecureCookies *bool
	// TrustedProxies are the peers a client's address is read through: the
	// pod network and the proxies in SIBILLA_TRUSTED_PROXIES.
	TrustedProxies clientaddr.Trusted
}

func configFromEnv() (config, error) {
	c := config{
		ListenAddr:    strings.TrimSpace(os.Getenv("SIBILLA_CONSOLE_LISTEN_ADDR")),
		APIURL:        strings.TrimSpace(os.Getenv("SIBILLA_API_URL")),
		ConsoleURL:    strings.TrimSpace(os.Getenv("SIBILLA_CONSOLE_URL")),
		CLIDir:        strings.TrimSpace(os.Getenv("SIBILLA_CLI_DIR")),
		SessionTTL:    time.Duration(parseInt(os.Getenv("SIBILLA_CONSOLE_SESSION_HOURS"), 12)) * time.Hour,
		SecureCookies: parseSecureCookies(os.Getenv("SIBILLA_CONSOLE_SECURE_COOKIES")),
	}
	var missing []string
	if c.ListenAddr == "" {
		missing = append(missing, "SIBILLA_CONSOLE_LISTEN_ADDR")
	}
	if c.APIURL == "" {
		missing = append(missing, "SIBILLA_API_URL")
	}
	if c.ConsoleURL == "" {
		missing = append(missing, "SIBILLA_CONSOLE_URL")
	}
	if len(missing) > 0 {
		return config{}, errors.New("the console reads its settings from the environment; missing: " + strings.Join(missing, ", "))
	}
	if _, err := parseConsoleURL(c.ConsoleURL); err != nil {
		return config{}, err
	}
	trusted, err := clientaddr.WithProxies(os.Getenv("SIBILLA_TRUSTED_PROXIES"))
	if err != nil {
		return config{}, errors.New("SIBILLA_TRUSTED_PROXIES: " + err.Error())
	}
	c.TrustedProxies = trusted
	return c, nil
}

// version is the version this image was built from, set at link time from
// SIBILLA_VERSION. The CLI binaries in the image carry the same string.
var version = "dev"

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)

	c, err := configFromEnv()
	if err != nil {
		log.Fatalf("%v", err)
	}

	srv, err := newServer(newClient(c.APIURL), newSessionStore(c.SessionTTL), log.Default(), c.SecureCookies, c.ConsoleURL, c.CLIDir)
	if err != nil {
		log.Fatalf("build the pages: %v", err)
	}

	srv.trustedProxies = c.TrustedProxies
	srv.releases = newReleases(releaseURL)

	server := &http.Server{
		Addr:              c.ListenAddr,
		Handler:           srv.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go srv.releases.watch(ctx, version)
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()

	log.Printf("listening on %s, the platform API is %s", c.ListenAddr, c.APIURL)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("%v", err)
	}
}

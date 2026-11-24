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
)

// config is everything the console takes from its environment.
type config struct {
	ListenAddr string
	// ConsoleURL is the console's own public URL, https://console.<domain>[:port].
	ConsoleURL string
	// APIURL is the platform API's base URL. It is the one the cluster reaches,
	// http://sibilla-api.sibilla-system.svc, and falls back to the public one.
	APIURL string
	// SessionTTL is how long a session lives; it never outlives the token.
	SessionTTL time.Duration
	// SecureCookies is nil to decide from the request's scheme.
	SecureCookies *bool
}

func configFromEnv() (config, error) {
	c := config{
		ListenAddr:    strings.TrimSpace(os.Getenv("SIBILLA_CONSOLE_LISTEN_ADDR")),
		ConsoleURL:    strings.TrimSpace(os.Getenv("SIBILLA_CONSOLE_URL")),
		APIURL:        strings.TrimSpace(os.Getenv("SIBILLA_API_URL")),
		SessionTTL:    time.Duration(parseInt(os.Getenv("SIBILLA_CONSOLE_SESSION_HOURS"), 12)) * time.Hour,
		SecureCookies: parseSecureCookies(os.Getenv("SIBILLA_CONSOLE_SECURE_COOKIES")),
	}
	var missing []string
	if c.ListenAddr == "" {
		missing = append(missing, "SIBILLA_CONSOLE_LISTEN_ADDR")
	}
	if c.ConsoleURL == "" {
		missing = append(missing, "SIBILLA_CONSOLE_URL")
	}
	if len(missing) > 0 {
		return config{}, errors.New("the console reads its settings from the environment; missing: " + strings.Join(missing, ", "))
	}
	platform, err := parsePlatformAddress(c.ConsoleURL)
	if err != nil {
		return config{}, err
	}
	if c.APIURL == "" {
		c.APIURL = "https://" + withPort("api."+platform.host, platform.port)
	}
	return c, nil
}

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)

	c, err := configFromEnv()
	if err != nil {
		log.Fatalf("%v", err)
	}

	srv, err := newServer(newClient(c.APIURL), newSessionStore(c.SessionTTL), log.Default(), c.SecureCookies, c.ConsoleURL)
	if err != nil {
		log.Fatalf("build the pages: %v", err)
	}

	server := &http.Server{
		Addr:              c.ListenAddr,
		Handler:           srv.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()

	log.Printf("listening on %s, the console is %s, the platform API is %s", c.ListenAddr, c.ConsoleURL, c.APIURL)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("%v", err)
	}
}

package main

import (
	"crypto/tls"
	"embed"
	"errors"
	"flag"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

//go:embed all:webdist
var webFiles embed.FS

// config is what the stand-in needs to know about the environment it stands in
// for. Every value comes from a flag or the environment, so verify.sh points it
// at the local environment without a file of its own.
type config struct {
	// listen is the address the browser reaches the console on.
	listen string
	// consoleHost is the name the console answers on, for the Studio origins.
	consoleHost string
	// apiURL is the platform API this console is a client of.
	apiURL *url.URL
	// domain is the platform's domain, from which the Studio hosts are built.
	domain string
	// caFile is the local authority the API's certificate is checked against.
	caFile string
	// tls is whether this server answers HTTPS, which decides the scheme of a
	// Studio frame address.
	tls bool
}

func main() {
	log.SetFlags(log.LstdFlags)
	log.SetPrefix("console-spike ")

	cfg := config{}
	apiURL := flag.String("api", envOr("SIBILLA_API_URL", "https://api.sibilla.localhost:18443"), "platform API base URL")
	flag.StringVar(&cfg.listen, "listen", envOr("SIBILLA_CONSOLE_LISTEN", "127.0.0.1:18090"), "comma-separated addresses to listen on")
	flag.StringVar(&cfg.consoleHost, "console-host", envOr("SIBILLA_CONSOLE_HOST", "console.sibilla.localhost"), "the name the console answers on")
	flag.StringVar(&cfg.domain, "domain", envOr("SIBILLA_DOMAIN", "sibilla.localhost"), "the platform's domain")
	flag.StringVar(&cfg.caFile, "ca", envOr("SIBILLA_CA_FILE", ""), "PEM file of the authority the API's certificate is checked against")
	certFile := flag.String("tls-cert", envOr("SIBILLA_CONSOLE_TLS_CERT", ""), "PEM certificate for the console host, empty for plain HTTP")
	keyFile := flag.String("tls-key", envOr("SIBILLA_CONSOLE_TLS_KEY", ""), "PEM key for the console host")
	flag.Parse()

	cfg.tls = *certFile != "" || *keyFile != ""
	parsed, err := url.Parse(*apiURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		log.Fatalf("the API address %q is not an https URL", *apiURL)
	}
	cfg.apiURL = parsed

	static, err := newStaticHandler(webFiles)
	if err != nil {
		log.Fatalf("read the embedded web application: %v", err)
	}
	app, err := newApp(cfg, static)
	if err != nil {
		log.Fatalf("%v", err)
	}

	// Every host of ours lives under the platform's domain, and *.localhost
	// resolves to both 127.0.0.1 and ::1 here, so the console listens on every
	// address it was given: a browser that picks one of the two must find it.
	addresses := strings.Split(cfg.listen, ",")
	servers := make([]*http.Server, 0, len(addresses))
	for index, address := range addresses {
		address = strings.TrimSpace(address)
		if address == "" {
			continue
		}
		server := &http.Server{Addr: address, Handler: app, ReadHeaderTimeout: 10 * time.Second}
		scheme := "http"
		if *certFile != "" || *keyFile != "" {
			if *certFile == "" || *keyFile == "" {
				log.Fatal("a TLS console needs both -tls-cert and -tls-key")
			}
			server.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
			scheme = "https"
		}
		servers = append(servers, server)
		log.Printf("listening on %s://%s, API %s", scheme, address, cfg.apiURL)
		if index == len(addresses)-1 {
			continue
		}
		go func(address, scheme string, server *http.Server) {
			if scheme == "https" {
				log.Print(server.ListenAndServeTLS(*certFile, *keyFile))
				return
			}
			log.Print(server.ListenAndServe())
		}(address, scheme, server)
	}
	last := servers[len(servers)-1]
	if last.TLSConfig != nil {
		err = last.ListenAndServeTLS(*certFile, *keyFile)
	} else {
		err = last.ListenAndServe()
	}
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("serve: %v", err)
	}
}

func envOr(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

// studioHostFor is the host a project's Studio answers on, the one the API
// computes from the platform's domain.
func (c config) studioHostFor(ref string) string {
	return ref + ".studio." + c.domain
}

// studioRef reads a project ref back out of a Studio host. A host that is not
// one of ours is not a Studio host, so the request is the shell's.
func (c config) studioRef(host string) (string, bool) {
	name, _ := splitHostPort(host)
	ref, found := strings.CutSuffix(name, ".studio."+c.domain)
	if !found || !validRef(ref) {
		return "", false
	}
	return ref, true
}

// projectBase is where the platform's own hosts answer, without the project's
// name in front: the scheme, the domain and the port a project URL is built from.
func (c config) projectBase() string {
	host := c.domain
	if port := c.apiURL.Port(); port != "" && port != "443" {
		host = net.JoinHostPort(host, port)
	}
	return c.apiURL.Scheme + "://" + host
}

// studioOrigin is the origin a Studio frame is loaded from: this same server,
// under a Studio host name. The port has to be in the policy: a host source
// without one matches the scheme's default port only, so a frame on 18090 would
// be blocked by a policy that says *.sibilla.localhost.
func (c config) studioOrigin() string {
	host := "*." + c.domain
	if port := c.port(); port != "" && port != "443" {
		host = net.JoinHostPort(host, port)
	}
	return c.scheme() + "://" + host
}

// port is the port the console listens on, and the one a Studio host is reached
// on too, since this server answers both. It is the first address's port.
func (c config) port() string {
	first, _, _ := strings.Cut(c.listen, ",")
	_, port := splitHostPort(strings.TrimSpace(first))
	return port
}

// scheme is how the browser reaches this server.
func (c config) scheme() string {
	if c.tls {
		return "https"
	}
	return "http"
}

// staticHandler answers the built application: a file when the path names one,
// the index page otherwise, because the routes live in the browser.
type staticHandler struct {
	files fs.FS
}

func newStaticHandler(embedded embed.FS) (*staticHandler, error) {
	sub, err := fs.Sub(embedded, "webdist")
	if err != nil {
		return nil, err
	}
	return &staticHandler{files: sub}, nil
}

func (s *staticHandler) has(path string) bool {
	info, err := fs.Stat(s.files, path)
	return err == nil && !info.IsDir()
}

func (s *staticHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/")
	if path == "" || !s.has(path) {
		if !s.has("index.html") {
			http.Error(w, "the web application is not built: run verify.sh", http.StatusServiceUnavailable)
			return
		}
		path = "index.html"
	}
	// A spike is rebuilt often, and a cached page hides a change.
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFileFS(w, r, s.files, path)
}

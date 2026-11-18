// Command console is the stand-in console for the Studio spike: a login form, a
// project list, and one reverse proxy per project that hands the browser to that
// project's stock Studio without a second login.
package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"time"
)

type user struct {
	name   string
	pass   string
	sees   []string
	cookie string
}

// project is one Supabase project: where its Envoy listens, the basic auth
// credentials Envoy expects, and the two ways the console serves its Studio.
type project struct {
	ref        string
	upstream   *url.URL
	basicAuth  string
	studioHost string
	prefix     string
}

type server struct {
	cookieDomain string
	projects     map[string]*project
	users        []*user
	byCookie     map[string]*user
}

func main() {
	addr := flag.String("addr", "127.0.0.1:18080", "listen address")
	// Every host of the spike lives under one domain, and *.localhost resolves to
	// both 127.0.0.1 and ::1 on this machine, so the console listens on both.
	addr6 := flag.String("addr6", "", "a second listen address, for IPv6")
	cookieDomain := flag.String("cookie-domain", "", "domain the session cookie is set for")
	projectsFile := flag.String("projects", "", "JSON file with the projects to proxy")
	flag.Parse()
	if *projectsFile == "" {
		log.Fatal("console: -projects is required")
	}
	s, err := load(*projectsFile)
	if err != nil {
		log.Fatalf("console: %v", err)
	}
	s.cookieDomain = *cookieDomain

	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleHome)
	mux.HandleFunc("/login", s.handleLogin)
	mux.HandleFunc("/logout", s.handleLogout)
	mux.HandleFunc("/projects/", s.handlePrefixed)

	addrs := []string{*addr}
	if *addr6 != "" {
		addrs = append(addrs, *addr6)
	}
	var listener net.Listener
	for i, a := range addrs {
		ln, err := net.Listen("tcp", a)
		if err != nil {
			log.Fatalf("console: %v", err)
		}
		log.Printf("console: listening on http://%s with %d projects", ln.Addr(), len(s.projects))
		srv := &http.Server{Handler: s.hostAware(mux), ReadHeaderTimeout: 10 * time.Second}
		if i == len(addrs)-1 {
			log.Fatal(srv.Serve(ln))
		}
		listener = ln
		go func() { log.Print(srv.Serve(listener)) }()
	}
}

// hostAware splits the two designs: a Studio host goes straight to that
// project's proxy, everything else is the console itself.
func (s *server) hostAware(mux http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// r.Host still carries the port, the configured Studio hosts do not.
		host := strings.Split(r.Host, ":")[0]
		rec := &statusRecorder{ResponseWriter: w, status: 200}
		defer func() { log.Printf("%s %s%s -> %d", r.Method, r.Host, r.URL.Path, rec.status) }()
		for _, p := range s.projects {
			if strings.EqualFold(host, p.studioHost) {
				s.serveStudio(rec, r, p)
				return
			}
		}
		mux.ServeHTTP(rec, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (s *server) handleHome(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	u := s.currentUser(r)
	if u == nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, "<!doctype html><html><head><meta charset=\"utf-8\"><title>Sibilla spike console</title></head><body>\n<h1>Projects for %s</h1><ul>\n", u.name)
	for _, ref := range u.sees {
		p := s.projects[ref]
		if p == nil {
			continue
		}
		fmt.Fprintf(w, "<li id=\"project-%s\"><a id=\"open-%s\" href=\"http://%s/\">%s</a></li>\n", ref, ref, p.studioHost, ref)
	}
	fmt.Fprint(w, "</ul><form method=\"post\" action=\"/logout\"><button type=\"submit\">Sign out</button></form>\n</body></html>")
}

func (s *server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, "<!doctype html><html><head><meta charset=\"utf-8\"><title>Sign in</title></head><body>\n"+
			"<form method=\"post\" action=\"/login\">\n"+
			"<label>User <input name=\"user\" id=\"user\"></label>\n"+
			"<label>Password <input name=\"pass\" id=\"pass\" type=\"password\"></label>\n"+
			"<button type=\"submit\" id=\"sign-in\">Sign in</button>\n</form></body></html>")
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	name, pass := r.PostFormValue("user"), r.PostFormValue("pass")
	for _, u := range s.users {
		if u.name == name && u.pass == pass {
			http.SetCookie(w, &http.Cookie{
				Name:     "sibilla_session",
				Value:    u.cookie,
				Domain:   s.cookieDomain,
				Path:     "/",
				HttpOnly: true,
				SameSite: http.SameSiteLaxMode,
			})
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
	}
	http.Error(w, "wrong user or password", http.StatusUnauthorized)
}

func (s *server) handleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: "sibilla_session", Value: "", Domain: s.cookieDomain, Path: "/", MaxAge: -1})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *server) currentUser(r *http.Request) *user {
	c, err := r.Cookie("sibilla_session")
	if err != nil {
		return nil
	}
	return s.byCookie[c.Value]
}

func (s *server) allowed(u *user, ref string) bool {
	if u == nil {
		return false
	}
	for _, seen := range u.sees {
		if seen == ref {
			return true
		}
	}
	return false
}

// serveStudio is the whole design: the console session is checked here and the
// basic auth Envoy wants is added here. Neither reaches the browser.
func (s *server) serveStudio(w http.ResponseWriter, r *http.Request, p *project) {
	if !s.allowed(s.currentUser(r), p.ref) {
		refuse(w, p)
		return
	}
	proxy(w, r, p, r.URL.Path)
}

// handlePrefixed is the path-prefix variant of question 2, on the console host.
func (s *server) handlePrefixed(w http.ResponseWriter, r *http.Request) {
	for _, p := range s.projects {
		if r.URL.Path != p.prefix && !strings.HasPrefix(r.URL.Path, p.prefix+"/") {
			continue
		}
		if !s.allowed(s.currentUser(r), p.ref) {
			refuse(w, p)
			return
		}
		rest := strings.TrimPrefix(r.URL.Path, p.prefix)
		if rest == "" {
			http.Redirect(w, r, p.prefix+"/", http.StatusSeeOther)
			return
		}
		proxy(w, r, p, rest)
		return
	}
	log.Printf("no project prefix for %q, known: %s", r.URL.Path, s.prefixes())
	http.NotFound(w, r)
}

func (s *server) prefixes() string {
	var out []string
	for _, p := range s.projects {
		out = append(out, p.prefix)
	}
	return strings.Join(out, " ")
}

func refuse(w http.ResponseWriter, p *project) {
	http.Error(w, "this account may not open project "+p.ref, http.StatusForbidden)
}

func proxy(w http.ResponseWriter, r *http.Request, p *project, path string) {
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = p.upstream.Scheme
			pr.Out.URL.Host = p.upstream.Host
			pr.Out.URL.Path = path
			pr.Out.URL.RawPath = ""
			pr.Out.Host = p.upstream.Host
			pr.Out.Header.Set("Authorization", p.basicAuth)
			pr.Out.Header.Del("Cookie")
		},
		ModifyResponse: func(resp *http.Response) error {
			if h := resp.Header.Get("WWW-Authenticate"); h != "" {
				log.Printf("WARNING: upstream answered %s with WWW-Authenticate %q", p.ref, h)
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			log.Printf("proxy to %s failed: %v", p.ref, err)
			http.Error(w, "upstream unavailable", http.StatusBadGateway)
		},
	}
	rp.ServeHTTP(w, r)
}

type configFile struct {
	Projects []struct {
		Ref        string `json:"ref"`
		Upstream   string `json:"upstream"`
		Username   string `json:"username"`
		Password   string `json:"password"`
		StudioHost string `json:"studio_host"`
		Prefix     string `json:"prefix"`
	} `json:"projects"`
	Users []struct {
		Name     string   `json:"name"`
		Password string   `json:"password"`
		Sees     []string `json:"sees"`
	} `json:"users"`
}

func load(path string) (*server, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f configFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	s := &server{projects: map[string]*project{}, byCookie: map[string]*user{}}
	for _, p := range f.Projects {
		u, err := url.Parse(p.Upstream)
		if err != nil {
			return nil, fmt.Errorf("project %s: %w", p.Ref, err)
		}
		s.projects[p.Ref] = &project{
			ref:        p.Ref,
			upstream:   u,
			basicAuth:  "Basic " + base64.StdEncoding.EncodeToString([]byte(p.Username+":"+p.Password)),
			studioHost: p.StudioHost,
			prefix:     p.Prefix,
		}
	}
	for _, u := range f.Users {
		cookie, err := randomHex()
		if err != nil {
			return nil, err
		}
		nu := &user{name: u.Name, pass: u.Password, sees: u.Sees, cookie: cookie}
		s.users = append(s.users, nu)
		s.byCookie[cookie] = nu
	}
	return s, nil
}

func randomHex() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

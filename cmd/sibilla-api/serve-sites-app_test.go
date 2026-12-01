package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"sibilla/internal/clientaddr"
	"sibilla/internal/store"
)

// loopbackAsTraefik trusts the test's own connections the way the sites server
// trusts Traefik's, so the X-Forwarded-For a test sends stands for Traefik's.
var loopbackAsTraefik = clientaddr.Trusted{netip.MustParsePrefix("127.0.0.0/8")}

// appEcho is what the test app answers: what it was asked, as it saw it.
type appEcho struct {
	Method string      `json:"method"`
	Path   string      `json:"path"`
	Host   string      `json:"host"`
	Body   string      `json:"body"`
	Header http.Header `json:"header"`
}

// testApp is an app behind the proxy: it echoes, streams, upgrades to an echo
// over the raw connection, and answers a status and a header of its own.
func testApp(t *testing.T) (*httptest.Server, chan struct{}) {
	t.Helper()
	release := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/stream", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "first\n")
		w.(http.Flusher).Flush()
		<-release
		_, _ = io.WriteString(w, "second\n")
	})
	mux.HandleFunc("/socket", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") != "websocket" {
			http.Error(w, "not an upgrade", http.StatusBadRequest)
			return
		}
		conn, buffered, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = buffered.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
		_ = buffered.Flush()
		line, err := buffered.ReadString('\n')
		if err == nil {
			_, _ = conn.Write([]byte("echo " + line))
		}
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("X-App", "yes")
		w.Header().Add("Set-Cookie", "__prerender_bypass=1; Path=/; HttpOnly")
		w.WriteHeader(http.StatusTeapot)
		_ = json.NewEncoder(w).Encode(appEcho{Method: r.Method, Path: r.URL.RequestURI(), Host: r.Host, Body: string(body), Header: r.Header})
	})
	server := httptest.NewServer(mux)
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
		server.Close()
	})
	return server, release
}

// appSite serves a site whose live deploy is an image, with its app at address,
// on a real listener so the upgrade and the streaming go through a connection.
func appSite(t *testing.T, address string) *httptest.Server {
	t.Helper()
	sites := &fakeSiteStore{project: testSiteRef, deploy: 2, kind: store.DeployImage,
		domains: map[string]string{"www.example.com": testSiteRef}}
	handler := newSitesHandlerWithApps(sites, testProjectDomain, loopbackAsTraefik, log.New(discardWriter{}, "", 0),
		func(ref string) string {
			if ref != testSiteRef {
				t.Errorf("the proxy asked for the app of %q", ref)
			}
			return address
		})
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server
}

func siteHost() string { return testSiteRef + ".site." + testProjectDomain }

func TestTheAppGetsEveryMethodBodyAndTheOriginalHost(t *testing.T) {
	app, _ := testApp(t)
	site := appSite(t, strings.TrimPrefix(app.URL, "http://"))

	for _, host := range []string{siteHost(), "www.example.com"} {
		req, _ := http.NewRequest(http.MethodPost, site.URL+"/api/revalidate?tag=posts", strings.NewReader(`{"tag":"posts"}`))
		req.Host = host
		req.Header.Set("Cookie", "__prerender_bypass=1")
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("X-Forwarded-For", "203.0.113.9")
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST: %v", err)
		}
		var echo appEcho
		_ = json.NewDecoder(response.Body).Decode(&echo)
		response.Body.Close()

		if response.StatusCode != http.StatusTeapot || response.Header.Get("X-App") != "yes" ||
			!strings.Contains(response.Header.Get("Set-Cookie"), "__prerender_bypass") {
			t.Errorf("%s: the app's answer did not pass through: %d %v", host, response.StatusCode, response.Header)
		}
		if echo.Method != http.MethodPost || echo.Path != "/api/revalidate?tag=posts" || echo.Body != `{"tag":"posts"}` {
			t.Errorf("%s: the app saw %+v", host, echo)
		}
		if echo.Host != host || echo.Header.Get("X-Forwarded-Host") != host {
			t.Errorf("%s: the app saw host %q and X-Forwarded-Host %q", host, echo.Host, echo.Header.Get("X-Forwarded-Host"))
		}
		if echo.Header.Get("X-Forwarded-Proto") != "https" || echo.Header.Get("Cookie") != "__prerender_bypass=1" {
			t.Errorf("%s: the app saw %v", host, echo.Header)
		}
		if got := echo.Header.Get("X-Forwarded-For"); !strings.HasPrefix(got, "203.0.113.9, 127.0.0.1") {
			t.Errorf("%s: X-Forwarded-For = %q", host, got)
		}
	}

	for _, method := range []string{http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodOptions} {
		req, _ := http.NewRequest(method, site.URL+"/x", nil)
		req.Host = siteHost()
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusTeapot {
			t.Errorf("%s answered %d, not the app's", method, response.StatusCode)
		}
	}
}

func TestTheAppGetsTheVisitorFirstBehindAProxy(t *testing.T) {
	behindCDN, err := clientaddr.WithProxies("173.245.48.0/20")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name      string
		peer      string
		forwarded string
		want      string
	}{
		{"through the proxy and Traefik", "10.42.0.9:4000", "198.51.100.1, 173.245.48.5", "198.51.100.1, 173.245.48.5, 10.42.0.9"},
		{"what the visitor sent the proxy is left out", "10.42.0.9:4000", "192.0.2.66,198.51.100.1,173.245.48.5", "198.51.100.1, 173.245.48.5, 10.42.0.9"},
		{"straight to Traefik", "10.42.0.9:4000", "203.0.113.7", "203.0.113.7, 10.42.0.9"},
		{"a peer that is not Traefik is the client", "203.0.113.7:4000", "198.51.100.1", "203.0.113.7"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := httptest.NewRequest(http.MethodGet, "http://"+siteHost()+"/", nil)
			in.RemoteAddr = c.peer
			in.Header.Set("X-Forwarded-For", c.forwarded)
			out := http.Header{}
			setForwarded(out, in, behindCDN)
			if got := out.Get("X-Forwarded-For"); got != c.want {
				t.Fatalf("X-Forwarded-For = %q, want %q", got, c.want)
			}
		})
	}
}

func TestAStreamedAnswerIsNotBuffered(t *testing.T) {
	app, release := testApp(t)
	site := appSite(t, strings.TrimPrefix(app.URL, "http://"))

	req, _ := http.NewRequest(http.MethodGet, site.URL+"/stream", nil)
	req.Host = siteHost()
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer response.Body.Close()
	reader := bufio.NewReader(response.Body)
	first := make(chan string, 1)
	go func() {
		line, _ := reader.ReadString('\n')
		first <- line
	}()
	select {
	case line := <-first:
		if line != "first\n" {
			t.Fatalf("first line = %q", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the first part did not arrive before the app finished")
	}
	close(release)
	if rest, _ := io.ReadAll(reader); string(rest) != "second\n" {
		t.Fatalf("rest = %q", rest)
	}
}

func TestAWebSocketUpgradeGoesThrough(t *testing.T) {
	app, _ := testApp(t)
	site := appSite(t, strings.TrimPrefix(app.URL, "http://"))

	conn, err := net.Dial("tcp", strings.TrimPrefix(site.URL, "http://"))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprintf(conn, "GET /socket HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n", siteHost())
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatalf("read the upgrade: %v", err)
	}
	if response.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("upgrade answered %d", response.StatusCode)
	}
	fmt.Fprint(conn, "hello\n")
	line, err := reader.ReadString('\n')
	if err != nil || line != "echo hello\n" {
		t.Fatalf("over the upgraded connection = %q, %v", line, err)
	}
}

func TestAnAppThatDoesNotAnswerIsA502(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	address := listener.Addr().String()
	listener.Close()
	site := appSite(t, address)

	req, _ := http.NewRequest(http.MethodGet, site.URL+"/", nil)
	req.Host = siteHost()
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusBadGateway || !strings.Contains(string(body), "not answering") {
		t.Fatalf("a missing app answered %d: %s", response.StatusCode, body)
	}
	if response.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("the 502 can be cached: %v", response.Header)
	}
}

func TestASiteOfFilesStillRefusesAPost(t *testing.T) {
	handler := newTestSitesHandler(newFakeSiteStore(testSiteRef, 1, map[string]string{"index.html": "x"}))
	req := siteRequest(testSiteRef, "/", "")
	req.Method = http.MethodPost
	if rec := siteAnswers(t, handler, req); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("a POST to files answered %d", rec.Code)
	}
}

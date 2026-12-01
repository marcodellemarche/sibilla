package main

import (
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"strings"
	"time"

	"sibilla/internal/clientaddr"
)

// A site whose live deploy is an image is its app's: every request goes to the
// app's Service as it came, any method, the body streamed both ways, a
// WebSocket upgrade included.

type appTargetKey struct{}

// withAppTarget marks a request for the app of ref.
func withAppTarget(r *http.Request, ref string) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), appTargetKey{}, ref))
}

// newAppProxy builds the proxy; address answers the host and port of a
// project's app, and trusted are the hops whose X-Forwarded-For is passed on.
func newAppProxy(address func(ref string) string, trusted clientaddr.Trusted, logger *log.Logger) *httputil.ReverseProxy {
	transport := &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		MaxIdleConns:        100,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     90 * time.Second,
	}
	return &httputil.ReverseProxy{
		Rewrite: func(proxied *httputil.ProxyRequest) {
			ref, _ := proxied.In.Context().Value(appTargetKey{}).(string)
			proxied.Out.URL.Scheme = "http"
			proxied.Out.URL.Host = address(ref)
			proxied.Out.Host = proxied.In.Host
			setForwarded(proxied.Out.Header, proxied.In, trusted)
		},
		// Every write reaches the client at once: a streamed page or an event
		// stream is not held back to fill a buffer.
		FlushInterval: -1,
		Transport:     transport,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			ref, _ := r.Context().Value(appTargetKey{}).(string)
			logger.Printf("proxy %s %s to the app of %s: %v", r.Method, r.URL.Path, ref, err)
			appUnreachable(w, r)
		},
	}
}

// setForwarded writes the X-Forwarded headers the app reads. Traefik sets them
// on every request it hands over, so its values are the client's; a request
// that did not come through it gets this hop's own. X-Forwarded-For starts at
// the client, so an app that reads its first address gets the visitor even when
// a proxy in front kept what the visitor sent it.
func setForwarded(out http.Header, in *http.Request, trusted clientaddr.Trusted) {
	var hops []string
	for _, hop := range trusted.Chain(in) {
		if hop.IsValid() {
			hops = append(hops, hop.String())
		}
	}
	if len(hops) == 0 {
		out.Del("X-Forwarded-For")
	} else {
		out.Set("X-Forwarded-For", strings.Join(hops, ", "))
	}
	host := in.Header.Get("X-Forwarded-Host")
	if host == "" {
		host = in.Host
	}
	out.Set("X-Forwarded-Host", host)
	proto := in.Header.Get("X-Forwarded-Proto")
	if proto != "http" && proto != "https" {
		proto = "http"
	}
	out.Set("X-Forwarded-Proto", proto)
}

// appUnreachable is the page a visitor gets while the app does not answer.
func appUnreachable(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusBadGateway)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = io.WriteString(w, "<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\">"+
		"<title>Bad gateway</title></head><body><h1>Bad gateway</h1><p>The app is not answering right now.</p></body></html>\n")
}

// The app the apps end-to-end test deploys. It answers what it was asked, so
// the test can see what the proxy handed it, and it tries the connections the
// fence must allow or refuse.
package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

type echo struct {
	Method  string            `json:"method"`
	Host    string            `json:"host"`
	Path    string            `json:"path"`
	Body    string            `json:"body"`
	Headers map[string]string `json:"headers"`
	Cookies map[string]string `json:"cookies"`
}

type attempt struct {
	OK     bool   `json:"ok"`
	Status int    `json:"status"`
	Error  string `json:"error"`
}

func main() {
	if os.Getenv("APP_MODE") == "crash" {
		fmt.Println("e2e app: crashing on purpose")
		os.Exit(1)
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "3000"
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/echo", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		answer := echo{Method: r.Method, Host: r.Host, Path: r.URL.RequestURI(), Body: string(body),
			Headers: map[string]string{}, Cookies: map[string]string{}}
		for name := range r.Header {
			answer.Headers[strings.ToLower(name)] = r.Header.Get(name)
		}
		for _, cookie := range r.Cookies() {
			answer.Cookies[cookie.Name] = cookie.Value
		}
		writeJSON(w, answer)
	})
	mux.HandleFunc("/cookie", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "__prerender_bypass", Value: "e2e", Path: "/", HttpOnly: true})
		writeJSON(w, map[string]bool{"set": true})
	})
	mux.HandleFunc("/by-host", func(w http.ResponseWriter, r *http.Request) {
		label, _, _ := strings.Cut(r.Host, ".")
		http.Redirect(w, r, "/landed-"+label, http.StatusTemporaryRedirect)
	})
	mux.HandleFunc("/env", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]string{"value": os.Getenv(r.URL.Query().Get("name"))})
	})
	mux.HandleFunc("/stream", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		for i := range 3 {
			fmt.Fprintf(w, "part %d\n", i)
			w.(http.Flusher).Flush()
			time.Sleep(300 * time.Millisecond)
		}
	})
	// /fetch?url=...&host=... asks url, with host as the Host and the TLS name
	// when given: the test points it at an address and names the project's host.
	mux.HandleFunc("/fetch", func(w http.ResponseWriter, r *http.Request) {
		host := r.URL.Query().Get("host")
		client := &http.Client{
			Timeout: 4 * time.Second,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: host},
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
		request, err := http.NewRequestWithContext(r.Context(), http.MethodGet, r.URL.Query().Get("url"), nil)
		if err != nil {
			writeJSON(w, attempt{Error: err.Error()})
			return
		}
		if host != "" {
			request.Host = host
		}
		response, err := client.Do(request)
		if err != nil {
			writeJSON(w, attempt{Error: err.Error()})
			return
		}
		response.Body.Close()
		writeJSON(w, attempt{OK: true, Status: response.StatusCode})
	})
	mux.HandleFunc("/dial", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", r.URL.Query().Get("address"))
		if err != nil {
			writeJSON(w, attempt{Error: err.Error()})
			return
		}
		conn.Close()
		writeJSON(w, attempt{OK: true})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, "<!doctype html><h1>e2e app on %s</h1>\n", r.Host)
	})

	fmt.Printf("e2e app: listening on 0.0.0.0:%s\n", port)
	server := &http.Server{Addr: "0.0.0.0:" + port, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	if err := server.ListenAndServe(); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

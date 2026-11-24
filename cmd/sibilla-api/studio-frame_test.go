package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"sibilla/internal/store"
)

// studioFrameAPI builds the routes with a public URL that carries a port, so
// the console origin in frame-ancestors is the one a browser sees.
func studioFrameAPI(t *testing.T) (*api, http.Handler, *store.Store, *fakeEngine) {
	t.Helper()
	a, handler, s, fake := studioAPI(t)
	a.publicURL = publicURL{Scheme: "http", Domain: testProjectDomain, Port: 18000}
	return a, handler, s, fake
}

// frameUpstream is a fake project Envoy that answers whatever a test tells it.
type frameUpstream struct {
	handler func(w http.ResponseWriter, r *http.Request)
	// seen is the request upstream last received.
	seen *http.Request
	body []byte
}

// newFrameUpstream starts a fake Envoy and points the engine at it.
func newFrameUpstream(t *testing.T, fake *fakeEngine, answer func(w http.ResponseWriter, r *http.Request)) *frameUpstream {
	t.Helper()
	seen := &frameUpstream{handler: answer}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		seen.seen = r.Clone(context.Background())
		seen.body = body
		seen.handler(w, r)
	}))
	t.Cleanup(server.Close)
	fake.setEnvoyURL(server.URL)
	return seen
}

// studioPage is an HTML page with the headers the pinned Studio sends.
func studioPage(body string) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none';")
		_, _ = w.Write([]byte(body))
	}
}

// framedPage asks for a page the way a browser loading it into a frame does.
func framedPage(t *testing.T, handler http.Handler, ref, path, cookie string) *httptest.ResponseRecorder {
	t.Helper()
	req := studioRequest(http.MethodGet, ref, path, "", cookie)
	req.Header.Set(frameDestHeader, "iframe")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

// tabPage asks for a page the way a browser opening it in a tab does.
func tabPage(t *testing.T, handler http.Handler, ref, path, cookie string) *httptest.ResponseRecorder {
	t.Helper()
	req := studioRequest(http.MethodGet, ref, path, "", cookie)
	req.Header.Set(frameDestHeader, "document")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

// ticketFor asks for a ticket that lands on a page.
func ticketFor(t *testing.T, handler http.Handler, ref, token, path string) studioTicketResponse {
	t.Helper()
	rec := do(t, handler, http.MethodPost, "/platform/projects/"+ref+"/studio-ticket", token, `{"path": "`+path+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("the ticket route answered %d for %q: %s", rec.Code, path, rec.Body.String())
	}
	return decodeJSON[studioTicketResponse](t, rec)
}

// sessionFor opens a Studio session that lands on a page and answers its cookie.
func sessionFor(t *testing.T, handler http.Handler, ref, token, path string) string {
	t.Helper()
	answer := ticketFor(t, handler, ref, token, path)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, studioRequest(http.MethodGet, ref, studioEnterPath, answer.Ticket, ""))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("the enter answered %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Location"); got != path {
		t.Fatalf("the enter redirected to %q, want %q", got, path)
	}
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == studioCookie && cookie.Value != "" {
			return cookie.Value
		}
	}
	t.Fatalf("the enter set no %s cookie", studioCookie)
	return ""
}

// TestStudioFramePath covers the page a ticket asks for, one refusal at a time.
func TestStudioFramePath(t *testing.T) {
	_, handler, s, _ := studioFrameAPI(t)
	ref, _, token := studioProject(t, s, "studio-path@example.com", "studio-path")

	t.Run("a ticket with no body lands on the root", func(t *testing.T) {
		rec := do(t, handler, http.MethodPost, "/platform/projects/"+ref+"/studio-ticket", token, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("the ticket route answered %d: %s", rec.Code, rec.Body.String())
		}
		answer := decodeJSON[studioTicketResponse](t, rec)
		entered := httptest.NewRecorder()
		handler.ServeHTTP(entered, studioRequest(http.MethodGet, ref, studioEnterPath, answer.Ticket, ""))
		if got := entered.Header().Get("Location"); got != "/" {
			t.Fatalf("the enter redirected to %q, want /", got)
		}
	})

	t.Run("a ticket with no path lands on the root", func(t *testing.T) {
		for _, body := range []string{"{}", `{"path": ""}`, `{"path": null}`} {
			rec := do(t, handler, http.MethodPost, "/platform/projects/"+ref+"/studio-ticket", token, body)
			if rec.Code != http.StatusOK {
				t.Fatalf("the ticket route answered %d for %q: %s", rec.Code, body, rec.Body.String())
			}
			answer := decodeJSON[studioTicketResponse](t, rec)
			entered := httptest.NewRecorder()
			handler.ServeHTTP(entered, studioRequest(http.MethodGet, ref, studioEnterPath, answer.Ticket, ""))
			if got := entered.Header().Get("Location"); got != "/" {
				t.Fatalf("the enter for %q redirected to %q, want /", body, got)
			}
		}
	})

	t.Run("every page the console asks for is kept", func(t *testing.T) {
		for _, path := range []string{
			"/project/default",
			"/project/default/",
			"/project/default/editor",
			"/project/default/sql/new",
			"/project/default/database/policies",
			"/project/default/auth/users",
			"/project/default/storage/files",
			"/project/default/functions",
			"/project/default/realtime/inspector",
		} {
			answer := ticketFor(t, handler, ref, token, path)
			entered := httptest.NewRecorder()
			handler.ServeHTTP(entered, studioRequest(http.MethodGet, ref, studioEnterPath, answer.Ticket, ""))
			if got := entered.Header().Get("Location"); got != path {
				t.Fatalf("the enter for %q redirected to %q", path, got)
			}
		}
	})

	t.Run("a path outside a project's Studio is refused", func(t *testing.T) {
		for _, path := range []string{
			"/",
			"/project",
			"/project/defaults",
			"/project/defaults/editor",
			"/project/defaulteditor",
			"/other/default/editor",
			"//evil.example/project/default/editor",
			"https://evil.example/project/default/editor",
			"/project/default/editor?x=1",
			"/project/default/editor#top",
			"/project/default/%2e%2e/editor",
			"/project/default/editor%00",
			"/project/default/../admin",
			"/project/default//editor",
			"/project/default/editor/",
			"/project/default/edit or",
			"/project/default/editor\n",
			"/project/default/" + strings.Repeat("a", studioPathMax),
			"/project/default/édition",
		} {
			rec := do(t, handler, http.MethodPost, "/platform/projects/"+ref+"/studio-ticket", token, `{"path": `+strconv.Quote(path)+`}`)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("the ticket route answered %d for %q, want 400: %s", rec.Code, path, rec.Body.String())
			}
		}
	})

	t.Run("a path of exactly the longest length is accepted", func(t *testing.T) {
		path := "/project/default/" + strings.Repeat("a", studioPathMax-len("/project/default/"))
		if len(path) != studioPathMax {
			t.Fatalf("the path is %d bytes", len(path))
		}
		ticketFor(t, handler, ref, token, path)
	})

	t.Run("a body that is not JSON is refused", func(t *testing.T) {
		for _, body := range []string{"not json", `{"path": 3}`, `{"path": ["/project/default"]}`, strings.Repeat(" ", 1<<17)} {
			rec := do(t, handler, http.MethodPost, "/platform/projects/"+ref+"/studio-ticket", token, body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("the ticket route answered %d for %q, want 400", rec.Code, body[:min(len(body), 40)])
			}
		}
	})

	t.Run("a path in the query of the ticket route changes nothing", func(t *testing.T) {
		rec := do(t, handler, http.MethodPost,
			"/platform/projects/"+ref+"/studio-ticket?path=/project/default/storage/files", token, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("the ticket route answered %d: %s", rec.Code, rec.Body.String())
		}
		answer := decodeJSON[studioTicketResponse](t, rec)
		entered := httptest.NewRecorder()
		handler.ServeHTTP(entered, studioRequest(http.MethodGet, ref, studioEnterPath, answer.Ticket, ""))
		if got := entered.Header().Get("Location"); got != "/" {
			t.Fatalf("the enter redirected to %q, want the root", got)
		}
	})

	t.Run("a path in the query of the enter changes nothing", func(t *testing.T) {
		answer := ticketFor(t, handler, ref, token, "/project/default/editor")
		entered := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet,
			"http://"+ref+".studio."+testProjectDomain+studioEnterPath+"?ticket="+url.QueryEscape(answer.Ticket)+
				"&path=/project/default/storage/files", nil)
		handler.ServeHTTP(entered, req)
		if entered.Code != http.StatusSeeOther {
			t.Fatalf("the enter answered %d: %s", entered.Code, entered.Body.String())
		}
		if got := entered.Header().Get("Location"); got != "/project/default/editor" {
			t.Fatalf("the enter redirected to %q, want the ticket's own page", got)
		}
	})
}

// TestStudioFrameAncestors covers who may frame a Studio host.
func TestStudioFrameAncestors(t *testing.T) {
	a, handler, s, fake := studioFrameAPI(t)
	ref, _, token := studioProject(t, s, "studio-ancestors@example.com", "studio-ancestors")
	want := "frame-ancestors http://console." + testProjectDomain + ":18000"

	if got := a.consoleOrigin(); got != "http://console."+testProjectDomain+":18000" {
		t.Fatalf("consoleOrigin = %q", got)
	}

	t.Run("a policy with frame-ancestors has it replaced", func(t *testing.T) {
		newFrameUpstream(t, fake, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; img-src 'self' data:")
			_, _ = w.Write([]byte("<html><head></head><body>x</body></html>"))
		})
		cookie := sessionFor(t, handler, ref, token, "/project/default")
		rec := tabPage(t, handler, ref, "/project/default", cookie)
		if got := rec.Header().Get("X-Frame-Options"); got != "" {
			t.Fatalf("X-Frame-Options is %q", got)
		}
		policy := rec.Header().Get("Content-Security-Policy")
		if got := frameAncestorsOf(t, policy); got != want {
			t.Fatalf("the policy's frame-ancestors is %q, want %q: %q", got, want, policy)
		}
		if !strings.Contains(policy, "default-src 'self'") || !strings.Contains(policy, "img-src 'self' data:") {
			t.Fatalf("the rest of the policy was lost: %q", policy)
		}
	})

	t.Run("a policy without frame-ancestors gets one", func(t *testing.T) {
		newFrameUpstream(t, fake, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Content-Security-Policy", "default-src 'self'")
			_, _ = w.Write([]byte("<html><head></head><body>x</body></html>"))
		})
		cookie := sessionFor(t, handler, ref, token, "/project/default")
		policy := tabPage(t, handler, ref, "/project/default", cookie).Header().Get("Content-Security-Policy")
		if policy != "default-src 'self'; "+want {
			t.Fatalf("the policy is %q", policy)
		}
	})

	t.Run("an answer with no policy gets one with the directive only", func(t *testing.T) {
		newFrameUpstream(t, fake, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		})
		cookie := sessionFor(t, handler, ref, token, "/project/default")
		rec := tabPage(t, handler, ref, "/api/platform/profile", cookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("the answer is %d", rec.Code)
		}
		if got := rec.Header().Get("Content-Security-Policy"); got != want {
			t.Fatalf("the policy is %q, want %q", got, want)
		}
	})

	t.Run("every one of two policies is changed", func(t *testing.T) {
		newFrameUpstream(t, fake, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Add("Content-Security-Policy", "frame-ancestors 'none'")
			w.Header().Add("Content-Security-Policy", "default-src 'self'")
			_, _ = w.Write([]byte("<html><head></head><body>x</body></html>"))
		})
		cookie := sessionFor(t, handler, ref, token, "/project/default")
		rec := tabPage(t, handler, ref, "/project/default", cookie)
		policies := rec.Header().Values("Content-Security-Policy")
		if len(policies) != 2 {
			t.Fatalf("the answer carries %d policies: %v", len(policies), policies)
		}
		for _, policy := range policies {
			if got := frameAncestorsOf(t, policy); got != want {
				t.Fatalf("a policy's frame-ancestors is %q, want %q: %q", got, want, policy)
			}
		}
	})

	t.Run("every HTML answer says it varies by the frame header", func(t *testing.T) {
		newFrameUpstream(t, fake, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Vary", "Accept-Encoding")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("<html><head></head><body>no</body></html>"))
		})
		cookie := sessionFor(t, handler, ref, token, "/project/default")
		for _, answer := range []*httptest.ResponseRecorder{
			tabPage(t, handler, ref, "/project/default", cookie),
			framedPage(t, handler, ref, "/project/default", cookie),
		} {
			vary := answer.Header().Get("Vary")
			if !strings.Contains(vary, "Accept-Encoding") || !strings.Contains(vary, frameDestHeader) {
				t.Fatalf("Vary is %q, want the upstream's token and %s", vary, frameDestHeader)
			}
		}
	})

	t.Run("an answer that is not HTML says nothing about the frame header", func(t *testing.T) {
		newFrameUpstream(t, fake, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = w.Write([]byte("console.log(1)"))
		})
		cookie := sessionFor(t, handler, ref, token, "/project/default")
		if got := framedPage(t, handler, ref, "/static/app.js", cookie).Header().Get("Vary"); strings.Contains(got, frameDestHeader) {
			t.Fatalf("a script's answer carries Vary %q", got)
		}
	})

	t.Run("the API's own answers on the host may be framed too", func(t *testing.T) {
		newFrameUpstream(t, fake, studioPage("<html><head></head><body>x</body></html>"))
		rec := page(t, handler, ref, "/project/default", "")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("the refusal is %d", rec.Code)
		}
		if got := rec.Header().Get("X-Frame-Options"); got != "" {
			t.Fatalf("the refusal carries X-Frame-Options %q", got)
		}
		if got := frameAncestorsOf(t, rec.Header().Get("Content-Security-Policy")); got != want {
			t.Fatalf("the refusal's frame-ancestors is %q, want %q", got, want)
		}
	})

	t.Run("a host that is not a Studio host is untouched", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "http://api."+testProjectDomain+"/healthz", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if got := rec.Header().Get("Content-Security-Policy"); got != "" {
			t.Fatalf("the platform routes carry a policy: %q", got)
		}
	})
}

// frameAncestorsOf reads the one frame-ancestors directive of a policy. The
// console has to be the only origin there, so a policy that also names another
// host of the domain is a different answer.
func frameAncestorsOf(t *testing.T, policy string) string {
	t.Helper()
	found := 0
	directive := ""
	for _, part := range strings.Split(policy, ";") {
		trimmed := strings.TrimSpace(part)
		if !strings.EqualFold(directiveName(trimmed), "frame-ancestors") {
			continue
		}
		found++
		directive = trimmed
	}
	if found != 1 {
		t.Fatalf("the policy has %d frame-ancestors directives: %q", found, policy)
	}
	return directive
}

// TestStudioFramePage covers the stylesheet and the script in a page.
func TestStudioFramePage(t *testing.T) {
	_, handler, s, fake := studioFrameAPI(t)
	ref, _, token := studioProject(t, s, "studio-look@example.com", "studio-look")

	document := "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>Studio</title></head>" +
		"<body>" + strings.Repeat("body ", 20000) + "</body></html>"

	t.Run("a page in a frame gets the two tags right after head", func(t *testing.T) {
		newFrameUpstream(t, fake, studioPage(document))
		cookie := sessionFor(t, handler, ref, token, "/project/default/editor")
		rec := framedPage(t, handler, ref, "/project/default/editor", cookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("the page answered %d", rec.Code)
		}
		body := rec.Body.String()
		want := "<head>" + studioFrameTags()
		if !strings.Contains(body, want) {
			t.Fatalf("the page does not carry %q:\n%s", want, body[:min(len(body), 400)])
		}
		if strings.Contains(body, "Content-Length") {
			t.Fatalf("the body carries its own Content-Length")
		}
		if got := rec.Header().Get("Content-Length"); got != "" {
			t.Fatalf("the answer carries Content-Length %q for an edited page", got)
		}
		if got := rec.Header().Get("ETag"); got != "" {
			t.Fatalf("the answer carries ETag %q for an edited page", got)
		}
		if !strings.HasSuffix(body, "</body></html>") {
			t.Fatalf("the page was cut short: %q", body[max(0, len(body)-40):])
		}
		if got := rec.Header().Get("Vary"); !strings.Contains(got, frameDestHeader) {
			t.Fatalf("Vary is %q, want it to name %s", got, frameDestHeader)
		}
	})

	t.Run("a head tag with attributes is found", func(t *testing.T) {
		newFrameUpstream(t, fake, studioPage("<html><head data-next-head=\"\" class=\"x\"><title>t</title></head><body>y</body></html>"))
		cookie := sessionFor(t, handler, ref, token, "/project/default")
		body := framedPage(t, handler, ref, "/project/default", cookie).Body.String()
		want := "<head data-next-head=\"\" class=\"x\">" + studioFrameTags()
		if !strings.Contains(body, want) {
			t.Fatalf("the page does not carry %q:\n%s", want, body)
		}
	})

	t.Run("a header tag is not a head tag", func(t *testing.T) {
		newFrameUpstream(t, fake, studioPage("<html><header class=\"h-11\">x</header><head><title>t</title></head><body>y</body></html>"))
		cookie := sessionFor(t, handler, ref, token, "/project/default")
		body := framedPage(t, handler, ref, "/project/default", cookie).Body.String()
		if strings.Contains(body, "<header class=\"h-11\">"+studioFrameTags()) {
			t.Fatalf("the tags went into the <header>:\n%s", body)
		}
		if !strings.Contains(body, "<head>"+studioFrameTags()) {
			t.Fatalf("the tags are not after the <head>:\n%s", body)
		}
	})

	t.Run("a head split across two chunks is found", func(t *testing.T) {
		// The upstream writes "<head" and then ">": the proxy has to wait for
		// the rest of the tag instead of giving up on the first read.
		newFrameUpstream(t, fake, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			flusher, _ := w.(http.Flusher)
			_, _ = w.Write([]byte("<html><he"))
			if flusher != nil {
				flusher.Flush()
			}
			_, _ = w.Write([]byte("ad><title>t</title></head><body>y</body></html>"))
		})
		cookie := sessionFor(t, handler, ref, token, "/project/default")
		body := framedPage(t, handler, ref, "/project/default", cookie).Body.String()
		if !strings.Contains(body, "<head>"+studioFrameTags()) {
			t.Fatalf("the tags are not after the <head>:\n%s", body)
		}
	})

	t.Run("a page with no head passes through unchanged", func(t *testing.T) {
		newFrameUpstream(t, fake, studioPage("<html><body>no head here</body></html>"))
		cookie := sessionFor(t, handler, ref, token, "/project/default")
		rec := framedPage(t, handler, ref, "/project/default", cookie)
		if got := rec.Body.String(); got != "<html><body>no head here</body></html>" {
			t.Fatalf("the page came back as %q", got)
		}
	})

	t.Run("a head beyond the first 64 KiB passes through unchanged", func(t *testing.T) {
		filler := strings.Repeat("x", studioFrameHeadLimit+100)
		newFrameUpstream(t, fake, studioPage("<html><body>"+filler+"<head></head></body></html>"))
		cookie := sessionFor(t, handler, ref, token, "/project/default")
		rec := framedPage(t, handler, ref, "/project/default", cookie)
		if strings.Contains(rec.Body.String(), studioFrameTags()) {
			t.Fatalf("the tags went into a page whose head is past the limit")
		}
		if rec.Body.Len() < studioFrameHeadLimit {
			t.Fatalf("the page came back at %d bytes", rec.Body.Len())
		}
	})

	t.Run("a compressed answer is edited and comes back plain", func(t *testing.T) {
		newFrameUpstream(t, fake, func(w http.ResponseWriter, r *http.Request) {
			if got := r.Header.Get("Accept-Encoding"); got != "identity" {
				t.Errorf("upstream was asked for %q, want identity", got)
			}
			var compressed bytes.Buffer
			writer := gzip.NewWriter(&compressed)
			_, _ = writer.Write([]byte("<html><head></head><body>compressed</body></html>"))
			_ = writer.Close()
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Set("Content-Length", strconv.Itoa(compressed.Len()))
			w.Header().Set("ETag", `"abc"`)
			_, _ = w.Write(compressed.Bytes())
		})
		cookie := sessionFor(t, handler, ref, token, "/project/default")
		rec := framedPage(t, handler, ref, "/project/default", cookie)
		if got := rec.Header().Get("Content-Encoding"); got != "" {
			t.Fatalf("the answer still says Content-Encoding %q over a plain body", got)
		}
		if !strings.Contains(rec.Body.String(), "<head>"+studioFrameTags()) {
			t.Fatalf("the compressed page was not edited: %q", rec.Body.String())
		}
	})

	t.Run("a page with a status other than 200 is left alone", func(t *testing.T) {
		newFrameUpstream(t, fake, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("<html><head></head><body>not found</body></html>"))
		})
		cookie := sessionFor(t, handler, ref, token, "/project/default")
		body := framedPage(t, handler, ref, "/project/default", cookie).Body.String()
		if strings.Contains(body, studioFrameTags()) {
			t.Fatalf("a 404 page was restyled")
		}
	})

	t.Run("a 304 is left alone", func(t *testing.T) {
		newFrameUpstream(t, fake, func(w http.ResponseWriter, r *http.Request) {
			if got := r.Header.Get("If-None-Match"); got != "" {
				t.Errorf("upstream was sent If-None-Match %q", got)
			}
			w.Header().Set("ETag", `"abc"`)
			w.WriteHeader(http.StatusNotModified)
		})
		cookie := sessionFor(t, handler, ref, token, "/project/default")
		req := studioRequest(http.MethodGet, ref, "/project/default", "", cookie)
		req.Header.Set(frameDestHeader, "iframe")
		req.Header.Set("If-None-Match", `"abc"`)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotModified {
			t.Fatalf("the answer is %d, want 304", rec.Code)
		}
		if rec.Body.Len() != 0 {
			t.Fatalf("the 304 carries a body of %d bytes", rec.Body.Len())
		}
	})

	t.Run("a redirect is left alone", func(t *testing.T) {
		newFrameUpstream(t, fake, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "/project/default/editor")
			w.WriteHeader(http.StatusFound)
		})
		cookie := sessionFor(t, handler, ref, token, "/project/default")
		rec := framedPage(t, handler, ref, "/project/default", cookie)
		if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/project/default/editor" {
			t.Fatalf("the redirect came back as %d to %q", rec.Code, rec.Header().Get("Location"))
		}
	})

	t.Run("a document request is untouched byte for byte", func(t *testing.T) {
		upstream := newFrameUpstream(t, fake, func(w http.ResponseWriter, r *http.Request) {
			if got := r.Header.Get("Accept-Encoding"); got == "identity" {
				t.Errorf("a tab request was asked for an uncompressed body")
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Content-Security-Policy", "frame-ancestors 'none';")
			w.Header().Set("ETag", `"kept"`)
			w.Header().Set("Content-Length", strconv.Itoa(len(document)))
			_, _ = w.Write([]byte(document))
		})
		_ = upstream
		cookie := sessionFor(t, handler, ref, token, "/project/default")
		rec := tabPage(t, handler, ref, "/project/default", cookie)
		if got := rec.Body.String(); got != document {
			t.Fatalf("the tab got a body of %d bytes, want the %d Studio sent", len(got), len(document))
		}
		if got := rec.Header().Get("ETag"); got != `"kept"` {
			t.Fatalf("the ETag is %q", got)
		}
		if strings.Contains(rec.Body.String(), studioFrameTags()) {
			t.Fatalf("a tab got the stylesheet")
		}
	})

	t.Run("a request with no Sec-Fetch-Dest is untouched too", func(t *testing.T) {
		newFrameUpstream(t, fake, studioPage(document))
		cookie := sessionFor(t, handler, ref, token, "/project/default")
		rec := page(t, handler, ref, "/project/default", cookie)
		if strings.Contains(rec.Body.String(), studioFrameTags()) {
			t.Fatalf("a request without the header got the stylesheet")
		}
		if got := rec.Body.String(); got != document {
			t.Fatalf("the body changed")
		}
	})

	t.Run("a streaming answer is left as it is", func(t *testing.T) {
		newFrameUpstream(t, fake, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: one\n\n"))
		})
		cookie := sessionFor(t, handler, ref, token, "/project/default")
		rec := framedPage(t, handler, ref, "/project/default", cookie)
		if got := rec.Body.String(); got != "data: one\n\n" {
			t.Fatalf("the stream came back as %q", got)
		}
	})

	t.Run("the stylesheet and the script are served with a hash in the name", func(t *testing.T) {
		for _, asset := range []studioFrameAsset{studioFrameCSS, studioFrameJS} {
			if !strings.HasPrefix(asset.path, studioFramePath+".") {
				t.Fatalf("the asset path is %q", asset.path)
			}
			rec := page(t, handler, ref, asset.path, "")
			if rec.Code != http.StatusOK {
				t.Fatalf("%s answered %d without a session", asset.path, rec.Code)
			}
			if got := rec.Header().Get("Content-Type"); got != asset.contentType {
				t.Fatalf("%s has Content-Type %q", asset.path, got)
			}
			if got := rec.Header().Get("Cache-Control"); !strings.Contains(got, "immutable") {
				t.Fatalf("%s has Cache-Control %q", asset.path, got)
			}
			if !bytes.Equal(rec.Body.Bytes(), asset.body) {
				t.Fatalf("%s is not the embedded file", asset.path)
			}
		}
	})
}

// TestStudioFrameCSSHoldsTheTokens keeps the stylesheet's colors equal to the
// dark values of docs/design/tokens.css: an upgrade of the image may move
// Studio's markup, but our own palette has one place.
func TestStudioFrameCSSHoldsTheTokens(t *testing.T) {
	tokens := designTokens(t)
	stylesheet := string(studioFrameCSS.body)
	for _, want := range []struct {
		declaration string
		token       string
	}{
		{"--primary: ", "primary"},
		{"--primary-solid: ", "primary"},
		{"--primary-solid-hover: ", "primary"},
		{"--primary-solid-foreground: ", "on-primary"},
	} {
		value, ok := tokens[want.token]
		if !ok {
			t.Fatalf("tokens.css has no dark --sib-%s", want.token)
		}
		if !strings.Contains(stylesheet, want.declaration+value) {
			t.Fatalf("frame.css has no %s%s, the dark --sib-%s", want.declaration, value, want.token)
		}
	}
	// Studio's own brand variables are HSL components, and they are the dark
	// surfaces of ours: bg, surface, raised and border, plus the blue.
	for _, want := range []struct {
		variable string
		token    string
	}{
		{"--brand-default: ", "primary"},
		{"--brand-200: ", "bg"},
		{"--brand-300: ", "surface"},
		{"--brand-400: ", "raised"},
		{"--brand-500: ", "border"},
		{"--brand-600: ", "primary"},
	} {
		value, ok := tokens[want.token]
		if !ok {
			t.Fatalf("tokens.css has no dark --sib-%s", want.token)
		}
		components, ok := hslOf(value)
		if !ok {
			t.Fatalf("cannot read %s as a color", value)
		}
		if !strings.Contains(stylesheet, want.variable+components) {
			t.Fatalf("frame.css has no %s%s, which is the dark --sib-%s (%s)",
				want.variable, components, want.token, value)
		}
	}
}

// designTokens reads the dark values of docs/design/tokens.css by name.
func designTokens(t *testing.T) map[string]string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("..", "..", "docs", "design", "tokens.css"))
	if err != nil {
		t.Fatalf("read tokens.css: %v", err)
	}
	// The dark block comes first: :root, before the light @media block.
	text := string(body)
	end := strings.Index(text, "@media")
	if end < 0 {
		t.Fatalf("tokens.css has no @media block")
	}
	tokens := make(map[string]string)
	for _, line := range strings.Split(text[:end], "\n") {
		name, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok || !strings.HasPrefix(name, "--sib-") {
			continue
		}
		value = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(value), ";"))
		if strings.HasPrefix(value, "#") {
			tokens[strings.TrimPrefix(name, "--sib-")] = value
		}
	}
	if len(tokens) == 0 {
		t.Fatalf("tokens.css holds no dark color")
	}
	return tokens
}

// hslOf writes a hex color the way Studio's own brand variables hold one:
// space-separated components, the hue and the two percentages rounded to one
// decimal, and no trailing zero.
func hslOf(hex string) (string, bool) {
	var r, g, b int
	if _, err := fmt.Sscanf(strings.TrimPrefix(hex, "#"), "%02x%02x%02x", &r, &g, &b); err != nil {
		return "", false
	}
	red, green, blue := float64(r)/255, float64(g)/255, float64(b)/255
	high, low := math.Max(red, math.Max(green, blue)), math.Min(red, math.Min(green, blue))
	lightness := (high + low) / 2
	delta := high - low
	var hue, saturation float64
	if delta != 0 {
		saturation = delta / (1 - math.Abs(2*lightness-1))
		switch high {
		case red:
			hue = 60 * math.Mod((green-blue)/delta, 6)
		case green:
			hue = 60 * ((blue-red)/delta + 2)
		default:
			hue = 60 * ((red-green)/delta + 4)
		}
	}
	if hue < 0 {
		hue += 360
	}
	return component(hue) + "deg " + component(saturation*100) + "% " + component(lightness*100) + "%", true
}

// component writes a number with at most one decimal and no trailing zero,
// which is how Studio's variables are written.
func component(value float64) string {
	text := strconv.FormatFloat(math.Round(value*10)/10, 'f', -1, 64)
	return text
}

func TestStudioFrameAssetsAreHashed(t *testing.T) {
	for _, asset := range []studioFrameAsset{studioFrameCSS, studioFrameJS} {
		if len(asset.body) == 0 {
			t.Fatalf("%s is empty", asset.path)
		}
		if !strings.Contains(asset.path, ".") || len(strings.TrimPrefix(asset.path, studioFramePath+".")) < 13 {
			t.Fatalf("%s carries no hash of its bytes", asset.path)
		}
	}
	if studioFrameCSS.path == studioFrameJS.path {
		t.Fatalf("the two files have one path")
	}
}

func TestStudioFrameLogsOneLineForAPageWithNoHead(t *testing.T) {
	var logged bytes.Buffer
	a, handler, s, fake := studioFrameAPI(t)
	a.logger = log.New(&logged, "", 0)
	ref, _, token := studioProject(t, s, "studio-log@example.com", "studio-log")

	newFrameUpstream(t, fake, studioPage("<html><body>no head</body></html>"))
	cookie := sessionFor(t, handler, ref, token, "/project/default")
	framedPage(t, handler, ref, "/project/default", cookie)
	lines := 0
	for _, line := range strings.Split(strings.TrimSpace(logged.String()), "\n") {
		if strings.Contains(line, "frame the Studio page") {
			lines++
		}
	}
	if lines != 1 {
		t.Fatalf("the log has %d lines about the page:\n%s", lines, logged.String())
	}
}

// TestStudioFrameUpgradePassesThrough keeps a WebSocket upgrade out of the
// page editor: the frame writer wraps the connection, so it has to hand the
// hijack to the reverse proxy unchanged.
func TestStudioFrameUpgradePassesThrough(t *testing.T) {
	_, handler, s, fake := studioFrameAPI(t)
	ref, _, token := studioProject(t, s, "studio-upgrade@example.com", "studio-upgrade")

	// The upstream answers 101 and then speaks on the connection, which is what
	// a WebSocket handshake does.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			t.Errorf("upstream saw no Upgrade header")
		}
		conn, buffer, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Errorf("upstream cannot hijack: %v", err)
			return
		}
		defer conn.Close()
		_, _ = buffer.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
		_ = buffer.Flush()
	}))
	t.Cleanup(upstream.Close)
	fake.setEnvoyURL(upstream.URL)

	cookie := sessionFor(t, handler, ref, token, "/project/default")
	proxy := httptest.NewServer(handler)
	t.Cleanup(proxy.Close)

	conn, err := net.Dial("tcp", strings.TrimPrefix(proxy.URL, "http://"))
	if err != nil {
		t.Fatalf("dial the proxy: %v", err)
	}
	defer conn.Close()
	request := "GET /project/default HTTP/1.1\r\nHost: " + ref + ".studio." + testProjectDomain +
		"\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-Fetch-Dest: iframe\r\nCookie: " + studioCookie + "=" + cookie + "\r\n\r\n"
	if _, err := conn.Write([]byte(request)); err != nil {
		t.Fatalf("write the handshake: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	answer, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatalf("read the answer: %v", err)
	}
	if !strings.Contains(answer, "101") {
		t.Fatalf("the handshake answered %q", strings.TrimSpace(answer))
	}
}

func TestStudioFrameHeadersSurviveAnInterimAnswer(t *testing.T) {
	const origin = "https://console.example.test"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		framed := &frameWriter{ResponseWriter: w, origin: origin}
		framed.WriteHeader(http.StatusEarlyHints)
		framed.Header().Set("X-Frame-Options", "DENY")
		framed.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	answer, err := http.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer answer.Body.Close()
	if got := answer.Header.Get("X-Frame-Options"); got != "" {
		t.Errorf("X-Frame-Options = %q after an interim answer, want none", got)
	}
	if got := answer.Header.Get("Content-Security-Policy"); got != "frame-ancestors "+origin {
		t.Errorf("Content-Security-Policy = %q after an interim answer", got)
	}
}

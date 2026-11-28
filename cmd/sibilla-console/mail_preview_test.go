package main

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestMailPreview(t *testing.T) {
	fake := newFakeAPI(t, "console@example.com", "a good password")
	handler, _, _ := consoleFor(t, fake)
	b := newBrowser(t, handler).signedIn("console@example.com", "a good password")
	template := `<h2 style="color: red">Hello person@example.com</h2><script>alert(1)</script>`
	post := func(fields url.Values, origin string) *http.Response {
		return b.call(http.MethodPost, "/_console/mail-preview", fields.Encode(), map[string]string{
			"Content-Type": "application/x-www-form-urlencoded",
			"Origin":       origin,
		}).Result()
	}

	t.Run("the template comes back as a sandboxed document that loads nothing", func(t *testing.T) {
		answer := post(url.Values{"csrf": {b.csrf}, "html": {template}}, testOrigin)
		if answer.StatusCode != http.StatusOK {
			t.Fatalf("POST = %d", answer.StatusCode)
		}
		policy := answer.Header.Get("Content-Security-Policy")
		for _, want := range []string{"sandbox;", "default-src 'none'", "style-src 'unsafe-inline'", "img-src data:", "form-action 'none'", "frame-ancestors 'self'"} {
			if !strings.Contains(policy, want) {
				t.Errorf("the policy %q has no %q", policy, want)
			}
		}
		if strings.Contains(policy, "script-src") {
			t.Errorf("the policy %q allows a script", policy)
		}
		if got := answer.Header.Get("X-Frame-Options"); got != "SAMEORIGIN" {
			t.Errorf("X-Frame-Options = %q, want SAMEORIGIN for the console's own frame", got)
		}
		if got := answer.Header.Get("Cache-Control"); got != "no-store" {
			t.Errorf("Cache-Control = %q", got)
		}
		body := new(strings.Builder)
		_, _ = io.Copy(body, answer.Body)
		if body.String() != template {
			t.Fatalf("the body is %q, want the template as it was posted", body.String())
		}
	})

	t.Run("a form of the console's page, which the browser sends with no origin, is answered", func(t *testing.T) {
		// What Chromium sends for the page's form under Referrer-Policy: no-referrer.
		rec := b.call(http.MethodPost, "/_console/mail-preview", url.Values{"csrf": {b.csrf}, "html": {template}}.Encode(), map[string]string{
			"Content-Type":   "application/x-www-form-urlencoded",
			"Origin":         "null",
			"Sec-Fetch-Site": "same-origin",
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("POST from the page's own form = %d: %s", rec.Code, rec.Body.String())
		}
		for _, site := range []string{"cross-site", "same-site", "none", ""} {
			rec := b.call(http.MethodPost, "/_console/mail-preview", url.Values{"csrf": {b.csrf}, "html": {template}}.Encode(), map[string]string{
				"Content-Type":   "application/x-www-form-urlencoded",
				"Origin":         "null",
				"Sec-Fetch-Site": site,
			})
			if rec.Code != http.StatusForbidden {
				t.Errorf("Origin null with Sec-Fetch-Site %q = %d, want 403", site, rec.Code)
			}
		}
	})

	t.Run("another origin, no forgery token or no session is refused", func(t *testing.T) {
		if answer := post(url.Values{"csrf": {b.csrf}, "html": {template}}, "https://elsewhere.example"); answer.StatusCode != http.StatusForbidden {
			t.Errorf("another origin = %d, want 403", answer.StatusCode)
		}
		if answer := post(url.Values{"html": {template}}, testOrigin); answer.StatusCode != http.StatusForbidden {
			t.Errorf("no forgery token = %d, want 403", answer.StatusCode)
		}
		anonymous := newBrowser(t, handler)
		rec := anonymous.call(http.MethodPost, "/_console/mail-preview", url.Values{"html": {template}}.Encode(), map[string]string{
			"Content-Type": "application/x-www-form-urlencoded",
			"Origin":       testOrigin,
		})
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("no session = %d, want 401", rec.Code)
		}
	})

	t.Run("a body that is not a form, or too large, is refused", func(t *testing.T) {
		rec := b.call(http.MethodPost, "/_console/mail-preview", `{"html":"x"}`, map[string]string{"Content-Type": "application/json", "Origin": testOrigin})
		if rec.Code != http.StatusBadRequest {
			t.Errorf("a JSON body = %d, want 400", rec.Code)
		}
		huge := post(url.Values{"csrf": {b.csrf}, "html": {strings.Repeat("a", maxMailPreview)}}, testOrigin)
		if huge.StatusCode != http.StatusBadRequest {
			t.Errorf("a body over the bound = %d, want 400", huge.StatusCode)
		}
	})
}

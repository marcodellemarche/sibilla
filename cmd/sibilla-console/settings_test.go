package main

import (
	"strings"
	"testing"
)

// The console's own settings: SIBILLA_CONSOLE_URL is the console's public URL,
// and the platform's address is what is left of it without the console label.

func TestConsoleURLSetting(t *testing.T) {
	refused := []struct {
		name  string
		value string
		names string
	}{
		{"empty", "", "missing: SIBILLA_CONSOLE_URL"},
		{"plain http", "http://console.sibilla.example.com", "http"},
		{"another host", "https://sibilla.example.com", "console.<domain>"},
		{"a path", "https://console.sibilla.example.com/projects", "path"},
		{"a query", "https://console.sibilla.example.com?a=b", "query"},
		{"credentials", "https://user:pw@console.sibilla.example.com", "credentials"},
		{"not a url", "console sibilla", "console.<domain>"},
		{"a bad port", "https://console.sibilla.example.com:0", "port"},
		{"no domain", "https://console.", "console.<domain>"},
		{"an underscore in the domain", "https://console.exa_mple..com", "exa_mple..com"},
		{"a doubled dot", "https://console.exa..mple.com", "exa..mple.com"},
		{"an ip address", "https://console.127.0.0.1", "IP address"},
	}
	for _, test := range refused {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("SIBILLA_CONSOLE_LISTEN_ADDR", "0.0.0.0:8080")
			t.Setenv("SIBILLA_CONSOLE_URL", test.value)
			t.Setenv("SIBILLA_API_URL", "http://sibilla-api.sibilla-system.svc")
			_, err := configFromEnv()
			if err == nil {
				t.Fatalf("%q was accepted", test.value)
			}
			if !strings.Contains(err.Error(), test.names) {
				t.Fatalf("%q is refused with %q, which does not mention %q", test.value, err.Error(), test.names)
			}
		})
	}

	t.Run("a good one is the platform's address", func(t *testing.T) {
		t.Setenv("SIBILLA_CONSOLE_LISTEN_ADDR", "0.0.0.0:8080")
		t.Setenv("SIBILLA_API_URL", "http://sibilla-api.sibilla-system.svc")
		for raw, want := range map[string]string{
			"https://console.sibilla.example.com":       "https://sibilla.example.com",
			"https://console.sibilla.localhost:18443":   "https://sibilla.localhost:18443",
			"https://console.sibilla.example.com/":      "https://sibilla.example.com",
			" https://console.sibilla.example.com ":     "https://sibilla.example.com",
			"https://CONSOLE.Sibilla.Example.COM:18443": "https://sibilla.example.com:18443",
		} {
			t.Setenv("SIBILLA_CONSOLE_URL", raw)
			c, err := configFromEnv()
			if err != nil {
				t.Fatalf("%q: configFromEnv: %v", raw, err)
			}
			address, err := parseConsoleURL(c.ConsoleURL)
			if err != nil {
				t.Fatalf("%q: parseConsoleURL: %v", raw, err)
			}
			if got := address.String(); got != want {
				t.Fatalf("%q is the platform %q, want %q", raw, got, want)
			}
			if c.APIURL != "http://sibilla-api.sibilla-system.svc" {
				t.Fatalf("the API setting is ignored: %q", c.APIURL)
			}
		}
	})

	t.Run("the proxies in front are trusted besides the pod network", func(t *testing.T) {
		t.Setenv("SIBILLA_CONSOLE_LISTEN_ADDR", "0.0.0.0:8080")
		t.Setenv("SIBILLA_CONSOLE_URL", "https://console.sibilla.example.com")
		t.Setenv("SIBILLA_API_URL", "http://sibilla-api.sibilla-system.svc")
		t.Setenv("SIBILLA_TRUSTED_PROXIES", "173.245.48.0/20,2400:cb00::/32")
		c, err := configFromEnv()
		if err != nil || len(c.TrustedProxies) != 3 {
			t.Fatalf("configFromEnv = %v, %v", c.TrustedProxies, err)
		}
		t.Setenv("SIBILLA_TRUSTED_PROXIES", "cloudflare")
		if _, err := configFromEnv(); err == nil || !strings.Contains(err.Error(), "SIBILLA_TRUSTED_PROXIES") {
			t.Fatalf("a list that is not ranges is accepted: %v", err)
		}
	})

	t.Run("the API address is required too", func(t *testing.T) {
		t.Setenv("SIBILLA_CONSOLE_LISTEN_ADDR", "0.0.0.0:8080")
		t.Setenv("SIBILLA_CONSOLE_URL", "https://console.sibilla.example.com")
		t.Setenv("SIBILLA_API_URL", "")
		if _, err := configFromEnv(); err == nil || !strings.Contains(err.Error(), "SIBILLA_API_URL") {
			t.Fatalf("a missing SIBILLA_API_URL is accepted: %v", err)
		}
	})
}

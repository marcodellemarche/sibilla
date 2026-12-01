package clientaddr

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func TestFrom(t *testing.T) {
	trusted := Trusted{PodNetwork}
	cases := []struct {
		name      string
		peer      string
		forwarded []string
		want      string
	}{
		{"a peer outside the cluster is the client", "203.0.113.7:4000", nil, "203.0.113.7"},
		{"a forged header from an untrusted peer is ignored", "203.0.113.7:4000", []string{"198.51.100.1"}, "203.0.113.7"},
		{"Traefik's header names the client", "10.42.0.9:4000", []string{"198.51.100.1"}, "198.51.100.1"},
		{"what a client prepends before Traefik's hop is ignored", "10.42.0.9:4000", []string{"192.0.2.66, 198.51.100.1"}, "198.51.100.1"},
		{"the console behind Traefik is skipped", "10.42.0.12:4000", []string{"198.51.100.1, 10.42.0.9"}, "198.51.100.1"},
		{"headers split over lines are read in order", "10.42.0.12:4000", []string{"198.51.100.1", "10.42.0.9"}, "198.51.100.1"},
		{"a trusted peer with no header is the client", "10.42.0.9:4000", nil, "10.42.0.9"},
		{"a chain of trusted hops ends at the first one", "10.42.0.12:4000", []string{"10.42.0.3, 10.42.0.9"}, "10.42.0.3"},
		{"garbage stops the walk at the last good hop", "10.42.0.12:4000", []string{"198.51.100.1, not-an-address, 10.42.0.9"}, "10.42.0.9"},
		{"an IPv4 address mapped in IPv6 is the IPv4 one", "[::ffff:10.42.0.9]:4000", []string{"::ffff:198.51.100.1"}, "198.51.100.1"},
		{"an IPv6 client", "[2001:db8::1]:4000", []string{"198.51.100.1"}, "2001:db8::1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/", nil)
			r.RemoteAddr = c.peer
			for _, value := range c.forwarded {
				r.Header.Add("X-Forwarded-For", value)
			}
			if got := trusted.From(r).String(); got != c.want {
				t.Fatalf("From = %s, want %s", got, c.want)
			}
		})
	}
}

// behindCDN trusts the pod network and two of Cloudflare's ranges, as an
// install with --trusted-proxies cloudflare does.
func behindCDN(t *testing.T) Trusted {
	t.Helper()
	trusted, err := WithProxies("173.245.48.0/20, 2400:cb00::/32")
	if err != nil {
		t.Fatal(err)
	}
	return trusted
}

func TestFromBehindAProxy(t *testing.T) {
	cases := []struct {
		name      string
		peer      string
		forwarded []string
		want      string
	}{
		{"the visitor before the proxy and Traefik", "10.42.0.9:4000", []string{"198.51.100.1, 173.245.48.5"}, "198.51.100.1"},
		{"what a visitor sends the proxy is ignored", "10.42.0.9:4000", []string{"192.0.2.66,198.51.100.1,173.245.48.5"}, "198.51.100.1"},
		{"the console behind the proxy and Traefik", "10.42.0.12:4000", []string{"198.51.100.1, 173.245.48.5, 10.42.0.9"}, "198.51.100.1"},
		{"an IPv6 proxy hop", "10.42.0.9:4000", []string{"2001:db8::7, 2400:cb00:2049::1"}, "2001:db8::7"},
		{"a visitor straight to Traefik is the address Traefik wrote", "10.42.0.9:4000", []string{"203.0.113.7"}, "203.0.113.7"},
	}
	trusted := behindCDN(t)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/", nil)
			r.RemoteAddr = c.peer
			for _, value := range c.forwarded {
				r.Header.Add("X-Forwarded-For", value)
			}
			if got := trusted.From(r).String(); got != c.want {
				t.Fatalf("From = %s, want %s", got, c.want)
			}
		})
	}
}

func TestChainStartsAtTheClient(t *testing.T) {
	cases := []struct {
		name      string
		peer      string
		forwarded string
		want      string
	}{
		{"through the proxy and Traefik", "10.42.0.9:4000", "192.0.2.66, 198.51.100.1, 173.245.48.5", "198.51.100.1, 173.245.48.5, 10.42.0.9"},
		{"straight to Traefik", "10.42.0.9:4000", "203.0.113.7", "203.0.113.7, 10.42.0.9"},
		{"an untrusted peer is the whole chain", "203.0.113.7:4000", "198.51.100.1", "203.0.113.7"},
	}
	trusted := behindCDN(t)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = c.peer
			r.Header.Set("X-Forwarded-For", c.forwarded)
			var got []string
			for _, addr := range trusted.Chain(r) {
				got = append(got, addr.String())
			}
			if strings.Join(got, ", ") != c.want {
				t.Fatalf("Chain = %v, want %s", got, c.want)
			}
		})
	}
}

func TestWithProxies(t *testing.T) {
	trusted, err := WithProxies("")
	if err != nil || len(trusted) != 1 || trusted[0] != PodNetwork {
		t.Fatalf("WithProxies(\"\") = %v, %v; want the pod network alone", trusted, err)
	}
	trusted, err = WithProxies("173.245.48.0/20,2400:cb00::/32")
	if err != nil || len(trusted) != 3 || trusted[2] != netip.MustParsePrefix("2400:cb00::/32") {
		t.Fatalf("WithProxies = %v, %v", trusted, err)
	}
	for _, bad := range []string{"cloudflare", "173.245.48.0", "173.245.48.0/33", "not a range/8"} {
		if _, err := WithProxies(bad); err == nil {
			t.Errorf("WithProxies(%q) took it", bad)
		}
	}
}

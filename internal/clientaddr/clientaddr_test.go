package clientaddr

import (
	"net/http"
	"net/http/httptest"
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

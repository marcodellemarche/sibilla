// Package clientaddr finds the address a request came from, through the hops
// inside the cluster: Traefik in front of the API and the console, and the
// console in front of the API's sign-in. A proxy the install names in front of
// Traefik, such as a CDN, is one more hop.
package clientaddr

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

// PodNetwork is the pod network k3s gives the cluster, which install.sh and the
// local environment keep at its default. Traefik and the console both live in
// it, and nothing outside the cluster has an address in it.
var PodNetwork = netip.MustParsePrefix("10.42.0.0/16")

// Trusted is the set of peers whose X-Forwarded-For is believed.
type Trusted []netip.Prefix

// WithProxies is the pod network and the proxies in front of the platform, a
// comma separated list of address ranges such as SIBILLA_TRUSTED_PROXIES holds.
func WithProxies(proxies string) (Trusted, error) {
	trusted := Trusted{PodNetwork}
	for _, field := range strings.Split(proxies, ",") {
		field = strings.TrimSpace(field)
		if field == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(field)
		if err != nil {
			return nil, fmt.Errorf("%q is not an address range such as 203.0.113.0/24", field)
		}
		trusted = append(trusted, prefix.Masked())
	}
	return trusted, nil
}

// From is the client: the first address of Chain.
func (t Trusted) From(r *http.Request) netip.Addr {
	return t.Chain(r)[0]
}

// Chain is the request's path as far back as it can be believed, client first
// and peer last: X-Forwarded-For read from the right, so a client's own never counts.
func (t Trusted) Chain(r *http.Request) []netip.Addr {
	peer := peerAddr(r.RemoteAddr)
	chain := []netip.Addr{peer}
	if !peer.IsValid() || !t.contains(peer) {
		return chain
	}
	hops := forwardedFor(r.Header)
	for i := len(hops) - 1; i >= 0; i-- {
		hop, err := netip.ParseAddr(hops[i])
		if err != nil {
			break
		}
		chain = append(chain, hop.Unmap())
		if !t.contains(hop.Unmap()) {
			break
		}
	}
	slices.Reverse(chain)
	return chain
}

func (t Trusted) contains(addr netip.Addr) bool {
	for _, prefix := range t {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// peerAddr is the address of the connection, as net/http writes RemoteAddr.
func peerAddr(remote string) netip.Addr {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	return addr.Unmap()
}

// forwardedFor is every address of every X-Forwarded-For header, in order.
func forwardedFor(header http.Header) []string {
	var hops []string
	for _, value := range header.Values("X-Forwarded-For") {
		for _, hop := range strings.Split(value, ",") {
			hops = append(hops, strings.TrimSpace(hop))
		}
	}
	return hops
}

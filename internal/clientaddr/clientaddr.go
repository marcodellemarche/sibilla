// Package clientaddr finds the address a request came from, through the hops
// inside the cluster: Traefik in front of the API and the console, and the
// console in front of the API's sign-in.
package clientaddr

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// PodNetwork is the pod network k3s gives the cluster, which install.sh and the
// local environment keep at its default. Traefik and the console both live in
// it, and nothing outside the cluster has an address in it.
var PodNetwork = netip.MustParsePrefix("10.42.0.0/16")

// Trusted is the set of peers whose X-Forwarded-For is believed.
type Trusted []netip.Prefix

// From reads a trusted peer's X-Forwarded-For from the right, where the hops
// wrote, so whatever a client prepends never wins; other peers are the client.
func (t Trusted) From(r *http.Request) netip.Addr {
	peer := peerAddr(r.RemoteAddr)
	if !peer.IsValid() || !t.contains(peer) {
		return peer
	}
	hops := forwardedFor(r.Header)
	client := peer
	for i := len(hops) - 1; i >= 0; i-- {
		hop, err := netip.ParseAddr(hops[i])
		if err != nil {
			break
		}
		client = hop.Unmap()
		if !t.contains(client) {
			break
		}
	}
	return client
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

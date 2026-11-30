// Package appimage pins the image an app deploy names: a tag becomes the digest
// the registry answers for it, so the app runs that image and no other.
package appimage

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"syscall"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

// Credentials are a project's pull credentials, for one registry host.
type Credentials struct {
	Registry string
	Username string
	Password string
}

// Pinned is an image by digest: Reference is what the cluster pulls, Digest the
// sha256 part of it.
type Pinned struct {
	Reference string
	Digest    string
}

// ErrRefused is a reference the deploy cannot run, with the reason in the error.
var ErrRefused = errors.New("appimage: the image cannot be resolved")

// Resolver asks registries for digests. Its zero value refuses to dial any
// address that is not public, so a deploy cannot make the API call into the
// cluster or the server's network.
type Resolver struct {
	// AllowPrivate lets the tests reach a registry on loopback.
	AllowPrivate bool
	// Timeout bounds one resolution; 20 seconds when zero.
	Timeout time.Duration
}

// Resolve pins a reference. One that names a digest already is answered
// without a call; a tag is asked of its registry, with the credentials when
// they are for that registry.
func (r Resolver) Resolve(ctx context.Context, reference string, credentials *Credentials) (Pinned, error) {
	parsed, err := name.ParseReference(strings.TrimSpace(reference))
	if err != nil {
		return Pinned{}, fmt.Errorf("%w: %q is not an image reference: %v", ErrRefused, reference, err)
	}
	if digest, ok := parsed.(name.Digest); ok {
		return Pinned{Reference: digest.Context().Name() + "@" + digest.DigestStr(), Digest: digest.DigestStr()}, nil
	}

	timeout := r.Timeout
	if timeout == 0 {
		timeout = 20 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	options := []remote.Option{
		remote.WithContext(ctx),
		remote.WithTransport(r.transport()),
		remote.WithAuth(authFor(parsed, credentials)),
		remote.WithRetryBackoff(remote.Backoff{Steps: 1}),
	}
	// Some registries answer no HEAD for a manifest; a GET says the same.
	descriptor, err := remote.Head(parsed, options...)
	if err != nil {
		got, getErr := remote.Get(parsed, options...)
		if getErr != nil {
			return Pinned{}, fmt.Errorf("%w: %s: %v", ErrRefused, parsed.Name(), getErr)
		}
		descriptor = &got.Descriptor
	}
	digest := descriptor.Digest.String()
	return Pinned{Reference: parsed.Context().Name() + "@" + digest, Digest: digest}, nil
}

// SameRegistry says whether two registry hosts are one, the way a reference
// names them: docker.io and index.docker.io are the same.
func SameRegistry(a, b string) bool {
	left, err := name.NewRegistry(a)
	if err != nil {
		return false
	}
	right, err := name.NewRegistry(b)
	if err != nil {
		return false
	}
	return left.RegistryStr() == right.RegistryStr()
}

// RegistryOf is the registry host of a reference, "" when it is not one.
func RegistryOf(reference string) string {
	parsed, err := name.ParseReference(reference)
	if err != nil {
		return ""
	}
	return parsed.Context().RegistryStr()
}

func authFor(reference name.Reference, credentials *Credentials) authn.Authenticator {
	if credentials == nil || !SameRegistry(credentials.Registry, reference.Context().RegistryStr()) {
		return authn.Anonymous
	}
	return &authn.Basic{Username: credentials.Username, Password: credentials.Password}
}

func (r Resolver) transport() http.RoundTripper {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	if !r.AllowPrivate {
		dialer.Control = refusePrivate
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = dialer.DialContext
	return transport
}

// refusePrivate runs after the name is resolved, on the address about to be
// dialled, so a name that resolves to an inside address is refused too.
func refusePrivate(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return err
	}
	if !Public(ip) {
		return fmt.Errorf("the registry's address %s is not public: name the image by digest instead", ip)
	}
	return nil
}

// Public says whether an address is on the internet: not loopback, private,
// link-local, shared (100.64/10) or unspecified.
func Public(ip netip.Addr) bool {
	ip = ip.Unmap()
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() || ip.IsMulticast() || ip.IsInterfaceLocalMulticast() {
		return false
	}
	return !netip.MustParsePrefix("100.64.0.0/10").Contains(ip)
}

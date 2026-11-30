package appimage

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

// testRegistry serves an in-memory registry holding one image under tag, behind
// a user and a password when user is not empty.
func testRegistry(t *testing.T, tag, user, password string) (host, digest string) {
	t.Helper()
	handler := registry.New()
	if user != "" {
		inner := handler
		handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if got, pass, ok := r.BasicAuth(); !ok || got != user || pass != password {
				w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			inner.ServeHTTP(w, r)
		})
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	host = strings.TrimPrefix(server.URL, "http://")

	image, err := random.Image(64, 1)
	if err != nil {
		t.Fatalf("make an image: %v", err)
	}
	ref, err := name.ParseReference(host + "/app:" + tag)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	auth := authn.Anonymous
	if user != "" {
		auth = &authn.Basic{Username: user, Password: password}
	}
	if err := remote.Write(ref, image, remote.WithAuth(auth)); err != nil {
		t.Fatalf("push the image: %v", err)
	}
	manifest, err := image.Digest()
	if err != nil {
		t.Fatalf("digest: %v", err)
	}
	return host, manifest.String()
}

func TestATagResolvesToItsDigest(t *testing.T) {
	host, digest := testRegistry(t, "1.0", "", "")
	pinned, err := Resolver{AllowPrivate: true}.Resolve(context.Background(), host+"/app:1.0", nil)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if pinned.Digest != digest || pinned.Reference != host+"/app@"+digest {
		t.Fatalf("pinned = %+v, want %s", pinned, digest)
	}
}

func TestAPrivateImageNeedsItsCredentials(t *testing.T) {
	host, digest := testRegistry(t, "latest", "me", "secret")
	resolver := Resolver{AllowPrivate: true}

	if _, err := resolver.Resolve(context.Background(), host+"/app:latest", nil); !errors.Is(err, ErrRefused) {
		t.Fatalf("no credentials answered %v", err)
	}
	other := &Credentials{Registry: "ghcr.io", Username: "me", Password: "secret"}
	if _, err := resolver.Resolve(context.Background(), host+"/app:latest", other); err == nil {
		t.Fatal("credentials of another registry were sent")
	}
	pinned, err := resolver.Resolve(context.Background(), host+"/app:latest",
		&Credentials{Registry: host, Username: "me", Password: "secret"})
	if err != nil || pinned.Digest != digest {
		t.Fatalf("with credentials = %+v, %v", pinned, err)
	}
}

func TestAMissingTagIsRefusedWithTheRegistrysReason(t *testing.T) {
	host, _ := testRegistry(t, "1.0", "", "")
	_, err := Resolver{AllowPrivate: true}.Resolve(context.Background(), host+"/app:missing", nil)
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "MANIFEST_UNKNOWN") {
		t.Fatalf("a missing tag answered %v", err)
	}
}

func TestADigestNeedsNoRegistry(t *testing.T) {
	digest := "sha256:" + strings.Repeat("ab", 32)
	pinned, err := Resolver{}.Resolve(context.Background(), "registry.invalid:5000/app@"+digest, nil)
	if err != nil || pinned.Reference != "registry.invalid:5000/app@"+digest || pinned.Digest != digest {
		t.Fatalf("pinned = %+v, %v", pinned, err)
	}
}

func TestAnInsideAddressIsNeverDialled(t *testing.T) {
	host, _ := testRegistry(t, "1.0", "", "")
	_, err := Resolver{}.Resolve(context.Background(), host+"/app:1.0", nil)
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "not public") {
		t.Fatalf("a loopback registry answered %v", err)
	}
}

func TestNotAReference(t *testing.T) {
	if _, err := (Resolver{}).Resolve(context.Background(), "UPPER/case:tag", nil); !errors.Is(err, ErrRefused) {
		t.Fatalf("an invalid reference answered %v", err)
	}
}

func TestPublic(t *testing.T) {
	for address, want := range map[string]bool{
		"1.1.1.1": true, "2606:4700::1111": true,
		"10.42.0.5": false, "10.43.0.1": false, "192.168.1.2": false, "172.18.0.2": false,
		"127.0.0.1": false, "169.254.169.254": false, "100.64.0.1": false, "::1": false,
		"fd00::1": false, "fe80::1": false, "::ffff:10.0.0.1": false, "0.0.0.0": false,
	} {
		if got := Public(netip.MustParseAddr(address)); got != want {
			t.Errorf("Public(%s) = %v, want %v", address, got, want)
		}
	}
}

func TestSameRegistry(t *testing.T) {
	if !SameRegistry("docker.io", "index.docker.io") {
		t.Error("docker.io and index.docker.io are one registry")
	}
	if SameRegistry("ghcr.io", "docker.io") {
		t.Error("ghcr.io is not docker.io")
	}
	if got := RegistryOf("nginx:1.29"); got != "index.docker.io" {
		t.Errorf("RegistryOf(nginx) = %q", got)
	}
}

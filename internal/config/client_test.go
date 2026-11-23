package config

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// testCA is a certificate authority the system does not trust, which is what a
// local environment has.
func testCA(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate a key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "sibilla test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create the certificate: %v", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

// platformServer answers like a platform's API and hands back its authority.
func platformServer(t *testing.T, handler http.HandlerFunc) (*httptest.Server, string) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	path := t.TempDir() + "/ca.crt"
	if err := writeFile(path, ca); err != nil {
		t.Fatalf("write the CA: %v", err)
	}
	return server, path
}

// addressOf turns a test server's URL into the platform address of the test:
// the address rules refuse http, and the server is a TLS one.
func addressOf(t *testing.T, server *httptest.Server) Address {
	t.Helper()
	address, err := ParseAddress("https://sibilla.example.com")
	if err != nil {
		t.Fatalf("ParseAddress: %v", err)
	}
	return address
}

// clientOf is the client of a test server: the same platform rules, with the
// API where the server answers instead of api.<host>.
func clientOf(t *testing.T, server *httptest.Server, token, ca string) *Client {
	t.Helper()
	client, err := NewClient(addressOf(t, server), token, ca)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	client.BaseURL = strings.Replace(server.URL, "http://", "https://", 1)
	return client
}

func TestProfileReadsThePlatformsAnswer(t *testing.T) {
	server, ca := platformServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/profile" {
			t.Errorf("the client asked for %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer sbp_token" {
			t.Errorf("Authorization = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"gotrue_id":"a-uuid","primary_email":"marco@example.com","username":"marco@example.com"}`))
	})
	client := clientOf(t, server, "sbp_token", ca)
	profile, err := client.Profile()
	if err != nil {
		t.Fatalf("Profile: %v", err)
	}
	if profile.PrimaryEmail != "marco@example.com" || profile.GotrueID != "a-uuid" {
		t.Fatalf("Profile = %+v", profile)
	}
}

func TestARefusedTokenPointsAtTheAccessTokensPage(t *testing.T) {
	server, ca := platformServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	address := addressOf(t, server)
	client := clientOf(t, server, "sbp_wrong", ca)
	_, err := client.Profile()
	if err == nil {
		t.Fatal("a 401 was not an error")
	}
	var platform *Error
	if !asError(err, &platform) {
		t.Fatalf("the error is %T, want a platform error", err)
	}
	if !strings.Contains(platform.Message, "refused the access token") {
		t.Fatalf("the message is %q", platform.Message)
	}
	if !strings.Contains(platform.Hint, address.AccessTokens()) {
		t.Fatalf("the hint %q does not point at %s", platform.Hint, address.AccessTokens())
	}
	if strings.Contains(platform.Hint, "sbp_wrong") || strings.Contains(platform.Message, "sbp_wrong") {
		t.Fatal("the token is in the error")
	}
}

func TestAnUnknownAuthorityPointsAtCA(t *testing.T) {
	server, _ := platformServer(t, func(w http.ResponseWriter, r *http.Request) {})
	// No authority at all: the system does not trust this server's certificate.
	client := clientOf(t, server, "sbp_token", "")
	_, err := client.Profile()
	if err == nil {
		t.Fatal("an untrusted certificate was accepted")
	}
	var platform *Error
	if !asError(err, &platform) {
		t.Fatalf("the error is %T, want a platform error", err)
	}
	if !strings.Contains(platform.Hint, "--ca") {
		t.Fatalf("the hint %q does not name --ca", platform.Hint)
	}
}

func TestAnAddressThatIsNoPlatformSaysWhichHostItAsked(t *testing.T) {
	server, ca := platformServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html>hello</html>"))
	})
	address := addressOf(t, server)
	client := clientOf(t, server, "sbp_token", ca)
	_, err := client.Profile()
	if err == nil {
		t.Fatal("an HTML answer was read as a profile")
	}
	var platform *Error
	if !asError(err, &platform) {
		t.Fatalf("the error is %T, want a platform error", err)
	}
	if !strings.Contains(platform.Message, strings.TrimPrefix(server.URL, "http://")) {
		t.Fatalf("the message %q does not name the host it asked", platform.Message)
	}
	_ = address
}

func TestTheClientDoesNotFollowARedirect(t *testing.T) {
	var reached bool
	second, caSecond := platformServer(t, func(w http.ResponseWriter, r *http.Request) {
		reached = true
		_, _ = w.Write([]byte(`{"gotrue_id":"x","primary_email":"x","username":"x"}`))
	})
	server, ca := platformServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, second.URL+"/v1/profile", http.StatusTemporaryRedirect)
	})
	_ = caSecond
	client := clientOf(t, server, "sbp_token", ca)
	if _, err := client.Profile(); err == nil {
		t.Fatal("a redirect was followed")
	}
	if reached {
		t.Fatal("the token reached the address of the redirect")
	}
}

func TestAnAddressThatAnswersNothing(t *testing.T) {
	address, err := ParseAddress("https://sibilla.invalid")
	if err != nil {
		t.Fatalf("ParseAddress: %v", err)
	}
	client, err := NewClient(address, "sbp_token", "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	_, err = client.Profile()
	if err == nil {
		t.Fatal("a host that does not resolve was accepted")
	}
	var platform *Error
	if !asError(err, &platform) {
		t.Fatalf("the error is %T, want a platform error", err)
	}
	if !strings.Contains(platform.Message, "sibilla.invalid") {
		t.Fatalf("the message %q does not name the host", platform.Message)
	}
}

func TestNewClientRefusesAFileWithoutACertificate(t *testing.T) {
	path := t.TempDir() + "/ca.crt"
	if err := writeFile(path, []byte("nothing here")); err != nil {
		t.Fatal(err)
	}
	address, _ := ParseAddress("https://sibilla.example.com")
	if _, err := NewClient(address, "sbp_token", path); err == nil {
		t.Fatal("a CA file without a certificate was accepted")
	}
}

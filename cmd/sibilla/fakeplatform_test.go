package main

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
	"os"
	"path/filepath"
	"testing"
	"time"
)

// fakePlatform serves the answers a platform gives, by path. An empty answer is
// a 401, which is what a wrong token gets.
func fakePlatform(t *testing.T, answers map[string]string) *httptest.Server {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer, known := answers[r.URL.Path]
		if !known || answer == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(server.Close)
	return server
}

// usePlatform points the run at a test server standing in for api.<host>. The
// address stays the platform's, so the client's own derivation is what the test
// exercises, and the server's own certificate becomes a system root through
// SSL_CERT_FILE, which is what a machine that trusts the platform's authority
// has.
func (h *harness) usePlatform(server *httptest.Server) {
	h.t.Helper()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	h.caPath = filepath.Join(h.dir, "test-ca.crt")
	if err := os.WriteFile(h.caPath, ca, 0o600); err != nil {
		h.t.Fatalf("write the CA: %v", err)
	}
	// A signed-in configuration already keeps an authority, so the server's own
	// goes where login would have put it.
	dir := filepath.Join(h.dir, "config")
	if _, err := os.Stat(dir); err == nil {
		if err := os.WriteFile(filepath.Join(dir, "ca.crt"), ca, 0o600); err != nil {
			h.t.Fatalf("write the CA: %v", err)
		}
	}
	h.platformURL = server.URL
}

// fakeCertificate is a PEM certificate whose subject names the given word, which
// is all the tests read out of it.
func testCertificate(t *testing.T, name string) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate a key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: name, Organization: []string{name}},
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

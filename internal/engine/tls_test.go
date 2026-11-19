package engine

import (
	"crypto/x509"
	"encoding/pem"
	"testing"

	corev1 "k8s.io/api/core/v1"
)

// The secret the chart mounts must carry a certificate for the database's own
// server name and a key Postgres can read: a self-signed pair, nothing else.
func TestNewTLSCertificateSecret(t *testing.T) {
	const ref = "abcdefghijklmnopqrst"
	secret, err := newTLSCertificateSecret("sibilla-tls", ref, "db."+ref+".sibilla.localhost")
	if err != nil {
		t.Fatalf("newTLSCertificateSecret: %v", err)
	}

	if secret.Namespace != ref {
		t.Errorf("namespace = %q, want %q", secret.Namespace, ref)
	}
	if secret.Type != corev1.SecretTypeTLS {
		t.Errorf("type = %q, want %q", secret.Type, corev1.SecretTypeTLS)
	}

	block, _ := pem.Decode(secret.Data[corev1.TLSCertKey])
	if block == nil {
		t.Fatal("tls.crt has no PEM block")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("parse tls.crt: %v", err)
	}
	want := "db." + ref + ".sibilla.localhost"
	if len(cert.DNSNames) != 1 || cert.DNSNames[0] != want {
		t.Errorf("DNSNames = %v, want [%s]", cert.DNSNames, want)
	}
	if cert.Subject.CommonName != want {
		t.Errorf("CommonName = %q, want %q", cert.Subject.CommonName, want)
	}
	// Self-signed without being a CA, which is what a server certificate
	// should be: the signature verifies against its own public key.
	if err := cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature); err != nil {
		t.Errorf("the certificate is not self-signed: %v", err)
	}
	if cert.IsCA {
		t.Error("the certificate is a CA, it only has to serve one name")
	}

	keyBlock, _ := pem.Decode(secret.Data[corev1.TLSPrivateKeyKey])
	if keyBlock == nil {
		t.Fatal("tls.key has no PEM block")
	}
	if _, err := x509.ParsePKCS1PrivateKey(keyBlock.Bytes); err != nil {
		t.Errorf("tls.key is not a PKCS#1 RSA key: %v", err)
	}
}

// Two projects get two certificates: a key is never shared.
func TestNewTLSCertificateSecretIsPerProject(t *testing.T) {
	first, err := newTLSCertificateSecret("a", "abcdefghijklmnopqrst", "db.abcdefghijklmnopqrst.sibilla.localhost")
	if err != nil {
		t.Fatal(err)
	}
	second, err := newTLSCertificateSecret("a", "zyxwvutsrqponmlkjihg", "db.zyxwvutsrqponmlkjihg.sibilla.localhost")
	if err != nil {
		t.Fatal(err)
	}
	if string(first.Data[corev1.TLSPrivateKeyKey]) == string(second.Data[corev1.TLSPrivateKeyKey]) {
		t.Error("two projects got the same key")
	}
}

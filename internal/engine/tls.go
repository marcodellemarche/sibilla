package engine

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// certLifetime is how long a project's certificate lasts. The CLI does not
// verify it and nothing rotates it yet, so it only has to outlive the project.
const certLifetime = 10 * 365 * 24 * time.Hour

// TLSSecretName is the secret holding the project's Postgres certificate.
func (e *Engine) TLSSecretName(ref string) string { return e.fullname(ref) + "-postgres-tls" }

// DatabaseHost is the server name a project's database answers to. It is the
// name the router routes by and the one on the certificate.
func (e *Engine) DatabaseHost(ref string) string { return "db." + e.Host(ref) }

// ensureTLSCertificate creates the project's certificate if it is not there
// yet. A certificate that exists is left alone: rotating it would break every
// client until the pods pick it up again.
func (e *Engine) ensureTLSCertificate(ctx context.Context, ref string) error {
	name := e.TLSSecretName(ref)
	if _, err := e.clientset.CoreV1().Secrets(ref).Get(ctx, name, metav1.GetOptions{}); err == nil {
		return nil
	} else if !apierrors.IsNotFound(err) {
		return fmt.Errorf("engine: read the certificate of %s: %w", ref, err)
	}

	secret, err := newTLSCertificateSecret(name, ref, e.DatabaseHost(ref))
	if err != nil {
		return fmt.Errorf("engine: make the certificate of %s: %w", ref, err)
	}
	if _, err := e.clientset.CoreV1().Secrets(ref).Create(ctx, secret, metav1.CreateOptions{}); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return nil
		}
		return fmt.Errorf("engine: create the certificate of %s: %w", ref, err)
	}
	return nil
}

// newTLSCertificateSecret builds the secret with a self-signed certificate for
// the given server name and a key generated now. Both stay in the cluster.
func newTLSCertificateSecret(name, ref, serverName string) (*corev1.Secret, error) {
	certPEM, keyPEM, err := newProjectCertificate(serverName)
	if err != nil {
		return nil, err
	}
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: ref,
			Labels:    map[string]string{"sibilla.dev/project": "true"},
		},
		Type: corev1.SecretTypeTLS,
		Data: map[string][]byte{
			corev1.TLSCertKey:       certPEM,
			corev1.TLSPrivateKeyKey: keyPEM,
		},
	}, nil
}

// newProjectCertificate returns a self-signed certificate for one server name,
// PEM encoded, and its key. A client that verified certificates would need our
// CA; the CLI does not, which is why one certificate per project is enough.
func newProjectCertificate(serverName string) (certPEM, keyPEM []byte, err error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, nil, fmt.Errorf("generate the key: %w", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, nil, fmt.Errorf("draw a serial number: %w", err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: serverName},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(certLifetime),
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{serverName},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, nil, fmt.Errorf("sign the certificate: %w", err)
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	return certPEM, keyPEM, nil
}

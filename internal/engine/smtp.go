package engine

import (
	"bytes"
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// SMTPSecretName is the Secret in a project's namespace that holds the mail
// credentials. Only the auth container reads it, never a pod that runs tenant
// code.
const SMTPSecretName = "sibilla-smtp"

// SMTPCAKey is the Secret's key holding the authority of a mail server no
// public one signs.
const SMTPCAKey = "ca.crt"

// SMTPConfigured says whether the platform sends mail with credentials.
func (e *Engine) SMTPConfigured() bool { return e.config.SMTPUser != "" }

// EnsureSMTP writes the platform's mail settings into the project's namespace
// and says whether anything changed. A project that already has them is left
// alone, so the reconciler's pass over every project stays cheap.
func (e *Engine) EnsureSMTP(ctx context.Context, ref string) (bool, error) {
	if err := ValidateRef(ref); err != nil {
		return false, err
	}
	if !e.SMTPConfigured() {
		return false, nil
	}
	data := map[string][]byte{
		"user":     []byte(e.config.SMTPUser),
		"password": []byte(e.config.SMTPPassword),
	}
	if e.config.SMTPCAPEM != "" {
		data[SMTPCAKey] = []byte(e.config.SMTPCAPEM)
	}
	return e.writeSMTPSecret(ctx, ref, data)
}

// writeSMTPSecret creates the Secret or replaces its data when that differs.
// The data is the whole Secret: a key outside it would stay trusted.
func (e *Engine) writeSMTPSecret(ctx context.Context, ref string, data map[string][]byte) (bool, error) {
	current, err := e.clientset.CoreV1().Secrets(ref).Get(ctx, SMTPSecretName, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      SMTPSecretName,
				Namespace: ref,
				Labels:    map[string]string{ProjectNamespaceLabel: "true"},
			},
			Data: data,
		}
		if _, err := e.clientset.CoreV1().Secrets(ref).Create(ctx, secret, metav1.CreateOptions{}); err != nil {
			return false, fmt.Errorf("engine: create the mail credentials of %s: %w", ref, err)
		}
		return true, nil
	case err != nil:
		return false, fmt.Errorf("engine: read the mail credentials of %s: %w", ref, err)
	case sameSecretData(current.Data, data):
		return false, nil
	}

	current.Data = data
	if _, err := e.clientset.CoreV1().Secrets(ref).Update(ctx, current, metav1.UpdateOptions{}); err != nil {
		return false, fmt.Errorf("engine: write the mail credentials of %s: %w", ref, err)
	}
	return true, nil
}

// sameSecretData compares the keys the platform sets, and refuses an extra one:
// an authority outside the data would keep an old certificate trusted.
func sameSecretData(current, wanted map[string][]byte) bool {
	if len(current) != len(wanted) {
		return false
	}
	for name, value := range wanted {
		if !bytes.Equal(current[name], value) {
			return false
		}
	}
	return true
}

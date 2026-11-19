package engine

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Keys is what a project's clients and its database need.
type Keys struct {
	PublishableKey string
	SecretKey      string
	// AnonKey and ServiceKey are the legacy HS256 JWTs, which the CLI's link
	// reads and older clients send as the apikey header.
	AnonKey    string
	ServiceKey string
	JWTSecret  string
	DBPassword string
}

// Keys reads a project's keys from the secrets the operator generates. It is
// an error when the project is not ready enough for them to be there.
func (e *Engine) Keys(ctx context.Context, ref string) (Keys, error) {
	if err := ValidateRef(ref); err != nil {
		return Keys{}, err
	}

	keySecret, err := e.clientset.CoreV1().Secrets(ref).Get(ctx, e.keySecretName(ref), metav1.GetOptions{})
	if err != nil {
		return Keys{}, fmt.Errorf("engine: read the keys of %s: %w", ref, describeSecretError(err))
	}
	authSecret, err := e.clientset.CoreV1().Secrets(ref).Get(ctx, e.authSecretName(ref), metav1.GetOptions{})
	if err != nil {
		return Keys{}, fmt.Errorf("engine: read the database password of %s: %w", ref, describeSecretError(err))
	}

	keys := Keys{
		PublishableKey: secretString(keySecret.Data["publishable-key"]),
		SecretKey:      secretString(keySecret.Data["secret-key"]),
		AnonKey:        secretString(keySecret.Data["anon-key"]),
		ServiceKey:     secretString(keySecret.Data["service-key"]),
		JWTSecret:      secretString(keySecret.Data["jwt-secret"]),
		DBPassword:     secretString(authSecret.Data["password"]),
	}
	for name, value := range map[string]string{
		"publishable-key": keys.PublishableKey,
		"secret-key":      keys.SecretKey,
		"anon-key":        keys.AnonKey,
		"service-key":     keys.ServiceKey,
		"jwt-secret":      keys.JWTSecret,
		"password":        keys.DBPassword,
	} {
		if value == "" {
			return Keys{}, fmt.Errorf("engine: project %s has an empty %s", ref, name)
		}
	}
	return keys, nil
}

// describeSecretError turns "the secret is not there yet" into something a
// caller can act on.
func describeSecretError(err error) error {
	if apierrors.IsNotFound(err) {
		return fmt.Errorf("not generated yet: %w", err)
	}
	return err
}

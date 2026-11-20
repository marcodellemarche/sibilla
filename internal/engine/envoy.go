package engine

import (
	"context"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// envoyPort is the port the operator gives a project's Envoy Service.
const envoyPort = 8000

// EnvoyAuth is the HTTP basic auth credential a project's Envoy asks for
// before it serves Studio. It never reaches a browser: the platform adds it to
// the requests it proxies.
type EnvoyAuth struct {
	Username string
	Password string
}

// EnvoyURL is where a project's Envoy answers from inside the cluster. It is
// the one entry point of a project's stack: Studio at /, the APIs under their
// own prefixes.
func (e *Engine) EnvoyURL(ref string) string {
	return fmt.Sprintf("http://%s-envoy.%s.svc.cluster.local:%d", e.fullname(ref), ref, envoyPort)
}

// EnvoyAuth reads the basic auth credential the operator generated for the
// project's Envoy.
func (e *Engine) EnvoyAuth(ctx context.Context, ref string) (EnvoyAuth, error) {
	if err := ValidateRef(ref); err != nil {
		return EnvoyAuth{}, err
	}
	secret, err := e.clientset.CoreV1().Secrets(ref).Get(ctx, e.envoyAuthSecretName(ref), metav1.GetOptions{})
	if err != nil {
		return EnvoyAuth{}, fmt.Errorf("engine: read the Envoy credential of %s: %w", ref, describeSecretError(err))
	}
	auth := EnvoyAuth{
		Username: secretString(secret.Data["username"]),
		Password: secretString(secret.Data["password"]),
	}
	if auth.Username == "" || auth.Password == "" {
		return EnvoyAuth{}, fmt.Errorf("engine: project %s has no Envoy credential", ref)
	}
	return auth, nil
}

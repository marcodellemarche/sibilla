package engine

import (
	"context"
	_ "embed"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// SyncSecretName is the Secret in a project's namespace that holds the token
// its Edge Runtime sidecar polls the API with. The API stores only the
// token's SHA-256; the plaintext lives here and nowhere else outside a deploy.
const SyncSecretName = "sibilla-sync"

// FunctionsMainConfigMapName is the ConfigMap in a project's namespace that
// holds the main service the Edge Runtime runs instead of the operator's.
const FunctionsMainConfigMapName = "sibilla-functions-main"

//go:embed main-service/index.ts
var functionsMainService string

// FunctionsMainService is the TypeScript the Edge Runtime's --main-service
// runs: ours, derived from the operator 0.8.4 main service.
func FunctionsMainService() string { return functionsMainService }

// ensureSyncSecret writes the sync token into the project's namespace. An
// existing Secret is left alone: the API drew the token once and stores only
// its hash, so overwriting it would orphan the token the hash belongs to.
func (e *Engine) ensureSyncSecret(ctx context.Context, ref, token string) error {
	if _, err := e.clientset.CoreV1().Secrets(ref).Get(ctx, SyncSecretName, metav1.GetOptions{}); err == nil {
		return nil
	} else if !apierrors.IsNotFound(err) {
		return fmt.Errorf("engine: read the sync token of %s: %w", ref, err)
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      SyncSecretName,
			Namespace: ref,
			Labels:    map[string]string{ProjectNamespaceLabel: "true"},
		},
		Data: map[string][]byte{"token": []byte(token)},
	}
	if _, err := e.clientset.CoreV1().Secrets(ref).Create(ctx, secret, metav1.CreateOptions{}); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return nil
		}
		return fmt.Errorf("engine: create the sync token of %s: %w", ref, err)
	}
	return nil
}

// SyncToken reads the plaintext sync token out of the project's namespace,
// for the API to pass back into Create on a reinstall. A project without the
// Secret yet, which is every new one, is an error the caller treats as "draw
// a token and store its hash".
func (e *Engine) SyncToken(ctx context.Context, ref string) (string, error) {
	if err := ValidateRef(ref); err != nil {
		return "", err
	}
	secret, err := e.clientset.CoreV1().Secrets(ref).Get(ctx, SyncSecretName, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("engine: read the sync token of %s: %w", ref, err)
	}
	token := secretString(secret.Data["token"])
	if token == "" {
		return "", fmt.Errorf("engine: the sync token of %s is empty", ref)
	}
	return token, nil
}

// WriteFunctionsMainConfigMap writes the main service ConfigMap, applied over
// whatever is there so a new engine binary ships its current file. A pod mounts
// it by subPath, so a project only runs a new one once it restarts, which is
// why the reconciler writes it before the upgrade that restarts it.
func (e *Engine) WriteFunctionsMainConfigMap(ctx context.Context, ref string) error {
	if err := ValidateRef(ref); err != nil {
		return err
	}
	return e.ensureFunctionsMainConfigMap(ctx, ref)
}

// ensureFunctionsMainConfigMap writes the main service ConfigMap, applied over
// whatever is there so a new engine binary ships its current file.
func (e *Engine) ensureFunctionsMainConfigMap(ctx context.Context, ref string) error {
	configMap := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      FunctionsMainConfigMapName,
			Namespace: ref,
			Labels:    map[string]string{ProjectNamespaceLabel: "true"},
		},
		Data: map[string]string{
			"index.ts":           functionsMainService,
			"memory-pressure.ts": memoryPressureModule,
		},
	}
	_, err := e.clientset.CoreV1().ConfigMaps(ref).Update(ctx, configMap, metav1.UpdateOptions{})
	if apierrors.IsNotFound(err) {
		_, err = e.clientset.CoreV1().ConfigMaps(ref).Create(ctx, configMap, metav1.CreateOptions{})
	}
	if err != nil {
		return fmt.Errorf("engine: write the functions main service of %s: %w", ref, err)
	}
	return nil
}

//go:embed main-service/memory-pressure.ts
var memoryPressureModule string

//go:build engine

// The integration test drives the engine against the local environment: make
// engine-test brings the environment up and runs it. It creates a real project,
// so it needs a cluster and takes a few minutes.
package engine

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/jackc/pgx/v5"

	"helm.sh/helm/v4/pkg/release"
)

// The local environment: scripts/env.sh, the kubeconfig it writes and the host
// port Traefik answers on.
const (
	localKubeconfig = "../../.cache/local-env/kubeconfig"
	// localCA signs every HTTPS host of the local environment.
	localCA      = "../../.cache/local-env/ca.crt"
	localReadyBy = 10 * time.Minute
	// localRouterPort is where scripts/env.sh maps the platform's 5432 router.
	localRouterPort = 5432
)

func localEngine(t *testing.T) *Engine {
	t.Helper()

	if _, err := os.Stat(localKubeconfig); err != nil {
		t.Fatalf("no local environment at %s: run make env-up (or make engine-test): %v", localKubeconfig, err)
	}

	engine, err := New(Config{
		Kubeconfig:      localKubeconfig,
		ProjectDomain:   "sibilla.localhost",
		PublicURLScheme: "https",
		PublicURLPort:   18443,
		IngressClass:    "traefik",
		TLSIssuer:       "sibilla-local-ca",
		SMTPHost:        "mailpit.sibilla-system.svc.cluster.local",
		SMTPPort:        25,
		SMTPSender:      "Sibilla dev",
		// The functions-sync sidecar runs the API's own image, which the
		// local environment's registry holds, and reaches the API by Service.
		APIImage: "k3d-sibilla-dev-registry:12345/sibilla-api:dev",
		APIURL:   "http://sibilla-api.sibilla-system.svc",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return engine
}

func TestEngineAgainstTheLocalEnvironment(t *testing.T) {
	engine := localEngine(t)
	ctx, cancel := context.WithTimeout(context.Background(), localReadyBy+5*time.Minute)
	defer cancel()

	ref, err := NewRef()
	if err != nil {
		t.Fatalf("NewRef: %v", err)
	}
	t.Logf("project ref: %s", ref)

	// The project goes away even when a check fails, so a broken run does not
	// leave a stack behind.
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 6*time.Minute)
		defer stop()
		if err := engine.Delete(cleanup, ref); err != nil {
			t.Errorf("cleanup: delete %s: %v", ref, err)
		}
	})

	if status, err := engine.Status(ctx, ref); err != nil {
		t.Fatalf("Status before Create: %v", err)
	} else if status.State != StateNotFound {
		t.Fatalf("Status before Create = %s, want NotFound", status.State)
	}

	if err := engine.Create(ctx, ref, CreateParams{SyncToken: "sbsync_integration_test_token_0000000000000000"}); err != nil {
		t.Fatalf("Create: %v", err)
	}

	status := waitReady(t, ctx, engine, ref)
	t.Logf("ready: %s", status.Reason)

	keys, err := engine.Keys(ctx, ref)
	if err != nil {
		t.Fatalf("Keys: %v", err)
	}
	for name, value := range map[string]string{
		"publishable key":   keys.PublishableKey,
		"secret key":        keys.SecretKey,
		"anon key":          keys.AnonKey,
		"service key":       keys.ServiceKey,
		"JWT secret":        keys.JWTSecret,
		"database password": keys.DBPassword,
	} {
		if value == "" {
			t.Errorf("%s is empty", name)
		}
	}

	checkHealth(t, engine.PublicURL(ref), keys.PublishableKey)
	checkDatabaseTLS(t, ctx, engine, ref, keys)

	// A second Create must not touch the project: the release keeps its single
	// revision.
	before := lastRevision(t, engine, ref)
	if err := engine.Create(ctx, ref, CreateParams{SyncToken: "sbsync_integration_test_token_0000000000000000"}); err != nil {
		t.Fatalf("second Create: %v", err)
	}
	if after := lastRevision(t, engine, ref); after != before {
		t.Errorf("second Create moved the release from revision %d to %d", before, after)
	}

	if err := engine.Delete(ctx, ref); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	if status, err := engine.Status(ctx, ref); err != nil {
		t.Fatalf("Status after Delete: %v", err)
	} else if status.State != StateNotFound {
		t.Errorf("Status after Delete = %s, want NotFound", status.State)
	}
	if _, err := engine.clientset.CoreV1().Namespaces().Get(ctx, ref, metav1.GetOptions{}); err == nil {
		t.Errorf("namespace %s is still there after Delete", ref)
	}

	if err := engine.Delete(ctx, ref); err != nil {
		t.Errorf("second Delete: %v", err)
	}
}

// waitReady polls Status until it is Ready, and fails with the last status it
// saw.
func waitReady(t *testing.T, ctx context.Context, engine *Engine, ref string) Status {
	t.Helper()

	deadline := time.Now().Add(localReadyBy)
	last := Status{State: StateCreating, Reason: "not asked yet"}
	for {
		status, err := engine.Status(ctx, ref)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		last = status
		switch status.State {
		case StateReady:
			return status
		case StateFailed:
			t.Fatalf("project %s failed: %s", ref, status.Reason)
		}

		if time.Now().After(deadline) {
			t.Fatalf("project %s was not ready in %s, last status: %s (%s)", ref, localReadyBy, last.State, last.Reason)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("project %s was not ready: %v, last status: %s (%s)", ref, ctx.Err(), last.State, last.Reason)
		case <-time.After(5 * time.Second):
		}
	}
}

// checkHealth asks the project's auth through the ingress, which is what a
// client does.
func checkHealth(t *testing.T, url, publishableKey string) {
	t.Helper()

	healthURL := url + "/auth/v1/health"
	caPEM, err := os.ReadFile(localCA)
	if err != nil {
		t.Fatalf("read the local CA: %v", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(caPEM) {
		t.Fatalf("no certificate in %s", localCA)
	}
	client := &http.Client{
		Timeout:   30 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}},
	}

	deadline := time.Now().Add(2 * time.Minute)
	var lastErr error
	var lastCode int
	for {
		request, err := http.NewRequest(http.MethodGet, healthURL, nil)
		if err != nil {
			t.Fatalf("build the health request: %v", err)
		}
		request.Header.Set("apikey", publishableKey)

		response, err := client.Do(request)
		if err == nil {
			lastCode = response.StatusCode
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return
			}
		} else {
			lastErr = err
		}

		if time.Now().After(deadline) {
			t.Fatalf("GET %s with the publishable key: %d %v, want %d", healthURL, lastCode, lastErr, http.StatusOK)
		}
		time.Sleep(5 * time.Second)
	}
}

// checkDatabaseTLS connects to the project's Postgres the way the CLI does,
// through the platform's 5432 router on the host, and expects ssl on. The
// certificate is not verified here because the CLI does not verify it either.
func checkDatabaseTLS(t *testing.T, ctx context.Context, engine *Engine, ref string, keys Keys) {
	t.Helper()

	if _, err := engine.clientset.CoreV1().Secrets(ref).Get(ctx, engine.TLSSecretName(ref), metav1.GetOptions{}); err != nil {
		t.Fatalf("the project's certificate is not there: %v", err)
	}

	connString := fmt.Sprintf("postgres://postgres:%s@%s:%d/postgres?sslmode=require",
		url.QueryEscape(keys.DBPassword), engine.DatabaseHost(ref), localRouterPort)

	deadline := time.Now().Add(2 * time.Minute)
	var lastErr error
	for {
		ssl, err := sslSetting(ctx, connString)
		if err == nil {
			if ssl != "on" {
				t.Fatalf("the project's Postgres reports ssl = %q through the router, want on", ssl)
			}
			return
		}
		lastErr = err
		if time.Now().After(deadline) {
			t.Fatalf("connecting to %s through the router: %v", engine.DatabaseHost(ref), lastErr)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("connecting to %s through the router: %v", engine.DatabaseHost(ref), ctx.Err())
		case <-time.After(5 * time.Second):
		}
	}
}

// sslSetting reads the ssl setting of one connection.
func sslSetting(ctx context.Context, connString string) (string, error) {
	conn, err := pgx.Connect(ctx, connString)
	if err != nil {
		return "", err
	}
	defer conn.Close(ctx)

	var ssl string
	if err := conn.QueryRow(ctx, "select current_setting('ssl')").Scan(&ssl); err != nil {
		return "", err
	}
	return ssl, nil
}

// lastRevision is the number of the project's last Helm release revision.
func lastRevision(t *testing.T, engine *Engine, ref string) int {
	t.Helper()

	actions, err := engine.actionConfig(ref)
	if err != nil {
		t.Fatalf("actionConfig: %v", err)
	}
	last, err := actions.Releases.Last(ref)
	if err != nil {
		t.Fatalf("read the release of %s: %v", ref, err)
	}
	accessor, err := release.NewAccessor(last)
	if err != nil {
		t.Fatalf("read the release of %s: %v", ref, err)
	}
	return accessor.Version()
}

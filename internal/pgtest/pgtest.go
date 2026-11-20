// Package pgtest runs a Postgres container for the platform store's tests: one
// container per test binary, one fresh database per test, removed at the end.
package pgtest

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// ImageEnv names the pinned image. It is read from deploy/versions.env, the
// only place a version is written, unless the environment overrides it.
const ImageEnv = "PLATFORM_POSTGRES_IMAGE"

// password is the superuser password of the throwaway container. It never
// leaves localhost.
const password = "sibilla-pgtest"

// containerPrefix marks what this package creates, so a stray container is
// recognisable and nothing else is touched.
const containerPrefix = "sibilla-pgtest-"

// Postgres is a running throwaway container.
type Postgres struct {
	image string
	name  string
	port  string
	mu    sync.Mutex
	count int
}

var (
	instance *Postgres
	startErr error
	once     sync.Once
)

// Main runs a package's tests against one container. A test package calls it
// from TestMain: os.Exit(pgtest.Main(m)).
func Main(m *testing.M) int {
	// Each test asks for a database itself, so a container that does not start
	// fails the test that needed it, with the reason.
	if pg, err := Start(context.Background()); err == nil {
		defer pg.Stop()
	}
	return m.Run()
}

// Start brings up the container, or returns the one this binary already has.
// The error it returns names Docker when Docker is the problem.
func Start(ctx context.Context) (*Postgres, error) {
	once.Do(func() {
		instance, startErr = start(ctx)
	})
	return instance, startErr
}

func start(ctx context.Context) (*Postgres, error) {
	image, err := image()
	if err != nil {
		return nil, err
	}
	if err := checkDocker(ctx); err != nil {
		return nil, err
	}

	name := containerPrefix + randomSuffix()
	// A fixed container port on a random host port: two test binaries on the
	// same machine do not collide, and the port is free by construction.
	run := exec.CommandContext(ctx, "docker", "run", "--detach", "--rm",
		"--name", name,
		"--publish", "127.0.0.1::5432",
		"--env", "POSTGRES_PASSWORD="+password,
		image)
	if output, err := run.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("pgtest: start the Postgres container %s from %s: %w: %s",
			name, image, err, strings.TrimSpace(string(output)))
	}

	pg := &Postgres{image: image, name: name}
	port, err := pg.publishedPort(ctx)
	if err != nil {
		pg.Stop()
		return nil, err
	}
	pg.port = port
	if err := pg.waitReady(ctx); err != nil {
		pg.Stop()
		return nil, err
	}
	return pg, nil
}

// Stop removes the container. Calling it twice is harmless.
func (p *Postgres) Stop() {
	if p == nil || p.name == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, "docker", "rm", "--force", "--volumes", p.name).Run()
}

// URL is the connection string of the container's maintenance database.
func (p *Postgres) URL() string {
	return fmt.Sprintf("postgres://postgres:%s@127.0.0.1:%s/postgres?sslmode=disable", password, p.port)
}

// New creates a fresh database for one test and returns its connection string.
// Each call gets a new database, so parallel tests share nothing but the
// container.
func New(t *testing.T) string {
	t.Helper()

	pg, err := Start(context.Background())
	if err != nil {
		t.Fatalf("%v", err)
	}
	url, err := pg.newDatabase()
	if err != nil {
		t.Fatalf("%v", err)
	}
	return url
}

func (p *Postgres) newDatabase() (string, error) {
	p.mu.Lock()
	p.count++
	name := fmt.Sprintf("sibilla_test_%d_%s", p.count, randomSuffix())
	p.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	conn, err := pgx.Connect(ctx, p.URL())
	if err != nil {
		return "", fmt.Errorf("connect to the Postgres container %s: %w", p.name, err)
	}
	defer func() { _ = conn.Close(ctx) }()

	if _, err := conn.Exec(ctx, "create database "+name); err != nil {
		return "", fmt.Errorf("create database %s in %s: %w", name, p.name, err)
	}
	return fmt.Sprintf("postgres://postgres:%s@127.0.0.1:%s/%s?sslmode=disable", password, p.port, name), nil
}

func (p *Postgres) publishedPort(ctx context.Context) (string, error) {
	deadline := time.Now().Add(30 * time.Second)
	var lastErr error
	for {
		out, err := exec.CommandContext(ctx, "docker", "port", p.name, "5432/tcp").Output()
		if err == nil {
			address := strings.TrimSpace(strings.Split(strings.TrimSpace(string(out)), "\n")[0])
			if _, port, splitErr := net.SplitHostPort(address); splitErr == nil && port != "" {
				return port, nil
			}
			lastErr = fmt.Errorf("unexpected output %q", address)
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("pgtest: the Postgres container %s published no port: %w", p.name, lastErr)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// waitReady waits until the container answers a query. A fresh container starts,
// restarts once while it initialises and only then keeps the connection.
func (p *Postgres) waitReady(ctx context.Context) error {
	deadline := time.Now().Add(90 * time.Second)
	var lastErr error
	for {
		attempt, cancel := context.WithTimeout(ctx, 5*time.Second)
		conn, err := pgx.Connect(attempt, p.URL())
		if err == nil {
			err = conn.Ping(attempt)
			_ = conn.Close(attempt)
		}
		cancel()
		if err == nil {
			return nil
		}
		lastErr = err

		if time.Now().After(deadline) {
			return fmt.Errorf("pgtest: the Postgres container %s (image %s) did not accept connections within 90s: %w",
				p.name, p.image, lastErr)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// checkDocker fails fast, and names Docker, when the daemon is not reachable. A
// silent timeout later would look like a slow database instead.
func checkDocker(ctx context.Context) error {
	probe, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	cmd := exec.CommandContext(probe, "docker", "version", "--format", "{{.Server.Version}}")
	output, err := cmd.CombinedOutput()
	host := os.Getenv("DOCKER_HOST")
	if err != nil {
		if errors.Is(probe.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("pgtest: Docker did not answer within 15s; the store tests need a running Docker daemon (DOCKER_HOST=%q)", host)
		}
		return fmt.Errorf("pgtest: Docker is not reachable; the store tests need a running Docker daemon (DOCKER_HOST=%q): %w: %s",
			host, err, strings.TrimSpace(string(output)))
	}
	if strings.TrimSpace(string(output)) == "" {
		return fmt.Errorf("pgtest: Docker answered without a server version; the store tests need a running Docker daemon (DOCKER_HOST=%q)", host)
	}
	return nil
}

// image reads the pinned tag from deploy/versions.env, found by walking up from
// the test's working directory.
func image() (string, error) {
	if fromEnv := os.Getenv(ImageEnv); fromEnv != "" {
		return fromEnv, nil
	}

	dir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("pgtest: find deploy/versions.env: %w", err)
	}
	for {
		path := filepath.Join(dir, "deploy", "versions.env")
		if contents, err := os.ReadFile(path); err == nil {
			if value := valueOf(string(contents), ImageEnv); value != "" {
				return value, nil
			}
			return "", fmt.Errorf("pgtest: %s does not set %s", path, ImageEnv)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("pgtest: deploy/versions.env not found above %s: %s must be pinned there", dir, ImageEnv)
		}
		dir = parent
	}
}

// valueOf reads a KEY=value line, stripping the quotes a shell would.
func valueOf(contents, key string) string {
	for _, line := range strings.Split(contents, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") {
			continue
		}
		name, value, found := strings.Cut(line, "=")
		if !found || strings.TrimSpace(name) != key {
			continue
		}
		return strings.Trim(strings.TrimSpace(value), `"'`)
	}
	return ""
}

// randomSuffix is a short suffix for container and database names.
func randomSuffix() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	var buf [5]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	out := make([]byte, len(buf))
	for i, b := range buf {
		out[i] = alphabet[int(b)%len(alphabet)]
	}
	return string(out)
}

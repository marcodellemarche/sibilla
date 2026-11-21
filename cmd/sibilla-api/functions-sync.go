package main

// functions-sync: the subcommand a project's Edge Runtime pod runs next to the runtime.
// It polls the platform API with the project's sync token and keeps a local copy of
// the project's functions and secrets for the main service to serve.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/andybalholm/brotli"
)

// syncInterval is how often the sidecar polls. The platform promises a deploy
// is live within seconds of the API storing it; two of them cover it.
const syncInterval = 2 * time.Second

// SyncTokenEnv names the sync token in the sidecar's environment; the pod
// fills it from the sibilla-sync Secret.
const SyncTokenEnv = "SIBILLA_SYNC_TOKEN"

// FunctionsRootEnv names the directory the sidecar writes and the main service
// reads. Nothing else in the pod owns it.
const FunctionsRootEnv = "SIBILLA_FUNCTIONS_ROOT"

// runFunctionsSync is the entry point of the subcommand: it reads the
// environment, runs a first sync, then polls until the pod goes away.
func runFunctionsSync(args []string) {
	log.SetFlags(log.LstdFlags | log.LUTC)

	apiURL := os.Getenv("SIBILLA_API_URL")
	if apiURL == "" {
		apiURL = "http://sibilla-api.sibilla-system.svc"
	}
	root := os.Getenv(FunctionsRootEnv)
	if root == "" {
		root = "/var/lib/sibilla/functions"
	}
	// --interval is how often to poll; the tests drive sync() directly.
	interval := syncInterval
	for i, arg := range args {
		if arg == "--interval" && i+1 < len(args) {
			if parsed, err := time.ParseDuration(args[i+1]); err == nil {
				interval = parsed
			}
		}
	}
	token := os.Getenv(SyncTokenEnv)
	if token == "" {
		log.Fatalf("functions-sync: %s is required", SyncTokenEnv)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ref := os.Getenv("SIBILLA_PROJECT_REF")
	if ref == "" {
		log.Fatalf("functions-sync: SIBILLA_PROJECT_REF is required, so the sidecar knows which project it serves")
	}
	s := &functionsSyncer{
		api:      apiURL,
		ref:      ref,
		token:    token,
		root:     root,
		interval: interval,
	}
	if err := s.loop(ctx); err != nil && !errors.Is(err, context.Canceled) {
		log.Fatalf("functions-sync: %v", err)
	}
}

// functionsSyncer polls until ctx ends. One failed poll keeps what is on disk:
// an API down for a while takes nothing away from callers.
type functionsSyncer struct {
	api      string
	ref      string
	token    string
	root     string
	interval time.Duration
	client   *http.Client
}

// currentRevision reads the revision of what is on disk, empty when nothing
// has ever been synced.
func (s *functionsSyncer) currentRevision() string {
	data, err := os.ReadFile(filepath.Join(s.root, currentDir, manifestFile))
	if err != nil {
		return ""
	}
	var answer syncAnswer
	if json.Unmarshal(data, &answer) != nil {
		return ""
	}
	return answer.Revision
}

// switchCurrent makes a sync answer become what the runtime serves, in one
// step: the manifest is written aside and renamed over the old one, so a
// reader sees either the old manifest or the new one, never half of one.
func (s *functionsSyncer) switchCurrent(answer syncAnswer) error {
	for i := range answer.Functions {
		answer.Functions[i].Dir = s.dirOf(answer.Functions[i])
	}
	body, err := json.Marshal(manifest{
		Revision:        answer.Revision,
		Functions:       answer.Functions,
		Secrets:         answer.Secrets,
		SecretsRevision: answer.SecretsRevision,
	})
	if err != nil {
		return err
	}
	current := filepath.Join(s.root, currentDir)
	if err := os.MkdirAll(current, 0o755); err != nil {
		return err
	}
	manifestPath := filepath.Join(current, manifestFile)
	staged := manifestPath + ".next"
	if err := writeFileSynced(staged, body); err != nil {
		return err
	}
	if err := os.Rename(staged, manifestPath); err != nil {
		return err
	}
	// The runtime resolves each function's directory against the manifest, so
	// the data directories a manifest names have to be there before it lands.
	return syncDir(current)
}

// currentDir and manifestFile are what the main service reads.
const (
	currentDir   = "current"
	manifestFile = "manifest.json"
)

// manifest is the file the main service reads: an answer with the functions'
// directories filled in.
type manifest struct {
	Revision        string              `json:"revision"`
	Functions       []syncFunctionEntry `json:"functions"`
	Secrets         map[string]string   `json:"secrets"`
	SecretsRevision string              `json:"secrets_revision"`
}

// syncDir fsyncs a directory, so a rename inside it survives a crash.
func syncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	if err := dir.Sync(); err != nil {
		_ = dir.Close()
		return err
	}
	return dir.Close()
}

func writeFileSynced(path string, body []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, body, 0o644); err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func (s *functionsSyncer) loop(ctx context.Context) error {
	log.Printf("functions-sync: keeping %s from %s", s.root, s.api)
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		if err := s.sync(ctx); err != nil {
			log.Printf("functions-sync: %v", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (s *functionsSyncer) sync(ctx context.Context) error {
	answer, err := s.fetchAnswer(ctx, s.currentRevision())
	if err != nil {
		return err
	}
	if answer.Unchanged {
		return nil
	}
	if err := s.store(ctx, answer); err != nil {
		return err
	}
	if err := s.switchCurrent(answer); err != nil {
		return err
	}
	return s.sweep(answer)
}

// fetchAnswer polls the API. The current revision goes in a header, and an
// answer that says unchanged means the disk copy is what the API would send.
func (s *functionsSyncer) fetchAnswer(ctx context.Context, revision string) (syncAnswer, error) {
	// The ref travels as a query parameter: the route is one fixed path for
	// every project, so the running API version and the sidecar's never have
	// to agree on the path shape.
	request, err := http.NewRequestWithContext(ctx, http.MethodGet,
		s.api+"/internal/functions-sync?ref="+url.QueryEscape(s.ref), nil)
	if err != nil {
		return syncAnswer{}, err
	}
	request.Header.Set("Authorization", "Bearer "+s.token)
	if revision != "" {
		request.Header.Set("X-Sibilla-Revision", revision)
	}
	if s.client == nil {
		s.client = &http.Client{Timeout: 30 * time.Second}
	}
	response, err := s.client.Do(request)
	if err != nil {
		return syncAnswer{}, fmt.Errorf("poll the platform API: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return syncAnswer{}, fmt.Errorf("the platform API answered %d", response.StatusCode)
	}
	var answer syncAnswer
	if err := json.NewDecoder(io.LimitReader(response.Body, maxSyncAnswer)).Decode(&answer); err != nil {
		return syncAnswer{}, fmt.Errorf("read the sync answer: %w", err)
	}
	return answer, nil
}

// maxSyncAnswer bounds one sync answer. It holds every source file of every
// function, so it is the upload limit the routes already apply per deploy,
// with room for a project with many functions.
const maxSyncAnswer = 64 << 20

// fetchBody downloads one function's eszip through the body route.
func (s *functionsSyncer) fetchBody(ctx context.Context, slug string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet,
		s.api+"/internal/functions-sync/"+url.PathEscape(slug)+"/body?ref="+url.QueryEscape(s.ref), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+s.token)
	if s.client == nil {
		s.client = &http.Client{Timeout: 30 * time.Second}
	}
	response, err := s.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("download the body of %s: %w", slug, err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the body of %s answered %d", slug, response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxFunctionUpload+1))
	if err != nil {
		return nil, fmt.Errorf("read the body of %s: %w", slug, err)
	}
	if len(body) > maxFunctionUpload {
		return nil, fmt.Errorf("the body of %s is over the limit", slug)
	}
	return body, nil
}

// store writes a whole answer to disk: every function's code in a directory
// named after its version, so the manifest can point at complete code only.
// A failed store leaves the previous manifest pointing at what it named.
func (s *functionsSyncer) store(ctx context.Context, answer syncAnswer) error {
	for _, fn := range answer.Functions {
		if err := s.storeFunction(ctx, fn); err != nil {
			return err
		}
	}
	return nil
}

// sweep removes the version directories no manifest names. Old workers keep
// running from memory; only the bytes go. It runs after the switch, so the
// directories the previous manifest named are never gone while it names them.
func (s *functionsSyncer) sweep(answer syncAnswer) error {
	keep := make([]string, 0, len(answer.Functions))
	for _, fn := range answer.Functions {
		keep = append(keep, versionDir(fn.Slug, fn.Version))
	}
	dataDir := filepath.Join(s.root, "data")
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if !slices.Contains(keep, "data/"+entry.Name()) {
			if err := os.RemoveAll(filepath.Join(dataDir, entry.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// versionDir is the directory one version of one function lives in.
func versionDir(slug string, version int) string {
	return fmt.Sprintf("data/%s-%d", slug, version)
}

// dirOf is where the runtime finds one function's code inside the version
// directory: an eszip at its root, the function's own directory in the
// workdir-relative layout the CLI uploaded for sources.
func (s *functionsSyncer) dirOf(fn syncFunctionEntry) string {
	if fn.Mode != "sources" {
		return versionDir(fn.Slug, fn.Version)
	}
	// The entrypoint is the upload's workdir-relative path: the fn directory
	// is its parent joined under the version dir's root.
	entry := filepath.ToSlash(filepath.Clean(strings.TrimPrefix(fn.Entrypoint, "/")))
	dir, _ := path.Split(entry)
	return path.Join(versionDir(fn.Slug, fn.Version), path.Clean(dir))
}

// storeFunction writes one function's code into a staging directory and
// renames it into place, so the runtime never reads a half-written version:
// a manifest names the directory only after every file is in it.
func (s *functionsSyncer) storeFunction(ctx context.Context, fn syncFunctionEntry) error {
	dir := filepath.Join(s.root, versionDir(fn.Slug, fn.Version))
	// A rename is how a version directory ever appears, so one that exists is
	// complete: a `secrets set` moves the revision but does not make every
	// function's bytes download again.
	if _, err := os.Stat(dir); err == nil {
		return nil
	}
	staging := dir + ".next"

	// The EZBR wrapper the CLI uploads is the API's stored form; the runtime
	// wants the plain eszip, so the brotli layer is removed here.
	if fn.Mode == "eszip" {
		body, err := s.fetchBody(ctx, fn.Slug)
		if err != nil {
			return err
		}
		if got := sha256Hex(body); got != fn.EzbrSha256 {
			return fmt.Errorf("the body of %s hashed %s, want %s", fn.Slug, got, fn.EzbrSha256)
		}
		eszip, err := unEZBR(body)
		if err != nil {
			return fmt.Errorf("the body of %s: %w", fn.Slug, err)
		}
		if err := os.MkdirAll(staging, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(staging, "body.eszip"), eszip, 0o644); err != nil {
			return err
		}
	} else {
		// Sources: the CLI uploads its workdir-relative tree, so the worker's
		// servicePath is the function's own directory inside it, the layout
		// its imports (a sibling, a ../_shared) were written against.
		if err := os.MkdirAll(staging, 0o755); err != nil {
			return err
		}
		for _, file := range fn.Files {
			cleaned, ok := cleanSyncFilePath(file.Path)
			if !ok {
				return fmt.Errorf("the file %q of %s is not a local path", file.Path, fn.Slug)
			}
			// The JSON carries the file bytes base64; encoding/json decodes a
			// []byte field straight from them.
			if got := sha256Hex(file.Body); got != file.Sha256 {
				return fmt.Errorf("the file %q of %s hashed %s, want %s", file.Path, fn.Slug, got, file.Sha256)
			}
			target := filepath.Join(staging, cleaned)
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(target, file.Body, 0o644); err != nil {
				return err
			}
		}
	}

	if err := syncDir(staging); err != nil {
		return err
	}
	// Another sync of the same version may have landed first; both hold the
	// same bytes, so either name winning is correct.
	_ = os.Rename(staging, dir)
	return syncDir(filepath.Dir(dir))
}

// cleanSyncFilePath is the stored, cleaned form of an uploaded path, the same
// rule the upload route applied before storing it.
func cleanSyncFilePath(name string) (string, bool) {
	cleaned, message := cleanFunctionFilePath(name)
	if message != "" {
		return "", false
	}
	return cleaned, true
}

// maxEszipSize bounds what unEZBR writes: the upload limit already bounds
// the compressed body, but a small brotli stream can inflate to anything.
const maxEszipSize = 4 * maxFunctionUpload

// unEZBR removes the CLI's wrapper from a bundle: the four bytes EZBR followed
// by a brotli stream, and inside it the plain eszip the runtime serves.
func unEZBR(body []byte) ([]byte, error) {
	if !bytes.HasPrefix(body, []byte("EZBR")) {
		return nil, errors.New("the body does not start with EZBR")
	}
	eszip, err := io.ReadAll(io.LimitReader(brotli.NewReader(bytes.NewReader(body[len("EZBR"):])), maxEszipSize+1))
	if err != nil {
		return nil, fmt.Errorf("brotli: %w", err)
	}
	if len(eszip) > maxEszipSize {
		return nil, fmt.Errorf("the decompressed body is over %d bytes", maxEszipSize)
	}
	if !bytes.HasPrefix(eszip, []byte("ESZI")) {
		return nil, errors.New("the decompressed body is not an eszip")
	}
	return eszip, nil
}

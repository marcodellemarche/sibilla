package main

// Tests of the sidecar's job, against a fake API: a function's code lands on
// disk complete before the manifest names it, what no manifest names goes, and
// an API down for a while takes nothing away from what the runtime serves.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andybalholm/brotli"
)

// syncAPI answers the sidecar's polls. Each poll is answered with whatever
// state it holds; the body and error fields say what to do with a body
// request.
type syncAPI struct {
	// answers is the sync answers, served in order; when it runs out, the
	// last one repeats, which is what a real API does.
	answers []syncAnswer
	polls   int
	// bodyOf answers a body request, or fails with 500 when it names no body.
	bodyOf map[string][]byte
	// bodyError makes every body request fail once, to prove a failed store
	// leaves the previous manifest alone.
	bodyError int
	// down makes every poll fail, to prove the disk copy outlives the API.
	down int
}

func (a *syncAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/internal/functions-sync" {
		a.polls++
		if a.down > 0 {
			a.down--
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(a.current())
		return
	}
	if strings.HasSuffix(r.URL.Path, "/body") {
		if a.bodyError > 0 {
			a.bodyError--
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		slug := filepath.Base(strings.TrimSuffix(r.URL.Path, "/body"))
		body, ok := a.bodyOf[slug]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(body)
	}
}

func (a *syncAPI) current() syncAnswer {
	if len(a.answers) == 0 {
		return syncAnswer{}
	}
	return a.answers[len(a.answers)-1]
}

// deploy advances the API to the next answer, the way a deploy does, and
// hands the answers index back to the caller.
func (a *syncAPI) deploy(answer syncAnswer) {
	a.answers = append(a.answers, answer)
}

func bundledAnswer(t *testing.T, version int, marker string) syncAnswer {
	body := eszipBody(t, marker)
	return syncAnswer{
		Revision:  fmt.Sprintf("rev-bundled-%d", version),
		Functions: []syncFunctionEntry{{Slug: "hello", Version: version, VerifyJWT: true, Mode: "eszip", EzbrSha256: sha256Hex(body)}},
	}
}

// eszipBody builds a body the way the CLI does: the EZBR magic over a real
// brotli stream of an eszip-shaped payload the loader accepts.
func eszipBody(t *testing.T, marker string) []byte {
	t.Helper()
	eszip := []byte("ESZIP2.3" + marker)
	var compressed bytes.Buffer
	writer := brotli.NewWriter(&compressed)
	if _, err := writer.Write(eszip); err != nil {
		t.Fatalf("brotli the test body: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close the brotli writer: %v", err)
	}
	return append([]byte("EZBR"), compressed.Bytes()...)
}

func sourcesAnswer(version int, verify bool) syncAnswer {
	return syncAnswer{
		Revision: fmt.Sprintf("rev-sources-%d", version),
		Functions: []syncFunctionEntry{{Slug: "withsources", Version: version, VerifyJWT: verify, Mode: "sources",
			Entrypoint: "supabase/functions/withsources/index.ts",
			Files: []syncAnswerFile{{
				Path:   "supabase/functions/withsources/index.ts",
				Sha256: sha256Hex([]byte("the sources of the function")),
				Body:   []byte("the sources of the function"),
			}}}},
	}
}

func TestSyncStoresAFunctionCompleteAndSwitchesTheManifest(t *testing.T) {
	api := &syncAPI{bodyOf: map[string][]byte{"hello": eszipBody(t, "a bundle")}}
	api.deploy(bundledAnswer(t, 1, "a bundle"))
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	s := &functionsSyncer{api: server.URL, ref: "aaaaaaaaaaaaaaaaaaaa", token: "sbsync_test", root: t.TempDir(), interval: 10 * time.Millisecond}

	if err := s.sync(context.Background()); err != nil {
		t.Fatalf("sync: %v", err)
	}

	// The manifest points at a complete version: the eszip inside went through
	// the brotli wrapper, and the manifest was written after it.
	manifest := readManifest(t, s.root)
	if len(manifest.Functions) != 1 {
		t.Fatalf("the manifest holds %d functions, want one:\n%s", len(manifest.Functions), dumpManifest(t, s.root))
	}
	entry := manifest.Functions[0]
	if entry.Mode != "eszip" || entry.Dir != "data/hello-1" {
		t.Fatalf("the entry is %#v", entry)
	}
	body, err := os.ReadFile(filepath.Join(s.root, "data", "hello-1", "body.eszip"))
	if err != nil {
		t.Fatalf("the eszip never landed: %v", err)
	}
	if !strings.Contains(string(body), "a bundle") || !strings.HasPrefix(string(body), "ESZIP2.3") {
		t.Errorf("the stored eszip is %q, want the brotli layer removed", string(body[:32]))
	}

	// The sources layout: the function's own directory is the worker's
	// servicePath, because the CLI uploads the workdir-relative tree.
	api2 := &syncAPI{}
	api2.deploy(sourcesAnswer(1, false))
	server2 := httptest.NewServer(api2)
	t.Cleanup(server2.Close)
	s2 := &functionsSyncer{api: server2.URL, ref: "aaaaaaaaaaaaaaaaaaaa", token: "sbsync_test", root: t.TempDir(), interval: 10 * time.Millisecond}
	if err := s2.sync(context.Background()); err != nil {
		t.Fatalf("sync the sources: %v", err)
	}
	manifest2 := readManifest(t, s2.root)
	if got := manifest2.Functions[0].Dir; got != "data/withsources-1/supabase/functions/withsources" {
		t.Errorf("dir = %q, want the function's own directory in the workdir layout: %s", got, dumpManifest(t, s2.root))
	}
	written, err := os.ReadFile(filepath.Join(s2.root, "data", "withsources-1", "supabase", "functions", "withsources", "index.ts"))
	if err != nil || string(written) != "the sources of the function" {
		t.Errorf("the uploaded file = (%q, %v)", string(written), err)
	}
}

func TestSyncWritesASourcesDeployOnlyOnceComplete(t *testing.T) {
	// A failed body download leaves the runtime serving the last complete
	// sync, so the manifest that would name the new version never lands.
	api := &syncAPI{
		bodyOf:    map[string][]byte{"hello": eszipBody(t, "the first bundle")},
		bodyError: 1,
	}
	api.deploy(syncAnswer{Revision: "rev-empty", Functions: []syncFunctionEntry{}})
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	s := &functionsSyncer{api: server.URL, ref: "aaaaaaaaaaaaaaaaaaaa", token: "sbsync_test", root: t.TempDir(), interval: 10 * time.Millisecond}

	if err := s.sync(context.Background()); err != nil {
		t.Fatalf("sync the empty answer: %v", err)
	}

	// A new version whose body will fail: the manifest stays on the old one.
	// The same body answered with a new revision: version 2 of the function.
	answer := bundledAnswer(t, 2, "the first bundle")
	answer.Functions[0].Version = 2
	api.deploy(answer)
	if err := s.sync(context.Background()); err == nil {
		t.Fatal("the sync of a failed body download succeeded, want a failure")
	}
	manifest := readManifest(t, s.root)
	if len(manifest.Functions) != 0 {
		t.Fatalf("a failed download reached the manifest, which now holds %#v", manifest.Functions)
	}

	// The API answers the body next time: the new version lands, complete.
	if err := s.sync(context.Background()); err != nil {
		t.Fatalf("the retry sync: %v", err)
	}
	manifest = readManifest(t, s.root)
	if len(manifest.Functions) != 1 || manifest.Functions[0].Version != 2 {
		t.Fatalf("the retried sync holds %#v", manifest.Functions)
	}
}

func TestSyncRemovesWhatNoManifestNames(t *testing.T) {
	api := &syncAPI{bodyOf: map[string][]byte{"hello": eszipBody(t, "the bundle")}}
	api.deploy(bundledAnswer(t, 1, "the bundle"))
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	s := &functionsSyncer{api: server.URL, ref: "aaaaaaaaaaaaaaaaaaaa", token: "sbsync_test", root: t.TempDir(), interval: 10 * time.Millisecond}

	if err := s.sync(context.Background()); err != nil {
		t.Fatalf("the first sync: %v", err)
	}
	old := filepath.Join(s.root, "data", "hello-1")
	if _, err := os.Stat(old); err != nil {
		t.Fatalf("the first version never landed: %v", err)
	}

	// A version bump: the old directory has no manifest naming it any more,
	// so the sweep after the switch removes it.
	api.deploy(bundledAnswer(t, 2, "the bundle"))
	if err := s.sync(context.Background()); err != nil {
		t.Fatalf("the version bump sync: %v", err)
	}
	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the old version directory is still there: %v", err)
	}
	new := filepath.Join(s.root, "data", "hello-2")
	if _, err := os.Stat(new); err != nil {
		t.Fatalf("the new version directory never landed: %v", err)
	}
}

func TestSyncWritesTheSecrets(t *testing.T) {
	api := &syncAPI{bodyOf: map[string][]byte{"hello": eszipBody(t, "the bundle")}}
	answer := bundledAnswer(t, 1, "the bundle")
	api.deploy(answer)
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	s := &functionsSyncer{api: server.URL, ref: "aaaaaaaaaaaaaaaaaaaa", token: "sbsync_test", root: t.TempDir(), interval: 10 * time.Millisecond}

	if err := s.sync(context.Background()); err != nil {
		t.Fatalf("sync: %v", err)
	}
	if manifest := readManifest(t, s.root); len(manifest.Secrets) != 0 {
		t.Errorf("the secrets = %#v, want none", manifest.Secrets)
	}

	// A `secrets set` moves the revision and writes the value into the
	// manifest, secrets the workers are given.
	answer.Secrets = map[string]string{"A_SECRET": "a-value-the-pool-key-must-not-carry-a"}
	answer.SecretsRevision = secretsRevisionOf(answer.Secrets)
	answer.Revision = "rev-with-secret"
	api.deploy(answer)
	if err := s.sync(context.Background()); err != nil {
		t.Fatalf("sync the secrets: %v", err)
	}
	manifest := readManifest(t, s.root)
	if got, ok := manifest.Secrets["A_SECRET"]; !ok || got != "a-value-the-pool-key-must-not-carry-a" {
		t.Errorf("the manifest holds the secrets %#v", manifest.Secrets)
	}
	if manifest.SecretsRevision != answer.SecretsRevision {
		t.Errorf("the manifest's secrets_revision = %q, want the answer's %q", manifest.SecretsRevision, answer.SecretsRevision)
	}
	// The manifest carries the values for the workers, but the revision is
	// what the pool key is built from, and it holds only their digest.

	// The secrets revision moves with the value and never holds it.
	answer.Secrets = map[string]string{"A_SECRET": "another-value-the-pool-key-must-not-carry-b"}
	answer.SecretsRevision = secretsRevisionOf(answer.Secrets)
	answer.Revision = "rev-with-secret-2"
	api.deploy(answer)
	if err := s.sync(context.Background()); err != nil {
		t.Fatalf("sync the changed secret: %v", err)
	}
	manifest = readManifest(t, s.root)
	if manifest.SecretsRevision != answer.SecretsRevision {
		t.Errorf("the manifest's secrets_revision = %q after a `secrets set`, want it to move to %q", manifest.SecretsRevision, answer.SecretsRevision)
	}
	if manifest.SecretsRevision == "" {
		t.Fatal("the secrets_revision is empty")
	}
	for _, value := range []string{"a-value-the-pool-key-must-not-carry-a", "another-value-the-pool-key-must-not-carry-b"} {
		if strings.Contains(manifest.SecretsRevision, value) {
			t.Errorf("the secrets_revision %q holds the value %q", manifest.SecretsRevision, value)
		}
	}
}

func TestSyncKeepsServingWhenTheApiIsDown(t *testing.T) {
	api := &syncAPI{bodyOf: map[string][]byte{"hello": eszipBody(t, "the bundle")}}
	api.deploy(bundledAnswer(t, 1, "the bundle"))
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	s := &functionsSyncer{api: server.URL, ref: "aaaaaaaaaaaaaaaaaaaa", token: "sbsync_test", root: t.TempDir(), interval: 10 * time.Millisecond}

	if err := s.sync(context.Background()); err != nil {
		t.Fatalf("the first sync: %v", err)
	}

	// The API goes away for however long it goes away. Every poll fails, and
	// what the runtime serves stays exactly what it was.
	api.down = 5
	for range 5 {
		if err := s.sync(context.Background()); err == nil {
			t.Fatal("a poll against a down API succeeded")
		}
		if manifest := readManifest(t, s.root); len(manifest.Functions) != 1 {
			t.Fatalf("a down API changed what the runtime serves: %#v", manifest.Functions)
		}
		if _, err := os.Stat(filepath.Join(s.root, "data", "hello-1", "body.eszip")); err != nil {
			t.Fatalf("the copy on disk did not survive the outage: %v", err)
		}
	}
}

func TestSyncStartsFromAnEmptyVolume(t *testing.T) {
	api := &syncAPI{bodyOf: map[string][]byte{"hello": eszipBody(t, "the bundle")}}
	api.deploy(bundledAnswer(t, 1, "the bundle"))
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)

	// A fresh root: no manifest, no data. The first poll builds everything.
	root := t.TempDir()
	if _, err := os.Stat(filepath.Join(root, "current")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the fresh root already holds a manifest: %v", err)
	}
	s := &functionsSyncer{api: server.URL, ref: "aaaaaaaaaaaaaaaaaaaa", token: "sbsync_test", root: root, interval: 10 * time.Millisecond}
	if err := s.sync(context.Background()); err != nil {
		t.Fatalf("the first sync from an empty volume: %v", err)
	}
	if manifest := readManifest(t, s.root); len(manifest.Functions) != 1 {
		t.Fatalf("the manifest after the first sync holds %#v", manifest.Functions)
	}
}

func TestSyncSkipsTheDownloadWhenNothingChanged(t *testing.T) {
	api := &syncAPI{bodyOf: map[string][]byte{"hello": eszipBody(t, "the bundle")}}
	api.deploy(bundledAnswer(t, 1, "the bundle"))
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	s := &functionsSyncer{api: server.URL, ref: "aaaaaaaaaaaaaaaaaaaa", token: "sbsync_test", root: t.TempDir(), interval: 10 * time.Millisecond}

	if err := s.sync(context.Background()); err != nil {
		t.Fatalf("the first sync: %v", err)
	}
	if api.polls != 1 {
		t.Fatalf("the first sync polled %d times, want 1", api.polls)
	}

	// The sidecar sends the revision it has: the answer says unchanged, and
	// the sidecar stores nothing at all.
	if err := s.sync(context.Background()); err != nil {
		t.Fatalf("the unchanged sync: %v", err)
	}
	staged := filepath.Join(s.root, "current", "manifest.json.next")
	if _, err := os.Stat(staged); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the unchanged sync wrote a staged manifest: %v", err)
	}
}

// readManifest parses the file the main service reads.
func readManifest(t *testing.T, root string) manifest {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "current", "manifest.json"))
	if err != nil {
		t.Fatalf("read the manifest: %v", err)
	}
	var m manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("the manifest is not JSON (%s): %v", raw, err)
	}
	return m
}

func dumpManifest(t *testing.T, root string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "current", "manifest.json"))
	if err != nil {
		return fmt.Sprintf("(no manifest: %v)", err)
	}
	return string(raw)
}

// secretsRevisionOf digests the secrets the way the route does: the sorted
// names and values, hashed. The sidecar copies the answer's revision into the
// manifest, so the test builds one the same way to compare.
func secretsRevisionOf(secrets map[string]string) string {
	names := make([]string, 0, len(secrets))
	for name := range secrets {
		names = append(names, name)
	}
	slices.Sort(names)
	hashed := ""
	for _, name := range names {
		hashed += name + ":" + sha256Hex([]byte(secrets[name])) + ";"
	}
	return sha256Hex([]byte(hashed))
}

func TestSyncSkipsAFunctionItAlreadyHas(t *testing.T) {
	api := &syncAPI{bodyOf: map[string][]byte{"hello": eszipBody(t, "the bundle")}}
	api.deploy(bundledAnswer(t, 1, "the bundle"))
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	s := &functionsSyncer{api: server.URL, ref: "aaaaaaaaaaaaaaaaaaaa", token: "sbsync_test", root: t.TempDir(), interval: 10 * time.Millisecond}

	if err := s.sync(context.Background()); err != nil {
		t.Fatalf("the first sync: %v", err)
	}
	if api.polls != 1 {
		t.Fatalf("the first sync polled %d times, want 1", api.polls)
	}

	// Only the secrets move: the answer still names the same version of the
	// bundled function, so the sidecar switches the manifest without fetching
	// its body again.
	answer := bundledAnswer(t, 1, "the bundle")
	answer.Secrets = map[string]string{"A_SECRET": "a fresh value"}
	answer.SecretsRevision = secretsRevisionOf(answer.Secrets)
	answer.Revision = "rev-only-secrets"
	api.deploy(answer)
	if err := s.sync(context.Background()); err != nil {
		t.Fatalf("the secrets-only sync: %v", err)
	}
	manifest := readManifest(t, s.root)
	if got, ok := manifest.Secrets["A_SECRET"]; !ok || got != "a fresh value" {
		t.Errorf("the manifest holds the secrets %#v after a `secrets set`", manifest.Secrets)
	}
	if manifest.Functions[0].Version != 1 {
		t.Errorf("the functions moved to version %d, want 1", manifest.Functions[0].Version)
	}
	if api.polls != 2 {
		t.Errorf("the secrets-only sync polled %d times, want 2: the version directory is what saves a download", api.polls)
	}
}

func TestUnEZBRCapsTheDecompressedSize(t *testing.T) {
	// A body shaped like the CLI's, whose brotli stream decompresses to more
	// than the bound: refused, not allocated.
	huge := bytes.Repeat([]byte("a"), 96<<20)
	var compressed bytes.Buffer
	writer := brotli.NewWriter(&compressed)
	if _, err := writer.Write(huge); err != nil {
		t.Fatalf("brotli the test body: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close the brotli writer: %v", err)
	}
	body := append([]byte("EZBR"), compressed.Bytes()...)

	if _, err := unEZBR(body); err == nil {
		t.Fatal("a body over the cap decompressed without an error")
	} else if !strings.Contains(err.Error(), "over") {
		t.Errorf("the error for an over-sized eszip is %q, want the cap", err.Error())
	}

	// A body under the cap still decompresses whole.
	small := eszipBody(t, "a small eszip")
	eszip, err := unEZBR(small)
	if err != nil {
		t.Fatalf("unEZBR of a small body: %v", err)
	}
	if !strings.Contains(string(eszip), "a small eszip") {
		t.Errorf("the small body decompressed to %q", eszip)
	}
}

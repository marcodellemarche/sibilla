package main

// Tests of the internal route the Edge Runtime's sidecar polls: the sync
// token names its own project only, an access token is refused without a
// lookup, and a sidecar that is current gets the cheap answer saying so.

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"sibilla/internal/pgtest"
	"sibilla/internal/store"
)

// syncFixture builds one API with two healthy projects, a sync token each,
// one bundled function on the first and one sources function on the second.
type syncFixture struct {
	handler http.Handler
	store   *store.Store
	// tokens is the sync token of each project, by ref.
	tokens map[string]string
	refs   [2]string
}

func newSyncFixture(t *testing.T) *syncFixture {
	t.Helper()
	s, err := store.Open(context.Background(), pgtest.New(t))
	if err != nil {
		t.Fatalf("open the store: %v", err)
	}
	t.Cleanup(s.Close)
	handler := newAPIHandler(storeBackend{s}, newFakeEngine(), testVersions, testProjectDomain, log.New(&syncBuffer{}, "", 0))

	user, token, org := userWithOrg(t, s, "functions-sync@example.com", "functions-sync")
	f := &syncFixture{handler: handler, store: s, tokens: map[string]string{}}
	for i, name := range []string{"sync-first", "sync-second"} {
		project := healthyProjectFor(t, handler, s, token, org.Slug, name)
		plaintext, digest, err := store.NewSyncToken()
		if err != nil {
			t.Fatalf("draw a sync token: %v", err)
		}
		if _, err := s.EnsureSyncToken(context.Background(), project.Ref, digest); err != nil {
			t.Fatalf("store the sync token of %s: %v", project.Ref, err)
		}
		f.tokens[project.Ref] = plaintext
		f.refs[i] = project.Ref
	}

	actor := store.Actor{UserID: user.ID}
	bundle := bundledBody("EZBR bundle of the first project")
	if _, err := s.CreateFunctionBundle(context.Background(), actor, f.refs[0],
		store.FunctionBundle{Slug: "bundled", EntrypointPath: "supabase/functions/bundled/index.ts", Body: bundle}); err != nil {
		t.Fatalf("create the bundled function: %v", err)
	}
	off := false
	if _, err := s.DeployFunctionSources(context.Background(), actor, f.refs[1],
		store.FunctionSources{
			Slug:           "withsources",
			VerifyJWT:      &off,
			EntrypointPath: "supabase/functions/withsources/index.ts",
			Files:          map[string][]byte{"supabase/functions/withsources/index.ts": []byte("the sources of the second project")},
		}); err != nil {
		t.Fatalf("deploy the sources function: %v", err)
	}
	return f
}

// getSync polls the route as the sidecar does, with optional extras.
func getSync(t *testing.T, f *syncFixture, ref, token string, revision string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/internal/functions-sync?ref="+ref, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if revision != "" {
		req.Header.Set(syncRevisionHeader, revision)
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func TestSyncServesAProjectsFunctionsAndSecrets(t *testing.T) {
	f := newSyncFixture(t)

	rec := getSync(t, f, f.refs[0], f.tokens[f.refs[0]], "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /internal/functions-sync = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var answer syncAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode the answer: %v", err)
	}
	if answer.Unchanged {
		t.Fatalf("a first poll is never unchanged: %s", rec.Body.String())
	}
	if len(answer.Functions) != 1 {
		t.Fatalf("the answer holds %d functions, want the one bundled one: %s", len(answer.Functions), rec.Body.String())
	}
	bundled := answer.Functions[0]
	if bundled.Slug != "bundled" || bundled.Mode != "eszip" || !bundled.VerifyJWT {
		t.Fatalf("the bundled function is %#v", bundled)
	}
	if bundled.EzbrSha256 != digestOfBody(bundledBody("EZBR bundle of the first project")) {
		t.Errorf("ezbr_sha256 = %q, want the digest of the stored body", bundled.EzbrSha256)
	}

	// The other project's token sees its own function, not the first one's.
	other := getSync(t, f, f.refs[1], f.tokens[f.refs[1]], "")
	var answerB syncAnswer
	if err := json.Unmarshal(other.Body.Bytes(), &answerB); err != nil {
		t.Fatalf("decode the second answer: %v", err)
	}
	if len(answerB.Functions) != 1 || answerB.Functions[0].Slug != "withsources" {
		t.Fatalf("the second project's answer holds %#v", answerB.Functions)
	}
	sourced := answerB.Functions[0]
	if sourced.Mode != "sources" || sourced.VerifyJWT {
		t.Errorf("the sources function is %#v, want verify_jwt off and its mode", sourced)
	}
	if len(sourced.Files) != 1 || sourced.Files[0].Path != "supabase/functions/withsources/index.ts" {
		t.Errorf("the sources function carries %#v", sourced.Files)
	}
	if string(sourced.Files[0].Body) != "the sources of the second project" {
		t.Errorf("the uploaded bytes did not survive: %q", sourced.Files[0].Body)
	}
}

func TestSyncTokenScopesItsProject(t *testing.T) {
	f := newSyncFixture(t)

	// The first project's token on the second project's ref: 404, and it does
	// not say which of the two is wrong.
	crossed := getSync(t, f, f.refs[1], f.tokens[f.refs[0]], "")
	if crossed.Code != http.StatusNotFound {
		t.Fatalf("a sync token on another project's ref answered %d, want 404: %s", crossed.Code, crossed.Body.String())
	}

	// An unknown ref with a valid token is the same 404.
	unknown := getSync(t, f, "cccccccccccccccccccc", f.tokens[f.refs[0]], "")
	if unknown.Code != http.StatusNotFound {
		t.Fatalf("a sync token on an unknown ref answered %d, want 404", unknown.Code)
	}

	// A token with no bearer header at all is 401.
	missing := getSync(t, f, f.refs[0], "", "")
	if missing.Code != http.StatusUnauthorized {
		t.Fatalf("a poll with no token answered %d, want 401", missing.Code)
	}

	// A token of a shape nobody issued is 404, not 500.
	forged := getSync(t, f, f.refs[0], "sbsync_notatoken", "")
	if forged.Code != http.StatusNotFound {
		t.Fatalf("a forged token answered %d, want 404", forged.Code)
	}
}

func TestSyncRefusesAnAccessToken(t *testing.T) {
	f := newSyncFixture(t)

	// A user's access token is never a sync token: the route refuses it
	// without a lookup, so polling with one proves nothing about the user.
	_, token, _ := userWithOrg(t, f.store, "a-user@example.com", "a-user-org")
	rec := getSync(t, f, f.refs[0], token, "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("an access token on the sync route answered %d, want 404", rec.Code)
	}

	// And the other way round: a sync token authenticates no user route. It
	// fails the access-token shape check before anything is looked up.
	req := httptest.NewRequest(http.MethodGet, "/v1/projects/"+f.refs[0]+"/functions", nil)
	req.Header.Set("Authorization", "Bearer "+f.tokens[f.refs[0]])
	user := httptest.NewRecorder()
	f.handler.ServeHTTP(user, req)
	if user.Code != http.StatusUnauthorized {
		t.Fatalf("a sync token on a user route answered %d, want 401", user.Code)
	}
}

func TestSyncAnswersNothingChangedForACurrentSidecar(t *testing.T) {
	f := newSyncFixture(t)

	rec := getSync(t, f, f.refs[0], f.tokens[f.refs[0]], "")
	var first syncAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &first); err != nil {
		t.Fatalf("decode the first answer: %v", err)
	}
	if first.Revision == "" {
		t.Fatalf("the first answer carries no revision: %s", rec.Body.String())
	}

	// The sidecar sends the revision it has: nothing changed, so the answer
	// says so and carries no functions at all.
	again := getSync(t, f, f.refs[0], f.tokens[f.refs[0]], first.Revision)
	if again.Code != http.StatusOK {
		t.Fatalf("the second poll = %d, want 200", again.Code)
	}
	var second syncAnswer
	if err := json.Unmarshal(again.Body.Bytes(), &second); err != nil {
		t.Fatalf("decode the second answer: %v", err)
	}
	if !second.Unchanged {
		t.Fatalf("the second poll is not unchanged: %s", again.Body.String())
	}
	if second.Revision != first.Revision {
		t.Errorf("the revision moved from %s to %s with nothing deployed", first.Revision, second.Revision)
	}
	if len(second.Functions) != 0 {
		t.Errorf("the unchanged answer holds %d functions, want none to save the sidecar the download", len(second.Functions))
	}
}

func TestSyncBodyServesTheStoredBundle(t *testing.T) {
	f := newSyncFixture(t)

	req := httptest.NewRequest(http.MethodGet, "/internal/functions-sync/bundled/body?ref="+f.refs[0], nil)
	req.Header.Set("Authorization", "Bearer "+f.tokens[f.refs[0]])
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("the body of the bundled function = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if want := bundledBody("EZBR bundle of the first project"); rec.Body.String() != string(want) {
		t.Errorf("the body route answered %q, want the stored body %q", rec.Body.String(), want)
	}

	// The same route through the other project's token: 404, the function is
	// not that project's.
	req = httptest.NewRequest(http.MethodGet, "/internal/functions-sync/bundled/body?ref="+f.refs[1], nil)
	req.Header.Set("Authorization", "Bearer "+f.tokens[f.refs[1]])
	rec = httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("another project's token reading a foreign function = %d, want 404", rec.Code)
	}
}

func TestSyncLeavesNoCodeOrTokenInTheLogs(t *testing.T) {
	logs := &syncBuffer{}
	s, err := store.Open(context.Background(), pgtest.New(t))
	if err != nil {
		t.Fatalf("open the store: %v", err)
	}
	t.Cleanup(s.Close)
	handler := newAPIHandler(storeBackend{s}, newFakeEngine(), testVersions, testProjectDomain, log.New(logs, "", 0))

	user, token, org := userWithOrg(t, s, "logs@example.com", "logs-org")
	project := healthyProjectFor(t, handler, s, token, org.Slug, "logs")
	plaintext, digest, err := store.NewSyncToken()
	if err != nil {
		t.Fatalf("draw a sync token: %v", err)
	}
	if _, err := s.EnsureSyncToken(context.Background(), project.Ref, digest); err != nil {
		t.Fatalf("store the sync token: %v", err)
	}
	bundle := bundledBody("secret-bundle-marker")
	if _, err := s.CreateFunctionBundle(context.Background(), store.Actor{UserID: user.ID}, project.Ref,
		store.FunctionBundle{Slug: "hello", Body: bundle}); err != nil {
		t.Fatalf("create the function: %v", err)
	}

	for _, path := range []string{
		"/internal/functions-sync?ref=" + project.Ref,
		"/internal/functions-sync/hello/body?ref=" + project.Ref,
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+plaintext)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", path, rec.Code)
		}
	}
	if logs.String() == "" {
		t.Fatalf("the sync route was never logged:\n%s", logs.String())
	}
	for marker, what := range map[string]string{
		plaintext:              "the sync token",
		"secret-bundle-marker": "the function code",
	} {
		if strings.Contains(logs.String(), marker) {
			t.Errorf("the API log holds %s:\n%s", what, logs.String())
		}
	}
}

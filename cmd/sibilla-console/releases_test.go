package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// fakeReleases answers /latest the way GitHub does: a redirect to the release's
// tag page. A location of "" answers 500 instead.
func fakeReleases(t *testing.T, location *atomic.Value, asked *atomic.Int32) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if r.URL.Path != "/releases/latest" {
			http.NotFound(w, r)
			return
		}
		to, _ := location.Load().(string)
		if to == "" {
			http.Error(w, "down", http.StatusInternalServerError)
			return
		}
		http.Redirect(w, r, to, http.StatusFound)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestReleasesReadTheTagLatestRedirectsTo(t *testing.T) {
	var location atomic.Value
	var asked atomic.Int32
	server := fakeReleases(t, &location, &asked)
	checker := newReleases(server.URL + "/releases")

	location.Store(server.URL + "/releases/tag/1.2.0")
	checker.check(context.Background())
	if got := checker.newerThan("1.1.9"); got != "1.2.0" {
		t.Fatalf("newer than 1.1.9 = %q, want 1.2.0", got)
	}
	for _, running := range []string{"1.2.0", "1.10.0", "2.0.0", "dev", "abc1234-dirty"} {
		if got := checker.newerThan(running); got != "" {
			t.Errorf("newer than %s = %q, want nothing", running, got)
		}
	}
	if got := checker.newerThan("1.9.9"); got != "" {
		t.Errorf("1.2.0 was taken for newer than 1.9.9")
	}
	if got := checker.newerThan("0.10.1"); got != "1.2.0" {
		t.Errorf("newer than 0.10.1 = %q, want 1.2.0", got)
	}
}

func TestReleasesKeepWhatTheyKnewWhenAskingFails(t *testing.T) {
	var location atomic.Value
	var asked atomic.Int32
	server := fakeReleases(t, &location, &asked)
	checker := newReleases(server.URL + "/releases")

	location.Store(server.URL + "/releases/tag/1.2.0")
	checker.check(context.Background())
	for _, broken := range []string{"", server.URL + "/releases/tag/v1", server.URL + "/somewhere"} {
		location.Store(broken)
		checker.check(context.Background())
		if got := checker.newerThan("1.0.0"); got != "1.2.0" {
			t.Fatalf("after a bad answer (%q) newer = %q, want the 1.2.0 known before", broken, got)
		}
	}

	unreachable := newReleases("http://127.0.0.1:1/releases")
	unreachable.check(context.Background())
	if got := unreachable.newerThan("1.0.0"); got != "" {
		t.Fatalf("an unreachable release page made %q the latest", got)
	}
}

func TestReleasesAskOnceAnHourAndNeverForABuildFromACheckout(t *testing.T) {
	var location atomic.Value
	var asked atomic.Int32
	server := fakeReleases(t, &location, &asked)
	location.Store(server.URL + "/releases/tag/1.2.0")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		newReleases(server.URL+"/releases").watch(ctx, "1.0.0")
		close(done)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for asked.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	cancel()
	<-done
	if got := asked.Load(); got != 1 {
		t.Fatalf("the watch asked %d times in its first moments, want 1", got)
	}

	asked.Store(0)
	newReleases(server.URL+"/releases").watch(context.Background(), "dev")
	if got := asked.Load(); got != 0 {
		t.Fatalf("a dev build asked %d times", got)
	}
}

func TestVersionRouteNeedsASessionAndNamesANewerRelease(t *testing.T) {
	fake := newFakeAPI(t, "console@example.com", "a good password")
	srv, err := newServer(newClient(fake.server.URL), newSessionStore(time.Hour), log.New(io.Discard, "", 0), nil, testConsoleURL, "")
	if err != nil {
		t.Fatal(err)
	}
	srv.app, srv.indexHTML = testApplication()
	var location atomic.Value
	var asked atomic.Int32
	releasesServer := fakeReleases(t, &location, &asked)
	location.Store(releasesServer.URL + "/releases/tag/9.0.0")
	srv.releases = newReleases(releasesServer.URL + "/releases")
	handler := srv.routes()

	anonymous := newBrowser(t, handler)
	if rec := anonymous.get("/_console/version"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /_console/version with no session = %d, want 401", rec.Code)
	}

	b := newBrowser(t, handler).signedIn("console@example.com", "a good password")
	read := func() map[string]any {
		rec := b.get("/_console/version")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /_console/version = %d: %s", rec.Code, rec.Body.String())
		}
		var answer map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
			t.Fatal(err)
		}
		return answer
	}

	was := version
	t.Cleanup(func() { version = was })
	version = "1.0.0"
	if answer := read(); answer["version"] != "1.0.0" || answer["latest"] != nil || answer["release_url"] != nil {
		t.Fatalf("before any check the answer is %v, want the version alone", answer)
	}
	srv.releases.check(context.Background())
	answer := read()
	if answer["latest"] != "9.0.0" || answer["release_url"] != releasesServer.URL+"/releases/tag/9.0.0" {
		t.Fatalf("after the check the answer is %v", answer)
	}
	version = "9.0.0"
	if answer := read(); answer["latest"] != nil {
		t.Fatalf("the latest release is offered to a console that runs it: %v", answer)
	}
}

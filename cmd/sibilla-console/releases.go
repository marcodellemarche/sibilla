package main

import (
	"context"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// releaseURL is where sibilla-upgrade downloads releases from by default.
const releaseURL = "https://github.com/marcodellemarche/sibilla/releases"

// releaseCheckEvery is how often the console asks which release is the latest.
const releaseCheckEvery = time.Hour

var releaseVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// releases knows the newest release, as `<url>/latest` last redirected to it.
type releases struct {
	url    string
	client *http.Client

	mu     sync.Mutex
	latest string
}

func newReleases(url string) *releases {
	return &releases{
		url: strings.TrimRight(url, "/"),
		client: &http.Client{
			Timeout: 10 * time.Second,
			// The answer is the redirect itself: its Location names the release.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// watch asks once at start and then once an hour, until ctx ends. A version
// that is not a release (a build from a checkout) never asks.
func (r *releases) watch(ctx context.Context, running string) {
	if !releaseVersion.MatchString(running) {
		return
	}
	ticker := time.NewTicker(releaseCheckEvery)
	defer ticker.Stop()
	for {
		r.check(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// check asks for the latest release. A failure keeps what was known: the page
// shows no error for a question it could not ask.
func (r *releases) check(ctx context.Context) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, r.url+"/latest", nil)
	if err != nil {
		return
	}
	response, err := r.client.Do(request)
	if err != nil {
		return
	}
	_ = response.Body.Close()
	location := response.Header.Get("Location")
	tag := location[strings.LastIndex(location, "/")+1:]
	if response.StatusCode/100 != 3 || !releaseVersion.MatchString(tag) {
		return
	}
	r.mu.Lock()
	r.latest = tag
	r.mu.Unlock()
}

// newerThan is the latest release when it is newer than running, or "".
func (r *releases) newerThan(running string) string {
	if r == nil || !releaseVersion.MatchString(running) {
		return ""
	}
	r.mu.Lock()
	latest := r.latest
	r.mu.Unlock()
	if latest == "" || !versionLess(running, latest) {
		return ""
	}
	return latest
}

// versionLess compares two X.Y.Z versions number by number.
func versionLess(a, b string) bool {
	left, right := strings.Split(a, "."), strings.Split(b, ".")
	for index := range left {
		x, _ := strconv.Atoi(left[index])
		y, _ := strconv.Atoi(right[index])
		if x != y {
			return x < y
		}
	}
	return false
}

// handleVersion answers the version this console runs and, when there is a
// newer release, its number and page.
func (s *server) handleVersion(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.currentSession(r); !ok {
		writeRefusal(w, http.StatusUnauthorized, "this console has no session: sign in again")
		return
	}
	answer := map[string]any{"version": version, "latest": nil, "release_url": nil}
	if latest := s.releases.newerThan(version); latest != "" {
		answer["latest"] = latest
		answer["release_url"] = s.releases.url + "/tag/" + latest
	}
	writeJSON(w, http.StatusOK, answer)
}

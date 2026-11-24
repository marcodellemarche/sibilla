package config

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
	"time"
)

// An upload is not under the ordinary request timeout, but it cannot hang either:
// this is how long the body may make no progress, and how long the platform may
// take to answer once the last byte is sent.
const (
	uploadStall  = 60 * time.Second
	uploadAnswer = 5 * time.Minute
)

// Site is the answer of GET /platform/projects/{ref}/site: where the site is,
// which deploy is live, and the deploys newest first.
type Site struct {
	URL     string       `json:"url"`
	Live    *int         `json:"live"`
	Deploys []SiteDeploy `json:"deploys"`
}

// SiteDeploy is one deploy, as a deploy, a rollback and the list describe it.
type SiteDeploy struct {
	Number    int    `json:"number"`
	CreatedAt string `json:"created_at"`
	Files     int    `json:"files"`
	Bytes     int64  `json:"bytes"`
	Live      bool   `json:"live"`
	URL       string `json:"url"`
}

func sitePath(ref, suffix string) string {
	return "/platform/projects/" + ref + "/site" + suffix
}

// Site asks where the project's site is and what it holds, which is the check a
// deploy makes before it sends a byte: a project that is not ready, a token that
// is not valid and a platform without site deploys are all refused here.
func (c *Client) Site(ref string) (Site, error) {
	request, err := http.NewRequest(http.MethodGet, c.BaseURL+sitePath(ref, ""), nil)
	if err != nil {
		return Site{}, &Error{Message: fmt.Sprintf("cannot build the request to %s", c.BaseURL)}
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set("Accept", "application/json")

	response, err := c.http.Do(request)
	if err != nil {
		return Site{}, c.transportError(err)
	}
	answer, err := c.readSiteAnswer(response, false)
	if err != nil {
		return Site{}, err
	}

	var site Site
	if err := json.Unmarshal(answer, &site); err != nil {
		return Site{}, c.notAPlatform("its answer is not JSON: " + firstLine(answer))
	}
	return site, nil
}

// DeploySite uploads a gzipped tar as the project's next deploy. The body is read
// from the file the caller already wrote, so nothing is held in memory.
func (c *Client) DeploySite(ref string, archive *os.File, size int64) (SiteDeploy, error) {
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return SiteDeploy{}, fmt.Errorf("read the archive again: %w", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	watchdog := newUploadWatchdog(c.stall, c.answer, cancel)
	defer watchdog.stop()

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+sitePath(ref, "/deploys"),
		&watchedBody{file: archive, watchdog: watchdog})
	if err != nil {
		return SiteDeploy{}, &Error{Message: fmt.Sprintf("cannot build the request to %s", c.BaseURL)}
	}
	request.ContentLength = size
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set("Content-Type", "application/gzip")
	request.Header.Set("Accept", "application/json")

	response, err := c.site.Do(request)
	if err != nil {
		return SiteDeploy{}, watchdog.uploadError(err, c)
	}
	answer, err := c.readSiteAnswer(response, watchdog.sentBody())
	if err != nil {
		return SiteDeploy{}, err
	}

	var deploy SiteDeploy
	if err := json.Unmarshal(answer, &deploy); err != nil {
		return SiteDeploy{}, c.notAPlatform("its answer is not JSON: " + firstLine(answer))
	}
	return deploy, nil
}

// RollbackSite makes an earlier deploy live. A number below 1 asks for the deploy
// before the live one.
func (c *Client) RollbackSite(ref string, number int) (SiteDeploy, error) {
	body := []byte("{}")
	if number > 0 {
		body = []byte(fmt.Sprintf(`{"number":%d}`, number))
	}
	request, err := http.NewRequest(http.MethodPost, c.BaseURL+sitePath(ref, "/rollback"), bytes.NewReader(body))
	if err != nil {
		return SiteDeploy{}, &Error{Message: fmt.Sprintf("cannot build the request to %s", c.BaseURL)}
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")

	response, err := c.site.Do(request)
	if err != nil {
		return SiteDeploy{}, c.transportError(err)
	}
	answer, err := c.readSiteAnswer(response, true)
	if err != nil {
		return SiteDeploy{}, err
	}

	var deploy SiteDeploy
	if err := json.Unmarshal(answer, &deploy); err != nil {
		return SiteDeploy{}, c.notAPlatform("its answer is not JSON: " + firstLine(answer))
	}
	return deploy, nil
}

// readSiteAnswer reads one of the site routes' answers and turns everything that
// is not a success into an error. A refusal the platform wrote is shown with its
// own message; a server that is not this platform, or a redirect, never is.
func (c *Client) readSiteAnswer(response *http.Response, sent bool) ([]byte, error) {
	defer response.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(response.Body, maxBody))
	if err != nil {
		return nil, &Error{
			Message: fmt.Sprintf("cannot read the answer from %s", c.BaseURL),
			Hint:    "run sibilla login again with the platform's address",
		}
	}

	switch {
	case response.StatusCode >= 200 && response.StatusCode < 300:
		return answer, nil
	case response.StatusCode == http.StatusUnauthorized:
		return nil, c.unauthorized()
	case response.StatusCode >= 300 && response.StatusCode < 400:
		return nil, c.notAPlatform(fmt.Sprintf("it answered the redirect %s", response.Status))
	case response.StatusCode >= 400 && response.StatusCode < 500:
		return nil, c.platformRefusal(response.StatusCode, answer)
	case sent:
		return nil, &Error{
			Message: fmt.Sprintf("%s answered %s", c.BaseURL, response.Status),
			Hint:    "the deploy may be live: open the project's site to check",
			Status:  response.StatusCode,
		}
	default:
		return nil, &Error{
			Message: fmt.Sprintf("%s answered %s", c.BaseURL, response.Status),
			Hint:    "try again in a minute, or ask whoever runs the platform",
			Status:  response.StatusCode,
		}
	}
}

// platformRefusal is the platform's own message for a request it refused, which
// is what a person can act on. One with no message of ours in it is a server that
// is not this platform's API.
func (c *Client) platformRefusal(status int, answer []byte) error {
	var refusal struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(answer, &refusal); err != nil || refusal.Message == "" {
		return c.notAPlatform(fmt.Sprintf("it answered %s", http.StatusText(status)))
	}
	return &Error{Message: refusal.Message, Status: status}
}

// watchedBody is the archive as the request sends it, telling the watchdog that
// a byte moved and when the last one did.
type watchedBody struct {
	file     *os.File
	watchdog *uploadWatchdog
}

func (b *watchedBody) Read(p []byte) (int, error) {
	n, err := b.file.Read(p)
	if n > 0 {
		b.watchdog.progress()
	}
	if errors.Is(err, io.EOF) {
		b.watchdog.finished()
	}
	return n, err
}

// uploadWatchdog cancels an upload that stops moving. The body is read by the
// transport in its own goroutine, so a read that returns bytes is the only sign
// of life.
type uploadWatchdog struct {
	cancel context.CancelFunc
	stopCh chan struct{}
	done   chan struct{}

	mu      sync.Mutex
	last    time.Time
	limit   time.Duration
	answer  time.Duration
	fired   bool
	stopped bool
	sent    bool
}

func newUploadWatchdog(stall, answer time.Duration, cancel context.CancelFunc) *uploadWatchdog {
	if stall <= 0 {
		stall = uploadStall
	}
	if answer <= 0 {
		answer = uploadAnswer
	}
	watchdog := &uploadWatchdog{
		cancel: cancel,
		stopCh: make(chan struct{}),
		done:   make(chan struct{}),
		last:   time.Now(),
		limit:  stall,
		answer: answer,
	}
	go watchdog.watch()
	return watchdog
}

func (w *uploadWatchdog) watch() {
	defer close(w.done)
	tick := w.limit / 4
	if tick < time.Millisecond {
		tick = time.Millisecond
	}
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	for {
		select {
		case <-w.stopCh:
			return
		case <-ticker.C:
			w.mu.Lock()
			idle, limit := time.Since(w.last), w.limit
			if idle > limit {
				w.fired = true
				w.mu.Unlock()
				w.cancel()
				return
			}
			w.mu.Unlock()
		}
	}
}

func (w *uploadWatchdog) progress() {
	w.mu.Lock()
	w.last = time.Now()
	w.mu.Unlock()
}

// finished moves the watchdog to the wait for an answer, which is longer than the
// wait for the next byte.
func (w *uploadWatchdog) finished() {
	w.mu.Lock()
	w.sent = true
	w.last = time.Now()
	w.limit = w.answer
	w.mu.Unlock()
}

func (w *uploadWatchdog) sentBody() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.sent
}

func (w *uploadWatchdog) stop() {
	w.mu.Lock()
	if w.stopped {
		w.mu.Unlock()
		return
	}
	w.stopped = true
	w.mu.Unlock()
	close(w.stopCh)
	<-w.done
}

// uploadError says what went wrong with an upload: a body that stopped moving,
// an answer that never came, or a connection that broke after the body was sent,
// in which case the deploy may well be live.
func (w *uploadWatchdog) uploadError(err error, c *Client) error {
	w.mu.Lock()
	fired, sent, limit, answer := w.fired, w.sent, w.limit, w.answer
	w.mu.Unlock()
	switch {
	case fired && !sent:
		return &Error{
			Message: "the upload made no progress for " + seconds(limit),
			Hint:    "check the connection and run sibilla deploy again",
		}
	case fired:
		return &Error{
			Message: "the platform did not answer within " + seconds(answer) + " of the last byte",
			Hint:    "the deploy may be live: open the project's site to check",
		}
	case sent:
		return &Error{
			Message: "the connection broke after the upload was sent",
			Hint:    "the deploy may be live: open the project's site to check",
		}
	}
	return c.transportError(err)
}

func seconds(d time.Duration) string {
	return fmt.Sprintf("%d seconds", int(d.Seconds()))
}

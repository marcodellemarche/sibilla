package config

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"os"
	"sync"
	"sync/atomic"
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
	Pending *int         `json:"pending"`
	Deploys []SiteDeploy `json:"deploys"`
}

// SiteDeploy is one deploy, as a deploy, a rollback and the list describe it.
// Image, Digest, Port and MemoryMiB are set for a deploy of an image only.
type SiteDeploy struct {
	Number    int     `json:"number"`
	CreatedAt string  `json:"created_at"`
	CreatedBy *string `json:"created_by"`
	Files     int     `json:"files"`
	Bytes     int64   `json:"bytes"`
	Live      bool    `json:"live"`
	URL       string  `json:"url"`
	Kind      string  `json:"kind"`
	Image     *string `json:"image"`
	Digest    *string `json:"digest"`
	Port      *int    `json:"port"`
	MemoryMiB *int    `json:"memory_mib"`
	State     string  `json:"state"`
	Reason    string  `json:"reason"`
}

// Deploy kinds and states, as the platform names them.
const (
	DeployFiles   = "files"
	DeployImage   = "image"
	DeployPending = "pending"
	DeployReady   = "ready"
	DeployFailed  = "failed"
)

// IsImage says whether the deploy runs an image. A platform older than apps
// names no kind, and all its deploys are files.
func (d SiteDeploy) IsImage() bool { return d.Kind == DeployImage }

// Settled says whether the deploy is done changing: ready or failed. A
// platform older than apps names no state, and its deploys are ready at once.
func (d SiteDeploy) Settled() bool { return d.State != DeployPending }

func sitePath(ref, suffix string) string {
	return "/platform/projects/" + ref + "/site" + suffix
}

// Site asks where the project's site is and what it holds, which is the check a
// deploy makes before it sends a byte: a project that is not ready, a token that
// is not valid and a platform without site deploys are all refused here.
func (c *Client) Site(ref string) (Site, error) {
	var site Site
	err := c.callSite(ref, apiCall{method: http.MethodGet}, func(answer []byte) error {
		return json.Unmarshal(answer, &site)
	})
	if err != nil {
		return Site{}, err
	}
	return site, nil
}

// DeploySite uploads a gzipped tar as the project's next deploy. The body is read
// from the file the caller already wrote, so nothing is held in memory.
func (c *Client) DeploySite(ref string, archive *os.File, size int64) (SiteDeploy, error) {
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return SiteDeploy{}, fmt.Errorf("read the archive again: %w", err)
	}
	return c.deployAnswer(ref, apiCall{
		method:          http.MethodPost,
		suffix:          "/deploys",
		body:            archive,
		contentLength:   size,
		contentType:     "application/gzip",
		upload:          true,
		mayHaveHappened: "the deploy may be live",
	})
}

// ImageDeploy is what a deploy of an image names; a zero port or memory is
// the platform's default.
type ImageDeploy struct {
	Image     string
	Port      int
	MemoryMiB int
}

// DeploySiteImage stores a deploy of an image, which the platform answers as
// pending: it goes live once the app is ready.
func (c *Client) DeploySiteImage(ref string, deploy ImageDeploy) (SiteDeploy, error) {
	request := map[string]any{"image": deploy.Image}
	if deploy.Port > 0 {
		request["port"] = deploy.Port
	}
	if deploy.MemoryMiB > 0 {
		request["memory_mib"] = deploy.MemoryMiB
	}
	body, err := json.Marshal(request)
	if err != nil {
		return SiteDeploy{}, err
	}
	return c.deployAnswer(ref, apiCall{
		method:          http.MethodPost,
		suffix:          "/deploys",
		body:            bytes.NewReader(body),
		contentLength:   int64(len(body)),
		contentType:     "application/json",
		mayHaveHappened: "the deploy may have been stored",
		check:           "run sibilla deploys to check",
	})
}

// SiteDeploy reads one deploy, with its state and the reason of a failure.
func (c *Client) SiteDeploy(ref string, number int) (SiteDeploy, error) {
	var deploy SiteDeploy
	err := c.callSite(ref, apiCall{method: http.MethodGet, suffix: fmt.Sprintf("/deploys/%d", number)}, func(answer []byte) error {
		if err := json.Unmarshal(answer, &deploy); err != nil {
			return err
		}
		if deploy.Number != number {
			return errNotADeploy
		}
		return nil
	})
	if err != nil {
		return SiteDeploy{}, err
	}
	return deploy, nil
}

// RollbackSite makes an earlier deploy live. A number below 1 asks for the deploy
// before the live one. It is a small request, so it is under the ordinary timeout,
// and a failure after it was sent says the rollback may have happened.
func (c *Client) RollbackSite(ref string, number int) (SiteDeploy, error) {
	body := []byte("{}")
	if number > 0 {
		body = []byte(fmt.Sprintf(`{"number":%d}`, number))
	}
	return c.deployAnswer(ref, apiCall{
		method:          http.MethodPost,
		suffix:          "/rollback",
		body:            bytes.NewReader(body),
		contentLength:   int64(len(body)),
		contentType:     "application/json",
		mayHaveHappened: "the rollback may have happened",
	})
}

// apiCall is one request to the site or backend routes: what it sends, and what
// a failure after it was sent says.
type apiCall struct {
	method string
	suffix string
	// path is the whole route, for a call that is not to the site routes.
	path          string
	body          io.Reader
	contentLength int64
	contentType   string
	// upload is true for a deploy: its body is watched byte by byte instead of
	// being under the ordinary timeout.
	upload bool
	// mayHaveHappened is what a failure after the request went out says, because
	// a deploy and a rollback both change something.
	mayHaveHappened string
	// check is how a person finds out whether it did: "open the project's site
	// to check" unless the call says otherwise.
	check string
	// missing is what a platform that answers a bare 404 has not got yet:
	// "site deploys" unless the call says otherwise.
	missing string
	// expected is what the answer of a write should hold: "a deploy" unless the
	// call says otherwise.
	expected string
	// bodyLimit is the most of the answer read, maxBody unless the call says
	// otherwise.
	bodyLimit int64
}

// deployAnswer runs one of the two write routes and reads the deploy it answers.
func (c *Client) deployAnswer(ref string, call apiCall) (SiteDeploy, error) {
	var deploy SiteDeploy
	err := c.callSite(ref, call, func(answer []byte) error {
		if err := json.Unmarshal(answer, &deploy); err != nil {
			return err
		}
		// A 2xx that does not name the deploy it made is not a success: the
		// caller cannot print where the site is live.
		if deploy.Number < 1 || deploy.URL == "" {
			return errNotADeploy
		}
		return nil
	})
	if err != nil {
		return SiteDeploy{}, err
	}
	return deploy, nil
}

// errNotADeploy is a 2xx that is not the deploy the route promises.
var errNotADeploy = errors.New("the answer is not a deploy")

// errNotADomain is a 2xx that is not the domain the route promises.
var errNotADomain = errors.New("the answer is not a domain")

// callSite is one request to the site routes of a project.
func (c *Client) callSite(ref string, call apiCall, decode func([]byte) error) error {
	call.path = sitePath(ref, call.suffix)
	return c.call(call, decode)
}

// call builds, sends and decodes one request to the platform, and turns
// everything that is not a success into an error with the right words for it.
func (c *Client) call(call apiCall, decode func([]byte) error) error {
	var (
		request *http.Request
		err     error
		client  = c.requestClient()
		watch   *uploadWatchdog
	)
	url := c.BaseURL + call.path

	if call.upload {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		watch = newUploadWatchdog(c.Stall, c.Answer, cancel)
		defer watch.stop()
		request, err = http.NewRequestWithContext(ctx, call.method, url, &watchedBody{file: call.body.(*os.File), watchdog: watch})
		client = c.uploadClient()
	} else {
		request, err = http.NewRequest(call.method, url, call.body)
	}
	if err != nil {
		return &Error{Message: fmt.Sprintf("cannot build the request to %s", c.BaseURL)}
	}
	var wrote atomic.Bool
	request = request.WithContext(httptrace.WithClientTrace(request.Context(), &httptrace.ClientTrace{
		WroteRequest: func(info httptrace.WroteRequestInfo) { wrote.Store(info.Err == nil) },
	}))
	request.ContentLength = call.contentLength
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set("Accept", "application/json")
	if call.contentType != "" {
		request.Header.Set("Content-Type", call.contentType)
	}

	response, err := client.Do(request)
	if err != nil {
		if watch != nil {
			return watch.uploadError(err, c)
		}
		return c.writeError(err, wrote.Load(), call)
	}
	sent := watch == nil || watch.sentBody()
	answer, err := c.readSiteAnswer(response, sent, call)
	if err != nil {
		return err
	}

	if err := decode(answer); err != nil {
		if call.mayHaveHappened == "" {
			return c.notAPlatform("its answer is not JSON: " + firstLine(answer))
		}
		expected := call.expected
		if expected == "" {
			expected = "a deploy"
		}
		return &Error{
			Message: fmt.Sprintf("%s answered %s without %s in it", c.BaseURL, response.Status, expected),
			Hint:    mayHaveHappenedHint(call),
		}
	}
	return nil
}

// mayHaveHappenedHint is the second line of a failure whose write may have landed.
func mayHaveHappenedHint(call apiCall) string {
	if call.mayHaveHappened == "" {
		return "try again in a minute, or ask whoever runs the platform"
	}
	check := call.check
	if check == "" {
		check = "open the project's site to check"
	}
	return call.mayHaveHappened + ": " + check
}

// writeError is the failure of a request that is not an upload. Once the request
// was sent nothing tells whether it arrived, so a write says it may have happened.
func (c *Client) writeError(err error, sent bool, call apiCall) error {
	if !sent || call.mayHaveHappened == "" {
		return c.transportError(err)
	}
	message := fmt.Sprintf("the connection to %s broke before it answered", c.BaseURL)
	var timeout interface{ Timeout() bool }
	if errors.As(err, &timeout) && timeout.Timeout() {
		message = fmt.Sprintf("%s did not answer in time", c.BaseURL)
	}
	return &Error{Message: message, Hint: mayHaveHappenedHint(call)}
}

// readSiteAnswer reads one of the site routes' answers and turns everything that
// is not a success into an error.
func (c *Client) readSiteAnswer(response *http.Response, sent bool, call apiCall) ([]byte, error) {
	defer response.Body.Close()
	limit := call.bodyLimit
	if limit <= 0 {
		limit = maxBody
	}
	answer, err := io.ReadAll(io.LimitReader(response.Body, limit))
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
		return nil, c.platformRefusal(response.StatusCode, answer, call.missing)
	case sent:
		return nil, &Error{
			Message: fmt.Sprintf("%s answered %s", c.BaseURL, response.Status),
			Hint:    mayHaveHappenedHint(call),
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
// is what a person can act on. A 404 with no message of ours is a platform older
// than the routes asked; another one is a server that is not this API.
func (c *Client) platformRefusal(status int, answer []byte, missing string) error {
	var refusal struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(answer, &refusal); err != nil || refusal.Message == "" {
		if status == http.StatusNotFound {
			return c.olderPlatform(missing)
		}
		return c.notAPlatform(fmt.Sprintf("it answered %s", http.StatusText(status)))
	}
	return &Error{Message: refusal.Message, Status: status}
}

// olderPlatform is a platform whose API answered, but which has not got the
// routes asked: it is older than them.
func (c *Client) olderPlatform(missing string) error {
	if missing == "" {
		missing = "site deploys"
	}
	return &Error{
		Message: fmt.Sprintf("%s has no %s", c.address.APIHost(), missing),
		Hint:    "ask whoever runs it to upgrade the platform, then try again",
		Status:  http.StatusNotFound,
	}
}

// watchedBody is the archive as the request sends it, telling the watchdog that
// a byte moved and when the last one did.
type watchedBody struct {
	file     io.Reader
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

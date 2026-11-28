// Package main is the console: the platform API's client, with the signed-in
// user's access token kept server side.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// apiError is an answer from the platform API that is not what we asked for.
// The message is the API's own, so a page can show it as it is.
type apiError struct {
	Status  int
	Message string
	// RetryAfter is the API's Retry-After, on a 429.
	RetryAfter string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("the platform API answered %d: %s", e.Status, e.Message)
}

// unauthorized reports whether the API refused the token itself, which means
// the session is over.
func (e *apiError) unauthorized() bool { return e.Status == http.StatusUnauthorized }

// client talks to the platform API.
type client struct {
	baseURL string
	http    *http.Client
}

func newClient(baseURL string) *client {
	return &client{baseURL: strings.TrimRight(baseURL, "/"), http: &http.Client{
		Timeout: 30 * time.Second,
		// The API answers no redirect, and Go's client would follow a 307 or a
		// 308 by sending the body again: a rollback must never be sent twice.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// do sends one request and decodes its JSON answer into out when out is not
// nil. Any status outside 2xx becomes an apiError carrying the API's message.
func (c *client) do(ctx context.Context, method, path, token string, body, out any) error {
	return c.send(ctx, method, path, token, nil, body, out)
}

// send is do with headers of the caller's own.
func (c *client) send(ctx context.Context, method, path, token string, header http.Header, body, out any) error {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode the request body: %w", err)
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return err
	}
	for name, values := range header {
		request.Header[name] = values
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}

	response, err := c.http.Do(request)
	if err != nil {
		return fmt.Errorf("the platform API is not reachable: %w", err)
	}
	defer func() { _ = response.Body.Close() }()

	payload, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("read the platform API's answer: %w", err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		var failure struct {
			Message string `json:"message"`
		}
		message := strings.TrimSpace(string(payload))
		if json.Unmarshal(payload, &failure) == nil && failure.Message != "" {
			message = failure.Message
		}
		if message == "" && response.StatusCode >= 300 && response.StatusCode < 400 {
			message = "it answered a redirect to " + response.Header.Get("Location") + ", and the console follows none"
		}
		return &apiError{Status: response.StatusCode, Message: message, RetryAfter: response.Header.Get("Retry-After")}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(payload, out); err != nil {
		return fmt.Errorf("the platform API's answer is not the JSON we expect: %w", err)
	}
	return nil
}

// signIn answers a console access token for an email and a password. The
// client's address goes in X-Forwarded-For, which the API believes from the
// pod network the console runs in, so its limits count the person and not the
// console.
func (c *client) signIn(ctx context.Context, email, password string, clientAddr netip.Addr) (string, error) {
	var answer struct {
		AccessToken string `json:"access_token"`
	}
	header := http.Header{}
	if clientAddr.IsValid() {
		header.Set("X-Forwarded-For", clientAddr.String())
	}
	err := c.send(ctx, http.MethodPost, "/platform/sign-in", "", header,
		map[string]string{"email": email, "password": password}, &answer)
	if err != nil {
		return "", err
	}
	if answer.AccessToken == "" {
		return "", fmt.Errorf("the platform API answered no access token")
	}
	return answer.AccessToken, nil
}

func (c *client) signOut(ctx context.Context, token string) error {
	return c.do(ctx, http.MethodPost, "/platform/sign-out", token, nil, nil)
}

// studioTicket asks the platform API for a one-time Studio ticket for a
// project, and answers the address the browser has to take it to. An empty path
// is Studio's own home page.
func (c *client) studioTicket(ctx context.Context, token, ref, studioPath string) (string, error) {
	var answer struct {
		Ticket string `json:"ticket"`
		URL    string `json:"url"`
	}
	var body any
	if studioPath != "" {
		body = map[string]string{"path": studioPath}
	}
	if err := c.do(ctx, http.MethodPost, "/platform/projects/"+url.PathEscape(ref)+"/studio-ticket", token, body, &answer); err != nil {
		return "", err
	}
	if answer.URL == "" {
		return "", fmt.Errorf("the platform API answered no Studio address")
	}
	return answer.URL, nil
}

// secretKey is one project's secret key, read from the keys route with
// reveal=true: the API answers the whole list and the console keeps the one key
// and drops the rest, so nothing else of the list reaches the browser.
func (c *client) secretKey(ctx context.Context, token, ref string) (string, error) {
	var keys []key
	err := c.do(ctx, http.MethodGet, "/v1/projects/"+url.PathEscape(ref)+"/api-keys?reveal=true", token, nil, &keys)
	if err != nil {
		return "", err
	}
	for _, one := range keys {
		if one.Type == "secret" && one.APIKey != nil && *one.APIKey != "" {
			return *one.APIKey, nil
		}
	}
	return "", fmt.Errorf("the platform API answered no secret key for %s", ref)
}

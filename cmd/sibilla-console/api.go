// Package main is the console: server-rendered pages over the platform API,
// with the signed-in user's access token kept server side.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// organization is one element of GET /v1/organizations. The id is the slug.
type organization struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// project is one element of GET /v1/projects, with the fields the pages show.
type project struct {
	Ref              string `json:"ref"`
	Name             string `json:"name"`
	Status           string `json:"status"`
	OrganizationSlug string `json:"organization_slug"`
}

// accessToken is one element of GET /platform/access-tokens.
type accessToken struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	ExpiresAt  *time.Time `json:"expires_at"`
	RevokedAt  *time.Time `json:"revoked_at"`
}

// apiError is an answer from the platform API that is not what we asked for.
// The message is the API's own, so a page can show it as it is.
type apiError struct {
	Status  int
	Message string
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
		return &apiError{Status: response.StatusCode, Message: message}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(payload, out); err != nil {
		return fmt.Errorf("the platform API's answer is not the JSON we expect: %w", err)
	}
	return nil
}

// signIn answers a console access token for an email and a password.
func (c *client) signIn(ctx context.Context, email, password string) (string, error) {
	var answer struct {
		AccessToken string `json:"access_token"`
	}
	err := c.do(ctx, http.MethodPost, "/platform/sign-in", "",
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

func (c *client) organizations(ctx context.Context, token string) ([]organization, error) {
	var answer []organization
	err := c.do(ctx, http.MethodGet, "/v1/organizations", token, nil, &answer)
	return answer, err
}

func (c *client) projects(ctx context.Context, token string) ([]project, error) {
	var answer []project
	err := c.do(ctx, http.MethodGet, "/v1/projects", token, nil, &answer)
	return answer, err
}

func (c *client) project(ctx context.Context, token, ref string) (project, error) {
	var answer project
	err := c.do(ctx, http.MethodGet, "/v1/projects/"+url.PathEscape(ref), token, nil, &answer)
	return answer, err
}

func (c *client) createProject(ctx context.Context, token, organizationSlug, name string) (project, error) {
	var answer project
	err := c.do(ctx, http.MethodPost, "/v1/projects", token,
		map[string]string{"name": name, "organization_slug": organizationSlug}, &answer)
	return answer, err
}

func (c *client) deleteProject(ctx context.Context, token, ref string) error {
	return c.do(ctx, http.MethodDelete, "/v1/projects/"+url.PathEscape(ref), token, nil, nil)
}

// publishableKey reads the project's publishable key. The route answers 409
// while the project is not healthy, which the project page shows as it is.
func (c *client) publishableKey(ctx context.Context, token, ref string) (string, error) {
	var answer []struct {
		APIKey *string `json:"api_key"`
		Type   string  `json:"type"`
	}
	if err := c.do(ctx, http.MethodGet, "/v1/projects/"+url.PathEscape(ref)+"/api-keys?reveal=true", token, nil, &answer); err != nil {
		return "", err
	}
	for _, key := range answer {
		if key.Type == "publishable" && key.APIKey != nil {
			return *key.APIKey, nil
		}
	}
	return "", fmt.Errorf("the project has no publishable key")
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

func (c *client) accessTokens(ctx context.Context, token string) ([]accessToken, error) {
	var answer []accessToken
	err := c.do(ctx, http.MethodGet, "/platform/access-tokens", token, nil, &answer)
	return answer, err
}

// createAccessToken makes a token and returns it with its plaintext, the only
// time the plaintext exists.
func (c *client) createAccessToken(ctx context.Context, token, name string) (accessToken, string, error) {
	var answer struct {
		accessToken
		Plaintext string `json:"access_token"`
	}
	if err := c.do(ctx, http.MethodPost, "/platform/access-tokens", token,
		map[string]string{"name": name}, &answer); err != nil {
		return accessToken{}, "", err
	}
	return answer.accessToken, answer.Plaintext, nil
}

func (c *client) revokeAccessToken(ctx context.Context, token, id string) error {
	return c.do(ctx, http.MethodDelete, "/platform/access-tokens/"+url.PathEscape(id), token, nil, nil)
}

// site is the answer of GET /platform/projects/{ref}/site: where the site is,
// which deploy is live and the latest deploys, newest first.
type site struct {
	URL     string       `json:"url"`
	Live    *int         `json:"live"`
	Deploys []siteDeploy `json:"deploys"`
}

// siteDeploy is one deploy of that list.
type siteDeploy struct {
	Number    int       `json:"number"`
	CreatedAt time.Time `json:"created_at"`
	CreatedBy *string   `json:"created_by"`
	Files     int       `json:"files"`
	Bytes     int64     `json:"bytes"`
	Live      bool      `json:"live"`
}

// siteLimit is how many deploys the API lists: the newest ones only.
const siteLimit = 100

func (c *client) site(ctx context.Context, token, ref string) (site, error) {
	var answer site
	err := c.do(ctx, http.MethodGet, "/platform/projects/"+url.PathEscape(ref)+"/site", token, nil, &answer)
	return answer, err
}

// rollbackSite makes a deploy live and answers it.
func (c *client) rollbackSite(ctx context.Context, token, ref string, number int) (siteDeploy, error) {
	var answer siteDeploy
	err := c.do(ctx, http.MethodPost, "/platform/projects/"+url.PathEscape(ref)+"/site/rollback", token,
		map[string]int{"number": number}, &answer)
	return answer, err
}

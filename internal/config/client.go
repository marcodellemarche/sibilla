package config

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

// The client's limits: the platform answers on a local network, so a request
// that takes longer than this is a wrong address, and a body over the limit is
// not one of our documents.
const (
	requestTimeout = 30 * time.Second
	maxBody        = 1 << 20
)

// Client talks to one platform's API. It never follows a redirect: a platform
// does not redirect its API, and following one would carry the token to whatever
// address the answer named.
type Client struct {
	address Address
	// BaseURL is where the API answers, api.<host> unless a test says otherwise.
	BaseURL string
	token   string
	http    *http.Client
}

// NewClient builds the client of a platform. caPath, when it is not empty, is a
// certificate authority the system does not trust, which is what a local
// environment has.
func NewClient(address Address, token, caPath string) (*Client, error) {
	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}
	if caPath != "" {
		pem, err := os.ReadFile(caPath)
		if err != nil {
			return nil, fmt.Errorf("cannot read the certificate authority %s: %w", caPath, err)
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("%s holds no certificate", caPath)
		}
	}
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
		Proxy:           http.ProxyFromEnvironment,
	}
	return &Client{
		address: address,
		BaseURL: address.API(),
		token:   token,
		http: &http.Client{
			Transport: transport,
			Timeout:   requestTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

// Error is a request the platform refused or did not answer. Message is what
// failed and Hint is what to do next, which is how an error is printed.
type Error struct {
	Message string
	Hint    string
}

func (e *Error) Error() string { return e.Message }

// Profile is the caller's own profile, the answer to GET /v1/profile.
type Profile struct {
	GotrueID     string `json:"gotrue_id"`
	PrimaryEmail string `json:"primary_email"`
	Username     string `json:"username"`
}

// Profile asks the platform who the token belongs to. It is what a login checks
// before it writes anything, and what whoami reads live.
func (c *Client) Profile() (Profile, error) {
	var profile Profile
	if err := c.get("/v1/profile", &profile); err != nil {
		return Profile{}, err
	}
	return profile, nil
}

// Project is one row of GET /v1/projects, the fields the table and --json show.
type Project struct {
	Ref    string `json:"ref"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

// Projects lists the projects of the token's user.
func (c *Client) Projects() ([]Project, error) {
	var projects []Project
	if err := c.get("/v1/projects", &projects); err != nil {
		return nil, err
	}
	return projects, nil
}

func (c *Client) get(path string, into any) error {
	request, err := http.NewRequest(http.MethodGet, c.BaseURL+path, nil)
	if err != nil {
		return &Error{Message: fmt.Sprintf("cannot build the request to %s", c.BaseURL)}
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set("Accept", "application/json")

	response, err := c.http.Do(request)
	if err != nil {
		return c.transportError(err)
	}
	defer response.Body.Close()

	body, err := io.ReadAll(io.LimitReader(response.Body, maxBody))
	if err != nil {
		return &Error{
			Message: fmt.Sprintf("cannot read the answer from %s", c.BaseURL),
			Hint:    "run sibilla login again with the platform's address",
		}
	}

	switch {
	case response.StatusCode == http.StatusUnauthorized:
		return &Error{
			Message: "the platform refused the access token",
			Hint:    "make a new one in the console at " + c.address.AccessTokens() + " and run sibilla login again",
		}
	case response.StatusCode != http.StatusOK:
		return &Error{
			Message: fmt.Sprintf("%s answered %s for %s", c.BaseURL, response.Status, path),
			Hint:    "check the address with sibilla whoami, or ask whoever runs the platform",
		}
	}

	if err := json.Unmarshal(body, into); err != nil {
		return &Error{
			Message: fmt.Sprintf("%s did not answer as a Sibilla platform: %s", c.BaseURL, firstLine(body)),
			Hint:    "check the address: the API answers at api.<domain>, which is what sibilla login builds from the platform's own address",
		}
	}
	return nil
}

// transportError turns a failed connection into the two lines the design system
// asks for: a certificate the system does not trust points at --ca, and an
// address that answers nothing names the host it asked.
func (c *Client) transportError(err error) error {
	var unknownAuthority x509.UnknownAuthorityError
	var certificateInvalid x509.CertificateInvalidError
	var hostnameError x509.HostnameError
	if errors.As(err, &unknownAuthority) || errors.As(err, &certificateInvalid) || errors.As(err, &hostnameError) {
		return &Error{
			Message: fmt.Sprintf("the certificate of %s is not one this machine trusts", c.address.Host()),
			Hint:    "run sibilla login again with --ca <file>, the certificate authority that signs the platform's certificate",
		}
	}
	var dnsError *net.DNSError
	if errors.As(err, &dnsError) {
		return &Error{
			Message: fmt.Sprintf("%s does not answer: %s", c.address.Host(), dnsError.Err),
			Hint:    "check the address, and that this machine resolves the platform's names",
		}
	}
	return &Error{
		Message: fmt.Sprintf("%s does not answer as a platform: %v", c.address.Host(), unwrapNetwork(err)),
		Hint:    "check the address and that the platform is up",
	}
}

// unwrapNetwork keeps the error short: the URL is already in the message.
func unwrapNetwork(err error) error {
	var urlError interface{ Unwrap() error }
	if errors.As(err, &urlError) {
		return urlError.Unwrap()
	}
	return err
}

func firstLine(body []byte) string {
	text := strings.TrimSpace(string(body))
	if line, _, found := strings.Cut(text, "\n"); found {
		text = line
	}
	if len(text) > 120 {
		text = text[:120] + "..."
	}
	if text == "" {
		return "an empty answer"
	}
	return text
}

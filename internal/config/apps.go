package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// The app routes (decision 0027) live next to the site's, under /app.
const missingApps = "apps"

// logsLimit bounds the answer of the logs route: a thousand lines of a chatty
// app are well past the limit of a JSON answer.
const logsLimit = 16 << 20

func appPath(ref, suffix string) string {
	return "/platform/projects/" + ref + "/app" + suffix
}

// AppVariable is one of an app's variables: its name and when it was set,
// never its value.
type AppVariable struct {
	Name      string `json:"name"`
	UpdatedAt string `json:"updated_at"`
}

// AppRegistry is the registry an app's private image is pulled from and the
// user it is pulled as, never the password.
type AppRegistry struct {
	Registry  string `json:"registry"`
	Username  string `json:"username"`
	UpdatedAt string `json:"updated_at"`
}

// errNotAnAnswer is a 2xx that is not the document the app route promises.
var errNotAnAnswer = errors.New("the answer is not the route's document")

// AppVariables lists the names of an app's variables.
func (c *Client) AppVariables(ref string) ([]AppVariable, error) {
	return c.appVariables(apiCall{method: http.MethodGet, path: appPath(ref, "/env"), missing: missingApps})
}

// ChangeAppVariables sets and removes variables in one change, which the app
// restarts with.
func (c *Client) ChangeAppVariables(ref string, set map[string]string, unset []string) ([]AppVariable, error) {
	body, err := json.Marshal(struct {
		Set   map[string]string `json:"set,omitempty"`
		Unset []string          `json:"unset,omitempty"`
	}{Set: set, Unset: unset})
	if err != nil {
		return nil, err
	}
	return c.appVariables(apiCall{
		method:          http.MethodPut,
		path:            appPath(ref, "/env"),
		body:            bytes.NewReader(body),
		contentLength:   int64(len(body)),
		contentType:     "application/json",
		mayHaveHappened: "the variables may have changed",
		check:           "run sibilla app env list to check",
		expected:        "the variables",
		missing:         missingApps,
	})
}

func (c *Client) appVariables(call apiCall) ([]AppVariable, error) {
	var answer struct {
		Variables *[]AppVariable `json:"variables"`
	}
	err := c.call(call, func(body []byte) error {
		if err := json.Unmarshal(body, &answer); err != nil {
			return err
		}
		if answer.Variables == nil {
			return errNotAnAnswer
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return *answer.Variables, nil
}

// AppRegistry reads the project's pull credentials. A project with none is a
// 404 refusal that names them.
func (c *Client) AppRegistry(ref string) (AppRegistry, error) {
	return c.appRegistry(apiCall{method: http.MethodGet, path: appPath(ref, "/registry"), missing: missingApps})
}

// SetAppRegistry keeps the credentials a private image is pulled with.
func (c *Client) SetAppRegistry(ref, registry, username, password string) (AppRegistry, error) {
	body, err := json.Marshal(map[string]string{"registry": registry, "username": username, "password": password})
	if err != nil {
		return AppRegistry{}, err
	}
	return c.appRegistry(apiCall{
		method:          http.MethodPut,
		path:            appPath(ref, "/registry"),
		body:            bytes.NewReader(body),
		contentLength:   int64(len(body)),
		contentType:     "application/json",
		mayHaveHappened: "the credentials may have been kept",
		check:           "run sibilla app registry show to check",
		expected:        "the credentials",
		missing:         missingApps,
	})
}

func (c *Client) appRegistry(call apiCall) (AppRegistry, error) {
	var registry AppRegistry
	err := c.call(call, func(body []byte) error {
		if err := json.Unmarshal(body, &registry); err != nil {
			return err
		}
		if registry.Registry == "" {
			return errNotAnAnswer
		}
		return nil
	})
	if err != nil {
		return AppRegistry{}, err
	}
	return registry, nil
}

// ClearAppRegistry removes the project's pull credentials.
func (c *Client) ClearAppRegistry(ref string) error {
	return c.call(apiCall{
		method:          http.MethodDelete,
		path:            appPath(ref, "/registry"),
		mayHaveHappened: "the credentials may have been removed",
		check:           "run sibilla app registry show to check",
		missing:         missingApps,
	}, func([]byte) error { return nil })
}

// AppLogs reads the last lines of the app's container, or of its run before
// the last restart.
func (c *Client) AppLogs(ref string, tail int, previous bool) (string, error) {
	query := url.Values{}
	query.Set("tail", fmt.Sprint(tail))
	query.Set("previous", fmt.Sprint(previous))
	var logs string
	err := c.call(apiCall{
		method:    http.MethodGet,
		path:      appPath(ref, "/logs?"+query.Encode()),
		missing:   missingApps,
		bodyLimit: logsLimit,
	}, func(body []byte) error {
		logs = string(body)
		return nil
	})
	return logs, err
}

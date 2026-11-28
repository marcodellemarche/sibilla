package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
)

// Organization is one row of GET /v1/organizations. The platform answers the
// slug as the id, which is what a create names.
type Organization struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Organizations lists the organizations of the token's user.
func (c *Client) Organizations() ([]Organization, error) {
	var organizations []Organization
	if err := c.get("/v1/organizations", &organizations); err != nil {
		return nil, err
	}
	return organizations, nil
}

// errNotAProject is a 2xx that is not the project the route promises.
var errNotAProject = errors.New("the answer is not a project")

// decodeProject reads a project answer, which has to name its ref.
func decodeProject(into *Project) func([]byte) error {
	return func(answer []byte) error {
		if err := json.Unmarshal(answer, into); err != nil {
			return err
		}
		if into.Ref == "" {
			return errNotAProject
		}
		return nil
	}
}

// CreateProject creates a project in an organization. Without a backend the
// body says so with the platform's own "backend": false, which the official
// schema does not have; with one the body is the official CLI's.
func (c *Client) CreateProject(name, organization string, backend bool) (Project, error) {
	fields := map[string]any{"name": name, "organization_slug": organization}
	if !backend {
		fields["backend"] = false
	}
	body, err := json.Marshal(fields)
	if err != nil {
		return Project{}, err
	}
	var project Project
	err = c.call(apiCall{
		method:          http.MethodPost,
		path:            "/v1/projects",
		body:            bytes.NewReader(body),
		contentLength:   int64(len(body)),
		contentType:     "application/json",
		mayHaveHappened: "the project may have been created",
		check:           "run sibilla projects to check",
		missing:         "project creates",
		expected:        "a project",
	}, decodeProject(&project))
	if err != nil {
		return Project{}, err
	}
	return project, nil
}

func backendPath(ref string) string {
	return "/platform/projects/" + ref + "/backend"
}

// AddBackend asks the platform to install a backend for a project that has
// none.
func (c *Client) AddBackend(ref string) (Project, error) {
	var project Project
	err := c.call(apiCall{
		method:          http.MethodPost,
		path:            backendPath(ref),
		mayHaveHappened: "the backend may be coming up",
		check:           "run sibilla backend to check",
		missing:         "projects without a backend",
		expected:        "a project",
	}, decodeProject(&project))
	if err != nil {
		return Project{}, err
	}
	return project, nil
}

// RemoveBackend asks the platform to take a project's backend down. name is the
// project's name, typed back; withoutCopy says the data may be lost, which only
// an install without backups takes.
func (c *Client) RemoveBackend(ref, name string, withoutCopy bool) (Project, error) {
	fields := map[string]any{"name": name}
	if withoutCopy {
		fields["without_copy"] = true
	}
	body, err := json.Marshal(fields)
	if err != nil {
		return Project{}, err
	}
	var project Project
	err = c.call(apiCall{
		method:          http.MethodDelete,
		path:            backendPath(ref),
		body:            bytes.NewReader(body),
		contentLength:   int64(len(body)),
		contentType:     "application/json",
		mayHaveHappened: "the backend may be going",
		check:           "run sibilla backend to check",
		missing:         "backend removals",
		expected:        "a project",
	}, decodeProject(&project))
	if err != nil {
		return Project{}, err
	}
	return project, nil
}

// Backups is the part of GET /platform/projects/{ref}/backups a removal reads:
// whether the install keeps backups, so a final copy can be taken.
type Backups struct {
	Enabled bool `json:"enabled"`
}

// Backups asks whether the project's backend is backed up.
func (c *Client) Backups(ref string) (Backups, error) {
	var backups Backups
	err := c.call(apiCall{
		method:  http.MethodGet,
		path:    "/platform/projects/" + ref + "/backups",
		missing: "backups",
	}, func(answer []byte) error {
		return json.Unmarshal(answer, &backups)
	})
	if err != nil {
		return Backups{}, err
	}
	return backups, nil
}

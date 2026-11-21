package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"sibilla/internal/engine"
	"sibilla/internal/store"
)

// engineBackend is the part of the engine the routes and the reconciler use.
// The API holds this instead of the engine itself so the tests can run against
// a fake.
type engineBackend interface {
	Create(ctx context.Context, ref string, params engine.CreateParams) error
	SyncToken(ctx context.Context, ref string) (string, error)
	Status(ctx context.Context, ref string) (engine.Status, error)
	Keys(ctx context.Context, ref string) (engine.Keys, error)
	Delete(ctx context.Context, ref string) error
	CreateLoginRole(ctx context.Context, ref string, ttl time.Duration) (engine.LoginRole, error)
	Secrets(ctx context.Context, ref string) ([]engine.Secret, error)
	SetSecrets(ctx context.Context, ref string, values map[string]string) error
	DeleteSecrets(ctx context.Context, ref string, names []string) error
	Query(ctx context.Context, ref string, query string, parameters []any, readOnly bool) (engine.QueryResult, error)
	Migrations(ctx context.Context, ref string) ([]engine.Migration, error)
	ApplyMigration(ctx context.Context, ref, name, query string) (engine.Migration, error)
	TypeScriptTypes(ctx context.Context, ref string, includedSchemas []string) (string, error)
	EnvoyAuth(ctx context.Context, ref string) (engine.EnvoyAuth, error)
	EnvoyURL(ref string) string
}

// managementStatus maps a store status to the value the Management API
// publishes for it. A deleted project is not found and never reaches a
// response.
func managementStatus(status store.ProjectStatus) string {
	switch status {
	case store.ProjectCreating:
		return "COMING_UP"
	case store.ProjectHealthy:
		return "ACTIVE_HEALTHY"
	case store.ProjectFailed:
		return "INIT_FAILED"
	case store.ProjectUpgrading:
		return "UPGRADING"
	case store.ProjectDeleting:
		return "GOING_DOWN"
	case store.ProjectDeleted:
		return "REMOVED"
	default:
		return "UNKNOWN"
	}
}

// projectDatabase is the database block of V1ProjectWithDatabaseResponse.
type projectDatabase struct {
	Host           string `json:"host"`
	Version        string `json:"version"`
	PostgresEngine string `json:"postgres_engine"`
	ReleaseChannel string `json:"release_channel"`
}

// projectResponse is V1ProjectWithDatabaseResponse: every field is required
// there, and the CLI decodes against that schema. The database block is absent
// from V1ProjectResponse, which is what POST answers with.
type projectResponse struct {
	ID               string           `json:"id"`
	Ref              string           `json:"ref"`
	OrganizationID   string           `json:"organization_id"`
	OrganizationSlug string           `json:"organization_slug"`
	Name             string           `json:"name"`
	Region           string           `json:"region"`
	CreatedAt        string           `json:"created_at"`
	Status           string           `json:"status"`
	Database         *projectDatabase `json:"database,omitempty"`
}

// deletedProjectResponse is V1ProjectRefResponse, the answer to DELETE. Our
// projects have no integer id, so id is 0.
type deletedProjectResponse struct {
	ID   int64  `json:"id"`
	Ref  string `json:"ref"`
	Name string `json:"name"`
}

// apiKeyResponse is ApiKeyResponse: only name is required, and api_key is null
// unless the caller asked to reveal it.
type apiKeyResponse struct {
	Name              string         `json:"name"`
	APIKey            *string        `json:"api_key"`
	Type              string         `json:"type"`
	SecretJWTTemplate map[string]any `json:"secret_jwt_template,omitempty"`
}

// render builds the response for a project. The organization is read once per
// project, because the schema wants both its id and its slug.
func (a *api) render(ctx context.Context, project store.Project) (projectResponse, error) {
	org, err := a.backend.OrganizationByID(ctx, project.OrganizationID)
	if err != nil {
		return projectResponse{}, err
	}
	response := projectResponse{
		ID:               project.Ref,
		Ref:              project.Ref,
		OrganizationID:   org.ID.String(),
		OrganizationSlug: org.Slug,
		Name:             project.Name,
		Region:           project.Region,
		CreatedAt:        project.CreatedAt.UTC().Format(time.RFC3339),
		Status:           managementStatus(project.Status),
		Database: &projectDatabase{
			Host:           "db." + project.Ref + "." + a.projectDomain,
			Version:        a.versions.ProjectPostgresVersion,
			PostgresEngine: postgresEngine(a.versions.ProjectPostgresVersion),
			ReleaseChannel: "ga",
		},
	}
	return response, nil
}

// postgresEngine is the major version of a pinned image tag such as
// 17.6.1.136: the value the Management API reports as postgres_engine.
func postgresEngine(version string) string {
	major, _, _ := strings.Cut(version, ".")
	return major
}

func (a *api) handleProjectsList(w http.ResponseWriter, r *http.Request, user store.User) {
	projects, err := a.backend.ProjectsForUser(r.Context(), user.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot read the projects")
		return
	}
	response := make([]projectResponse, 0, len(projects))
	for _, project := range projects {
		rendered, err := a.render(r.Context(), project)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "cannot read the projects")
			return
		}
		response = append(response, rendered)
	}
	writeJSON(w, http.StatusOK, response)
}

// createProjectBody is the part of V1CreateProjectBody we act on. The CLI sends
// more (instance size, release channel, ...), and a field we do not act on is
// ignored rather than refused.
type createProjectBody struct {
	Name             string  `json:"name"`
	OrganizationSlug string  `json:"organization_slug"`
	OrganizationID   string  `json:"organization_id"`
	Region           string  `json:"region"`
	DBPass           *string `json:"db_pass"`
}

func (a *api) handleProjectCreate(w http.ResponseWriter, r *http.Request, user store.User) {
	var body createProjectBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "the request body is not valid JSON")
		return
	}
	if body.DBPass != nil && *body.DBPass != "" {
		writeError(w, http.StatusBadRequest,
			"the platform generates the database password, so db_pass cannot be set")
		return
	}

	// organization_slug is the current field, organization_id the deprecated one
	// the spec still accepts.
	named := strings.TrimSpace(body.OrganizationSlug)
	if named == "" {
		named = strings.TrimSpace(body.OrganizationID)
	}
	if named == "" {
		writeError(w, http.StatusBadRequest, "organization_slug is required")
		return
	}
	org, err := a.backend.OrganizationBySlugOrID(r.Context(), named)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "organization "+named+" does not exist")
			return
		}
		writeError(w, http.StatusInternalServerError, "cannot read the organization")
		return
	}
	member, err := a.backend.UserIsMember(r.Context(), org.ID, user.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot check the organization membership")
		return
	}
	if !member {
		writeError(w, http.StatusForbidden, "you are not a member of organization "+org.Slug)
		return
	}

	region := strings.TrimSpace(body.Region)
	if region == "" {
		// A single cluster serves every project, so the region is a label the
		// client may set and nothing depends on it.
		region = "local"
	}

	project, err := a.backend.CreateProject(r.Context(), store.Actor{UserID: user.ID}, store.CreateProjectParams{
		OrganizationID: org.ID,
		Name:           body.Name,
		Region:         region,
	})
	switch {
	case errors.Is(err, store.ErrQuotaExceeded):
		writeError(w, http.StatusForbidden, "organization "+org.Slug+" has reached its project quota")
		return
	case errors.Is(err, store.ErrNotMember):
		writeError(w, http.StatusForbidden, "you are not a member of organization "+org.Slug)
		return
	case errors.Is(err, store.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, err.Error())
		return
	case err != nil:
		a.logger.Printf("create a project in %s: %v", org.Slug, err)
		writeError(w, http.StatusInternalServerError, "cannot create the project")
		return
	}

	response, err := a.render(r.Context(), project)
	if err != nil {
		a.logger.Printf("render project %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot read the project")
		return
	}
	response.Database = nil
	writeJSON(w, http.StatusCreated, response)
}

func (a *api) handleProjectGet(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.projectForUser(w, r, user)
	if !ok {
		return
	}
	response, err := a.render(r.Context(), project)
	if err != nil {
		a.logger.Printf("render project %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot read the project")
		return
	}
	writeJSON(w, http.StatusOK, response)
}

func (a *api) handleProjectDelete(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.projectForUser(w, r, user)
	if !ok {
		return
	}
	if project.Status != store.ProjectDeleting {
		if _, err := a.backend.SetProjectStatus(r.Context(), store.Actor{UserID: user.ID},
			project.Ref, store.ProjectDeleting); err != nil {
			a.logger.Printf("move %s to deleting: %v", project.Ref, err)
			writeError(w, http.StatusInternalServerError, "cannot delete the project")
			return
		}
	}
	writeJSON(w, http.StatusOK, deletedProjectResponse{Ref: project.Ref, Name: project.Name})
}

// handleProjectAPIKeys answers the keys `link` reads. The values come from the
// project's secrets in the cluster, so the project has to be healthy first.
func (a *api) handleProjectAPIKeys(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.projectForUser(w, r, user)
	if !ok {
		return
	}
	if project.Status != store.ProjectHealthy {
		writeError(w, http.StatusConflict,
			"project "+project.Ref+" is "+managementStatus(project.Status)+", its keys are not ready")
		return
	}

	keys, err := a.engine.Keys(r.Context(), project.Ref)
	if err != nil {
		a.logger.Printf("read the keys of %s: %v", project.Ref, err)
		writeError(w, http.StatusServiceUnavailable, "cannot read the project's keys right now")
		return
	}

	reveal := false
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("reveal"))) {
	case "true", "1", "yes", "on", "y", "enabled":
		reveal = true
	}

	// The legacy HS256 JWTs come first: an older client sends either as the
	// apikey header. The publishable and secret keys are the newer pair, and
	// the secret one carries the JWT template that tells a client it acts as
	// service_role.
	response := []apiKeyResponse{
		{Name: "anon", Type: "legacy", APIKey: maybeSecret(keys.AnonKey, reveal)},
		{Name: "service_role", Type: "legacy", APIKey: maybeSecret(keys.ServiceKey, reveal)},
		{Name: "default", Type: "publishable", APIKey: maybeSecret(keys.PublishableKey, reveal)},
		{
			Name:              "default",
			Type:              "secret",
			APIKey:            maybeSecret(keys.SecretKey, reveal),
			SecretJWTTemplate: map[string]any{"role": "service_role"},
		},
	}
	writeJSON(w, http.StatusOK, response)
}

// maybeSecret hides a key value unless the caller asked to reveal it.
func maybeSecret(value string, reveal bool) *string {
	if !reveal {
		return nil
	}
	return &value
}

// handleStorageConfig is the constant answer `link` reads. Every feature listed
// is off: the project chart enables none of them.
func (a *api) handleStorageConfig(w http.ResponseWriter, r *http.Request, user store.User) {
	if _, ok := a.projectForUser(w, r, user); !ok {
		return
	}
	enabled := func(on bool) map[string]any { return map[string]any{"enabled": on} }
	writeJSON(w, http.StatusOK, map[string]any{
		"fileSizeLimit": 52428800,
		"features": map[string]any{
			"imageTransformation": enabled(false),
			"s3Protocol":          enabled(false),
			"purgeCache":          enabled(false),
			"icebergCatalog": map[string]any{
				"enabled": false, "maxNamespaces": 0, "maxTables": 0, "maxCatalogs": 0,
			},
			"vectorBuckets": map[string]any{
				"enabled": false, "maxBuckets": 0, "maxIndexes": 0,
			},
		},
		"capabilities": map[string]any{
			"list_v2": false, "iceberg_catalog": false, "object_versioning": false,
		},
		"external":         map[string]any{"upstreamTarget": "main"},
		"migrationVersion": nil,
	})
}

// handlePoolerConfig answers with no pooler: the project chart runs the stack
// without Supavisor, so there is no pooler configuration to report and `link`
// writes no pooler URL.
func (a *api) handlePoolerConfig(w http.ResponseWriter, r *http.Request, user store.User) {
	if _, ok := a.projectForUser(w, r, user); !ok {
		return
	}
	writeJSON(w, http.StatusOK, []any{})
}

// projectForUser reads the project a route names and checks the user may see
// it: another organization's project, an unknown ref and a deleted project are
// all 404, so a ref does not leak.
func (a *api) projectForUser(w http.ResponseWriter, r *http.Request, user store.User) (store.Project, bool) {
	ref := r.PathValue("ref")
	project, err := a.backend.ProjectByRef(r.Context(), ref)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			a.logger.Printf("read project %s: %v", ref, err)
			writeError(w, http.StatusInternalServerError, "cannot read the project")
			return store.Project{}, false
		}
		writeError(w, http.StatusNotFound, "project not found")
		return store.Project{}, false
	}
	if project.Status == store.ProjectDeleted {
		writeError(w, http.StatusNotFound, "project not found")
		return store.Project{}, false
	}
	member, err := a.backend.UserIsMember(r.Context(), project.OrganizationID, user.ID)
	if err != nil {
		a.logger.Printf("check the membership of %s: %v", ref, err)
		writeError(w, http.StatusInternalServerError, "cannot check the organization membership")
		return store.Project{}, false
	}
	if !member {
		writeError(w, http.StatusNotFound, "project not found")
		return store.Project{}, false
	}
	return project, true
}

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	ApplySettings(ctx context.Context, ref string, generation int, auth engine.AuthSettings) error
	PlatformGeneration() string
	EnsureSMTP(ctx context.Context, ref string) (bool, error)
	WriteFunctionsMainConfigMap(ctx context.Context, ref string) error
	PublicURL(ref string) string
	SiteURL(ref string) string
	SiteHost(ref string) string
	HostURL(host string) string
	CustomDomains() bool
	SyncDomains(ctx context.Context, wanted func(context.Context) ([]engine.Domain, error)) error
	SyncSites(ctx context.Context, wanted func(context.Context) ([]engine.Site, error)) error
	SiteCertificateReady(ctx context.Context, ref string) (bool, string, error)
	DomainStates(ctx context.Context, hosts []string) (map[string]engine.DomainState, error)
	SyncToken(ctx context.Context, ref string) (string, error)
	Status(ctx context.Context, ref string) (engine.Status, error)
	Serving(ctx context.Context, ref string) (bool, string, error)
	Keys(ctx context.Context, ref string) (engine.Keys, error)
	Delete(ctx context.Context, ref string) error
	StackPresent(ctx context.Context, ref string) (bool, error)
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
	BackupStatus(ctx context.Context, ref string) (engine.BackupStatus, error)
	BackupsOn() bool
	FenceBackend(ctx context.Context, ref string) error
	LiftFence(ctx context.Context, ref string) error
	CloseArchive(ctx context.Context, ref string, generation int) (engine.ClosedArchive, error)
	Apps() bool
	ApplyApp(ctx context.Context, app engine.App) error
	RemoveApp(ctx context.Context, ref string) error
	AppRefs(ctx context.Context) ([]string, error)
	AppStateOf(ctx context.Context, ref string, deploy int) (engine.AppState, error)
	AppLogs(ctx context.Context, ref string, tail int64, previous bool) (string, error)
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
	case store.ProjectNoBackend:
		return "INACTIVE"
	case store.ProjectRemovingBackend:
		return "PAUSING"
	case store.ProjectAwaitingRestore:
		return "RESTORING"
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
	ID                string         `json:"id"`
	Type              string         `json:"type"`
	Prefix            *string        `json:"prefix"`
	SecretJWTTemplate map[string]any `json:"secret_jwt_template,omitempty"`
	InsertedAt        string         `json:"inserted_at"`
	UpdatedAt         string         `json:"updated_at"`
}

// signingKeyResponse is SigningKey: the Management API requires every field.
type signingKeyResponse struct {
	ID        string          `json:"id"`
	Algorithm string          `json:"algorithm"`
	Status    string          `json:"status"`
	PublicJWK json.RawMessage `json:"public_jwk"`
	CreatedAt string          `json:"created_at"`
	UpdatedAt string          `json:"updated_at"`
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
// ignored rather than refused. Backend is ours, not the official schema's: the
// official CLI never sends it, and false makes a project that is only a site.
type createProjectBody struct {
	Name             string          `json:"name"`
	OrganizationSlug string          `json:"organization_slug"`
	OrganizationID   string          `json:"organization_id"`
	Region           string          `json:"region"`
	DBPass           *string         `json:"db_pass"`
	Backend          json.RawMessage `json:"backend"`
}

// wantsBackend reads the backend field: absent or null is today's create.
func (body createProjectBody) wantsBackend() (bool, error) {
	if len(body.Backend) == 0 || string(body.Backend) == "null" {
		return true, nil
	}
	var backend bool
	if err := json.Unmarshal(body.Backend, &backend); err != nil {
		return false, errors.New("backend must be true or false")
	}
	return backend, nil
}

func (a *api) handleProjectCreate(w http.ResponseWriter, r *http.Request, user store.User) {
	var body createProjectBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "the request body is not valid JSON")
		return
	}
	backend, err := body.wantsBackend()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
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
		NoBackend:      !backend,
	})
	switch {
	case errors.Is(err, store.ErrQuotaExceeded):
		writeError(w, http.StatusForbidden, quotaMessage(org))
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

	a.syncSitesNow(r.Context())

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
		a.syncSitesNow(r.Context())
	}
	writeJSON(w, http.StatusOK, deletedProjectResponse{Ref: project.Ref, Name: project.Name})
}

// quotaMessage is the refusal of one backend more than an organization's
// max_projects, on a create and on an add.
func quotaMessage(org store.Organization) string {
	return "organization " + org.Slug + " has reached its project quota; a project without a backend does not count"
}

// handleBackendAdd gives a project with no backend its stack, on the same ref:
// the row moves to creating and the reconciler installs it as for a new project.
func (a *api) handleBackendAdd(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.projectForUser(w, r, user)
	if !ok {
		return
	}
	added, err := a.backend.AddBackend(r.Context(), store.Actor{UserID: user.ID}, project.Ref)
	switch {
	case errors.Is(err, store.ErrInvalidTransition):
		// The row under the lock is the one that counts, so the status named is
		// read again.
		if current, readErr := a.backend.ProjectByRef(r.Context(), project.Ref); readErr == nil {
			project = current
		}
		writeError(w, http.StatusConflict, "project "+project.Name+" ("+project.Ref+") is "+string(project.Status)+
			": only a project with no backend can get one")
		return
	case errors.Is(err, store.ErrQuotaExceeded):
		org, orgErr := a.backend.OrganizationByID(r.Context(), project.OrganizationID)
		if orgErr != nil {
			a.logger.Printf("read the organization of %s: %v", project.Ref, orgErr)
			writeError(w, http.StatusInternalServerError, "cannot add the backend")
			return
		}
		writeError(w, http.StatusForbidden, quotaMessage(org))
		return
	case err != nil:
		a.logger.Printf("add a backend to %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot add the backend")
		return
	}

	response, err := a.render(r.Context(), added)
	if err != nil {
		a.logger.Printf("render project %s: %v", added.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot read the project")
		return
	}
	writeJSON(w, http.StatusAccepted, response)
}

// revealQuery reads the reveal parameter, which hides the values unless the
// caller asks for them the way `link` does.
func revealQuery(r *http.Request) bool {
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("reveal"))) {
	case "true", "1", "yes", "on", "y", "enabled":
		return true
	}
	return false
}

// apiKeysOf answers the key list of a healthy project: first the legacy
// HS256 JWTs, then the newer pair. The values come from the project's secrets
// in the cluster, so a project that is not healthy answers 409 beforehand.
func (a *api) apiKeysOf(ctx context.Context, project store.Project, reveal bool) ([]apiKeyResponse, error) {
	keys, err := a.engine.Keys(ctx, project.Ref)
	if err != nil {
		return nil, err
	}
	at := keys.CreatedAt.UTC().Format(time.RFC3339)
	publishablePrefix := "sb_publishable_"
	secretPrefix := "sb_secret_"
	// The legacy keys are named by role and answer by name; of the newer pair
	// only the id is stable, which is what the {id} route answers by.
	return []apiKeyResponse{
		{Name: "anon", Type: "legacy", ID: "anon", APIKey: maybeSecret(keys.AnonKey, reveal), InsertedAt: at, UpdatedAt: at},
		{Name: "service_role", Type: "legacy", ID: "service_role", APIKey: maybeSecret(keys.ServiceKey, reveal), InsertedAt: at, UpdatedAt: at},
		{
			Name: "default", Type: "publishable", ID: apiKeyID(project.Ref, "publishable").String(),
			APIKey: maybeSecret(keys.PublishableKey, reveal), Prefix: &publishablePrefix, InsertedAt: at, UpdatedAt: at,
		},
		{
			Name: "default", Type: "secret", ID: apiKeyID(project.Ref, "secret").String(),
			APIKey: maybeSecret(keys.SecretKey, reveal), Prefix: &secretPrefix,
			SecretJWTTemplate: map[string]any{"role": "service_role"}, InsertedAt: at, UpdatedAt: at,
		},
	}, nil
}

// healthyKeysProject is the project check every key route starts with: a
// member of another organization and an unknown ref get 404, a project that
// is not healthy gets 409.
func (a *api) healthyKeysProject(w http.ResponseWriter, r *http.Request, user store.User) (store.Project, bool) {
	project, ok := a.backendProject(w, r, user)
	if !ok {
		return store.Project{}, false
	}
	if project.Status != store.ProjectHealthy {
		writeError(w, http.StatusConflict,
			"project "+project.Ref+" is "+managementStatus(project.Status)+", its keys are not ready")
		return store.Project{}, false
	}
	return project, true
}

// handleProjectAPIKeys answers the keys `link` reads.
func (a *api) handleProjectAPIKeys(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.healthyKeysProject(w, r, user)
	if !ok {
		return
	}
	response, err := a.apiKeysOf(r.Context(), project, revealQuery(r))
	if err != nil {
		a.logger.Printf("read the keys of %s: %v", project.Ref, err)
		writeError(w, http.StatusServiceUnavailable, "cannot read the project's keys right now")
		return
	}
	writeJSON(w, http.StatusOK, response)
}

// handleProjectAPIKey answers one key of the list by its id. The legacy keys
// answer by their name; the publishable and secret ones by their id, and any
// other id is a key the project does not have.
func (a *api) handleProjectAPIKey(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.healthyKeysProject(w, r, user)
	if !ok {
		return
	}
	keys, err := a.apiKeysOf(r.Context(), project, revealQuery(r))
	if err != nil {
		a.logger.Printf("read the keys of %s: %v", project.Ref, err)
		writeError(w, http.StatusServiceUnavailable, "cannot read the project's keys right now")
		return
	}
	wanted := r.PathValue("id")
	for _, key := range keys {
		if key.ID == wanted {
			writeJSON(w, http.StatusOK, key)
			return
		}
	}
	writeError(w, http.StatusNotFound, "api key not found")
}

// maybeSecret hides a key value unless the caller asked to reveal it.
func maybeSecret(value string, reveal bool) *string {
	if !reveal {
		return nil
	}
	return &value
}

// signingKeysOf reads a healthy project's signing keys and answers them in
// the Management API's shape: the ES256 key in use, then the HS256 one that
// tokens are still accepted from.
func (a *api) signingKeysOf(ctx context.Context, project store.Project) ([]signingKeyResponse, error) {
	keys, err := a.engine.Keys(ctx, project.Ref)
	if err != nil {
		return nil, err
	}
	at := keys.CreatedAt.UTC().Format(time.RFC3339)
	var response []signingKeyResponse
	for _, key := range keys.SigningKeys {
		if key.Algorithm != "ES256" && key.Algorithm != "HS256" {
			return nil, fmt.Errorf("unexpected signing key algorithm %q", key.Algorithm)
		}
		entry := signingKeyResponse{
			ID:        signingKeyID(project.Ref, keyIdentityOf(key)).String(),
			Algorithm: key.Algorithm,
			CreatedAt: at,
			UpdatedAt: at,
		}
		if key.Algorithm == "ES256" {
			entry.Status = "in_use"
			entry.PublicJWK = key.PublicJWK
		} else {
			// Tokens signed with it are still accepted, which is what
			// previously_used means; the secret itself is never answered.
			entry.Status = "previously_used"
		}
		response = append(response, entry)
	}
	return response, nil
}

// keyIdentityOf is what the signing key's stable id is derived from: the
// kid of the ES256 one, the fixed word for the HS256 one.
func keyIdentityOf(key engine.SigningKey) string {
	if key.Algorithm != "ES256" {
		return "legacy"
	}
	return key.KeyID
}

// handleSigningKeys answers the project's signing keys, read only.
func (a *api) handleSigningKeys(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.healthyKeysProject(w, r, user)
	if !ok {
		return
	}
	keys, err := a.signingKeysOf(r.Context(), project)
	if err != nil {
		a.logger.Printf("read the signing keys of %s: %v", project.Ref, err)
		writeError(w, http.StatusServiceUnavailable, "cannot read the project's signing keys right now")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": keys})
}

// handleSigningKey answers one signing key by its id, the legacy HS256 one by
// the word legacy.
func (a *api) handleSigningKey(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.healthyKeysProject(w, r, user)
	if !ok {
		return
	}
	keys, err := a.signingKeysOf(r.Context(), project)
	if err != nil {
		a.logger.Printf("read the signing keys of %s: %v", project.Ref, err)
		writeError(w, http.StatusServiceUnavailable, "cannot read the project's signing keys right now")
		return
	}
	wanted := r.PathValue("id")
	for _, key := range keys {
		found := key.ID == wanted
		// "legacy" names the HS256 key, the one tokens are still
		// accepted from: its own id is the derived UUID.
		if wanted == "legacy" && key.Algorithm == "HS256" {
			found = true
		}
		if found {
			writeJSON(w, http.StatusOK, key)
			return
		}
	}
	writeError(w, http.StatusNotFound, "signing key not found")
}

// handleStorageConfig is the constant answer `link` reads. Every feature listed
// is off: the project chart enables none of them.
func (a *api) handleStorageConfig(w http.ResponseWriter, r *http.Request, user store.User) {
	if _, ok := a.backendProject(w, r, user); !ok {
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
	if _, ok := a.backendProject(w, r, user); !ok {
		return
	}
	writeJSON(w, http.StatusOK, []any{})
}

// backendProject is projectForUser for a route that needs the project's stack.
// A project with no backend, or losing it, answers the one 409 every such
// route shares; any other status goes on to the route's own checks.
func (a *api) backendProject(w http.ResponseWriter, r *http.Request, user store.User) (store.Project, bool) {
	project, ok := a.projectForUser(w, r, user)
	if !ok {
		return store.Project{}, false
	}
	if !project.Status.HasBackend() {
		writeError(w, http.StatusConflict, noBackendMessage(project))
		return store.Project{}, false
	}
	return project, true
}

// noBackendMessage is what every backend route answers for a project that has
// no backend.
func noBackendMessage(project store.Project) string {
	if project.Status == store.ProjectAwaitingRestore {
		return "the backend of project " + project.Name + " (" + project.Ref + ") is waiting to be restored from its backups"
	}
	return "project " + project.Name + " (" + project.Ref + ") has no backend: add one from the console or with sibilla backend add"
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

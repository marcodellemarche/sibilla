// Package main is the platform API: authentication by access token, the
// Management API routes the CLI needs, and a health check on the store.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"sibilla/deploy"
	"sibilla/internal/appimage"
	"sibilla/internal/clientaddr"
	"sibilla/internal/store"
)

// backend is the part of the store the routes use. The API holds this instead
// of the store itself so the tests can run the HTTP layer against a fake.
type backend interface {
	Ping(ctx context.Context) error
	Authenticate(ctx context.Context, token string) (store.User, store.AccessToken, error)
	OrganizationsForUser(ctx context.Context, userID uuid.UUID) ([]store.OrganizationMembership, error)
	OrganizationByID(ctx context.Context, id uuid.UUID) (store.Organization, error)
	OrganizationBySlugOrID(ctx context.Context, value string) (store.Organization, error)
	UserIsMember(ctx context.Context, organizationID, userID uuid.UUID) (bool, error)
	ProjectsForUser(ctx context.Context, userID uuid.UUID) ([]store.Project, error)
	ProjectByRef(ctx context.Context, ref string) (store.Project, error)
	CreateProject(ctx context.Context, actor store.Actor, params store.CreateProjectParams) (store.Project, error)
	SetProjectStatus(ctx context.Context, actor store.Actor, ref string, status store.ProjectStatus) (store.Project, error)
	AddBackend(ctx context.Context, actor store.Actor, ref string) (store.Project, error)
	RemoveBackend(ctx context.Context, actor store.Actor, ref string, backupsOn bool) (store.Project, store.BackendRemoval, error)
	BackendRemovalOf(ctx context.Context, ref string) (store.BackendRemoval, error)
	MarkBackendClosed(ctx context.Context, ref string, details map[string]any) error
	FinishBackendRemoval(ctx context.Context, ref string) (store.Project, error)
	MarkAwaitingRestore(ctx context.Context, ref, reason string) (store.Project, error)
	SetProjectStatusWithReason(ctx context.Context, actor store.Actor, ref string, status store.ProjectStatus, reason string) (store.Project, error)
	ProjectAuthSettings(ctx context.Context, ref string) (store.ProjectAuthSettings, error)
	SetProjectAuthSettings(ctx context.Context, actor store.Actor, ref string, params store.ProjectAuthSettingsParams) (store.ProjectAuthSettings, error)
	ProjectMailSettings(ctx context.Context, ref string) (store.MailSettings, error)
	ProjectMailTemplate(ctx context.Context, ref, kind string) (string, error)
	ProjectsWithPendingSettings(ctx context.Context) ([]store.Project, error)
	MarkAuthSettingsApplied(ctx context.Context, ref string, revision int) (store.ProjectAuthSettings, error)
	SMTPRevisions(ctx context.Context, ref string) (int, int, error)
	MarkSMTPSettingsApplied(ctx context.Context, ref string, revision int) error
	PlatformRevision(ctx context.Context, ref string) (int, int, error)
	MarkPlatformApplied(ctx context.Context, ref string, revision int) error
	MarkProjectDeleted(ctx context.Context, actor store.Actor, ref string) (store.Project, error)
	ProjectsByStatus(ctx context.Context, statuses ...store.ProjectStatus) ([]store.Project, error)
	FunctionsForProject(ctx context.Context, projectRef string) ([]store.Function, error)
	FunctionBySlug(ctx context.Context, projectRef, slug string) (store.Function, error)
	FunctionBody(ctx context.Context, projectRef, slug string) ([]byte, error)
	FunctionFiles(ctx context.Context, projectRef, slug string) (map[string][]byte, error)
	CreateFunctionBundle(ctx context.Context, actor store.Actor, projectRef string, bundle store.FunctionBundle) (store.Function, error)
	UpdateFunctionBundle(ctx context.Context, actor store.Actor, projectRef, slug string, bundle store.FunctionBundle) (store.Function, error)
	DeployFunctionSources(ctx context.Context, actor store.Actor, projectRef string, sources store.FunctionSources) (store.Function, error)
	UpdateFunctionMetadata(ctx context.Context, actor store.Actor, projectRef string, items []store.FunctionMetadata) ([]store.Function, error)
	DeleteFunction(ctx context.Context, actor store.Actor, projectRef, slug string) (store.Function, error)
	ProjectSite(ctx context.Context, projectRef string) (store.ProjectSite, error)
	DeploySite(ctx context.Context, actor store.Actor, projectRef string, input store.SiteDeployInput) (store.SiteDeploy, error)
	RollbackSite(ctx context.Context, actor store.Actor, projectRef string, number int) (store.SiteDeploy, error)
	DeploySiteImage(ctx context.Context, actor store.Actor, projectRef string, input store.ImageDeployInput) (store.SiteDeploy, error)
	SiteDeployByNumber(ctx context.Context, projectRef string, number int) (store.SiteDeploy, error)
	AppTargets(ctx context.Context) ([]store.AppTarget, error)
	MarkAppReady(ctx context.Context, projectRef string, number int) error
	FailAppDeploy(ctx context.Context, projectRef string, number int, reason string) error
	AppVariables(ctx context.Context, projectRef string) ([]store.AppVariable, error)
	SetAppVariables(ctx context.Context, actor store.Actor, projectRef string, set map[string]string, unset []string) ([]store.AppVariable, error)
	AppRegistryOf(ctx context.Context, projectRef string) (store.AppRegistry, error)
	SetAppRegistry(ctx context.Context, actor store.Actor, projectRef string, registry store.AppRegistry) (store.AppRegistry, error)
	DeleteAppRegistry(ctx context.Context, actor store.Actor, projectRef string) error
	SiteDomains(ctx context.Context, projectRef string) ([]store.SiteDomain, error)
	ServedSiteDomains(ctx context.Context) ([]store.SiteDomain, error)
	ServedSites(ctx context.Context) ([]store.ServedSite, error)
	AddSiteDomain(ctx context.Context, actor store.Actor, projectRef, host string) (store.SiteDomain, error)
	RemoveSiteDomain(ctx context.Context, actor store.Actor, projectRef, host string) error
	RecordAudit(ctx context.Context, actor store.Actor, organizationID uuid.UUID, projectRef, action string, details map[string]any) error
	PasswordHash(ctx context.Context, email string) (store.User, string, error)
	SetPassword(ctx context.Context, actor store.Actor, userID uuid.UUID, hash string) error
	RecordSignIn(ctx context.Context, actor store.Actor) error
	RecordFailedSignIn(ctx context.Context, email, reason string) error
	TokensForUser(ctx context.Context, userID uuid.UUID) ([]store.AccessToken, error)
	IssueToken(ctx context.Context, actor store.Actor, params store.IssueTokenParams) (store.AccessToken, string, error)
	RevokeToken(ctx context.Context, actor store.Actor, tokenID uuid.UUID) error
	SyncTokenProject(ctx context.Context, token, projectRef string) (store.Project, error)
	EnsureSyncToken(ctx context.Context, projectRef, digest string) (string, error)
}

// publicURL is how a project's host is addressed from outside: the scheme, the
// domain under it and the port, when it is not the default one.
type publicURL struct {
	Scheme string
	Domain string
	Port   int
}

// api is the HTTP server over the platform store.
type api struct {
	backend backend
	engine  engineBackend
	logger  *log.Logger
	// projectDomain and versions build the fields of a project response we
	// cannot read from the store: its host and its pinned database version.
	projectDomain string
	versions      deploy.Versions
	// publicURL builds the Studio host names and addresses.
	publicURL publicURL
	// studio keeps the Studio tickets and sessions in memory.
	studio    *studioStore
	envoyAuth envoyAuthCache
	// signInLimiter refuses sign-ins past the limits, counted per email and per
	// client address; trustedProxies are the peers that address is read through.
	signInLimiter  *signInLimiter
	trustedProxies clientaddr.Trusted
	// maxAppMemoryMiB is the install's max_app_memory, and resolveImage pins
	// the image an app deploy names.
	maxAppMemoryMiB int
	resolveImage    imageResolver
}

// newAPIHandler builds the routes.
func newAPIHandler(b backend, eng engineBackend, versions deploy.Versions, projectDomain string, logger *log.Logger) http.Handler {
	return newAPIHandlerWithURL(b, eng, versions, publicURL{Scheme: "http", Domain: projectDomain}, logger)
}

// newAPIHandlerWithURL is newAPIHandler with the public addressing a Studio
// host needs.
func newAPIHandlerWithURL(b backend, eng engineBackend, versions deploy.Versions, u publicURL, logger *log.Logger) http.Handler {
	_, handler := newAPIWithURL(b, eng, versions, u, logger)
	return handler
}

// newAPIWithURL builds the routes and hands back the api behind them, for the
// tests that need to move its clock.
func newAPIWithURL(b backend, eng engineBackend, versions deploy.Versions, u publicURL, logger *log.Logger) (*api, http.Handler) {
	a := &api{
		backend:         b,
		engine:          eng,
		versions:        versions,
		projectDomain:   u.Domain,
		publicURL:       u,
		studio:          newStudioStore(),
		logger:          logger,
		signInLimiter:   newSignInLimiter(defaultSignInLimits),
		trustedProxies:  clientaddr.Trusted{clientaddr.PodNetwork},
		maxAppMemoryMiB: defaultMaxAppMemoryMiB,
		resolveImage:    appimage.Resolver{}.Resolve,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", a.handleHealth)
	mux.Handle("GET /v1/organizations", a.withToken(a.handleOrganizations))
	mux.Handle("GET /v1/projects", a.withToken(a.handleProjectsList))
	mux.Handle("POST /v1/projects", a.withToken(a.handleProjectCreate))
	mux.Handle("GET /v1/projects/{ref}", a.withToken(a.handleProjectGet))
	mux.Handle("DELETE /v1/projects/{ref}", a.withToken(a.handleProjectDelete))
	mux.Handle("GET /v1/projects/{ref}/api-keys", a.withToken(a.handleProjectAPIKeys))
	mux.Handle("GET /v1/projects/{ref}/api-keys/{id}", a.withToken(a.handleProjectAPIKey))
	mux.Handle("GET /v1/projects/{ref}/config/auth", a.withToken(a.handleAuthConfigGet))
	mux.Handle("PATCH /v1/projects/{ref}/config/auth", a.withToken(a.handleAuthConfigUpdate))
	mux.Handle("GET /v1/projects/{ref}/config/storage", a.withToken(a.handleStorageConfig))
	mux.Handle("GET /v1/projects/{ref}/config/database/pooler", a.withToken(a.handlePoolerConfig))
	mux.Handle("POST /v1/projects/{ref}/cli/login-role", a.withToken(a.handleLoginRole))
	mux.Handle("GET /v1/projects/{ref}/secrets", a.withToken(a.handleSecretsList))
	mux.Handle("POST /v1/projects/{ref}/secrets", a.withToken(a.handleSecretsSet))
	mux.Handle("DELETE /v1/projects/{ref}/secrets", a.withToken(a.handleSecretsDelete))
	mux.Handle("GET /v1/projects/{ref}/types/typescript", a.withToken(a.handleTypes))

	// The routes the official MCP server's tools call.
	mux.Handle("POST /v1/projects/{ref}/database/query", a.withToken(a.handleQuery))
	mux.Handle("GET /v1/projects/{ref}/database/migrations", a.withToken(a.handleMigrationsList))
	mux.Handle("POST /v1/projects/{ref}/database/migrations", a.withToken(a.handleMigrationsApply))
	mux.Handle("GET /v1/projects/{ref}/api-keys/legacy", a.withToken(a.handleLegacyAPIKeys))
	mux.Handle("GET /v1/projects/{ref}/config/auth/signing-keys", a.withToken(a.handleSigningKeys))
	mux.Handle("GET /v1/projects/{ref}/config/auth/signing-keys/{id}", a.withToken(a.handleSigningKey))
	mux.Handle("GET /v1/projects/{ref}/functions/{slug}/body", a.withToken(a.handleFunctionBody))
	mux.Handle("GET /v1/organizations/{slug}", a.withToken(a.handleOrganizationBySlug))
	mux.Handle("GET /v1/profile", a.withToken(a.handleProfile))
	mux.Handle("GET /v1/projects/{ref}/functions", a.withToken(a.handleFunctionsList))
	mux.Handle("POST /v1/projects/{ref}/functions", a.withToken(a.handleFunctionCreate))
	mux.Handle("PUT /v1/projects/{ref}/functions", a.withToken(a.handleFunctionsBulkUpdate))
	mux.Handle("POST /v1/projects/{ref}/functions/deploy", a.withToken(a.handleFunctionDeploy))
	mux.Handle("GET /v1/projects/{ref}/functions/{slug}", a.withToken(a.handleFunctionGet))
	mux.Handle("PATCH /v1/projects/{ref}/functions/{slug}", a.withToken(a.handleFunctionUpdate))
	mux.Handle("DELETE /v1/projects/{ref}/functions/{slug}", a.withToken(a.handleFunctionDelete))
	mux.HandleFunc("POST /platform/sign-in", a.handleSignIn)
	mux.Handle("POST /platform/sign-out", a.withTokenAndToken(a.handleSignOut))
	mux.Handle("GET /platform/access-tokens", a.withToken(a.handleAccessTokensList))
	mux.Handle("POST /platform/access-tokens", a.withToken(a.handleAccessTokenCreate))
	mux.Handle("DELETE /platform/access-tokens/{id}", a.withToken(a.handleAccessTokenRevoke))
	mux.Handle("POST /platform/projects/{ref}/studio-ticket", a.withToken(a.handleStudioTicket))
	mux.Handle("POST /platform/projects/{ref}/backend", a.withToken(a.handleBackendAdd))
	mux.Handle("DELETE /platform/projects/{ref}/backend", a.withToken(a.handleBackendRemove))
	mux.Handle("GET /platform/projects/{ref}/site", a.withToken(a.handleSiteGet))
	mux.Handle("GET /platform/projects/{ref}/backups", a.withToken(a.handleBackups))
	mux.Handle("POST /platform/projects/{ref}/site/deploys", a.withToken(a.handleSiteDeploy))
	mux.Handle("GET /platform/projects/{ref}/site/deploys/{number}", a.withToken(a.handleSiteDeployGet))
	mux.Handle("POST /platform/projects/{ref}/site/rollback", a.withToken(a.handleSiteRollback))
	mux.Handle("GET /platform/projects/{ref}/app/env", a.withToken(a.handleAppEnvGet))
	mux.Handle("PUT /platform/projects/{ref}/app/env", a.withToken(a.handleAppEnvPut))
	mux.Handle("GET /platform/projects/{ref}/app/registry", a.withToken(a.handleAppRegistryGet))
	mux.Handle("PUT /platform/projects/{ref}/app/registry", a.withToken(a.handleAppRegistryPut))
	mux.Handle("DELETE /platform/projects/{ref}/app/registry", a.withToken(a.handleAppRegistryDelete))
	mux.Handle("GET /platform/projects/{ref}/app/logs", a.withToken(a.handleAppLogs))
	mux.Handle("GET /platform/projects/{ref}/site/domains", a.withToken(a.handleDomainsList))
	mux.Handle("POST /platform/projects/{ref}/site/domains", a.withToken(a.handleDomainAdd))
	mux.Handle("DELETE /platform/projects/{ref}/site/domains/{host}", a.withToken(a.handleDomainRemove))
	// The sidecar is infrastructure, not a user: these take the project's sync
	// token, which the user routes refuse by shape and these refuse everything
	// else for.
	mux.Handle("GET /internal/functions-sync", http.HandlerFunc(a.handleFunctionsSync))
	mux.Handle("GET /internal/functions-sync/{slug}/body", http.HandlerFunc(a.handleFunctionsSyncBody))
	return a, a.logRequests(a.byHost(mux))
}

// byHost sends a request whose Host is a Studio host to the Studio handler and
// everything else to the platform routes.
func (a *api) byHost(mux http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := a.studioRef(r.Host); ok {
			a.serveStudio(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (a *api) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if err := a.backend.Ping(ctx); err != nil {
		writeError(w, http.StatusServiceUnavailable, "the platform database is not reachable")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("ok"))
}

// withToken authenticates the bearer token and refuses the request otherwise.
// The handler receives the user the request is authenticated as.
func (a *api) withToken(next func(http.ResponseWriter, *http.Request, store.User)) http.Handler {
	return a.withTokenAndToken(func(w http.ResponseWriter, r *http.Request, user store.User, _ store.AccessToken) {
		next(w, r, user)
	})
}

// withTokenAndToken is withToken for the handlers that also act on the token
// itself, such as signing it out.
func (a *api) withTokenAndToken(next func(http.ResponseWriter, *http.Request, store.User, store.AccessToken)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, err := bearerToken(r)
		if err != nil {
			writeError(w, http.StatusUnauthorized, err.Error())
			return
		}
		user, accessToken, err := a.backend.Authenticate(r.Context(), token)
		if err != nil {
			// Every refusal is the same 401 to the client, whatever the
			// reason: malformed, unknown, revoked, expired.
			writeError(w, http.StatusUnauthorized, "the access token is not valid")
			return
		}
		next(w, r, user, accessToken)
	})
}

// bearerToken reads the Authorization header. The header value never reaches
// a log line: requests are logged by method, path and status only.
func bearerToken(r *http.Request) (string, error) {
	header := r.Header.Get("Authorization")
	if header == "" {
		return "", errors.New("the Authorization header is missing")
	}
	scheme, rest, _ := strings.Cut(header, " ")
	if !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(rest) == "" {
		return "", errors.New("the Authorization header must be a bearer token")
	}
	token := strings.TrimSpace(rest)
	if !strings.HasPrefix(token, store.TokenPrefix) {
		return "", errors.New("the access token has the wrong shape")
	}
	return token, nil
}

// organization is one element of the response, the shape the published schema
// asks for and the CLI expects: only id and name.
type organization struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (a *api) handleOrganizations(w http.ResponseWriter, r *http.Request, user store.User) {
	memberships, err := a.backend.OrganizationsForUser(r.Context(), user.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "cannot read the organizations")
		return
	}
	organizations := make([]organization, 0, len(memberships))
	for _, m := range memberships {
		organizations = append(organizations, organization{ID: m.Slug, Name: m.Name})
	}
	writeJSON(w, http.StatusOK, organizations)
}

// apiError is the JSON error body the API answers a client error with.
type apiError struct {
	Message string `json:"message"`
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, apiError{Message: message})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// logRequests writes one line per request: method, path, status, duration.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

// Unwrap hands the connection to the reverse proxy, which hijacks it for a
// WebSocket upgrade and flushes a streaming answer through it.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (a *api) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		recorder := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(recorder, r)
		a.logger.Printf("%s %s %d %s", r.Method, r.URL.Path, recorder.status, time.Since(started).Round(time.Microsecond))
	})
}

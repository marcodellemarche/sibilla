package main

import (
	"context"

	"github.com/google/uuid"

	"sibilla/internal/store"
)

// storeBackend adapts the store to the backend interface, which is the part of
// it the routes and the reconciler use.
type storeBackend struct{ s *store.Store }

func (b storeBackend) Ping(ctx context.Context) error { return b.s.Ping(ctx) }

func (b storeBackend) Authenticate(ctx context.Context, token string) (store.User, store.AccessToken, error) {
	return b.s.Authenticate(ctx, token)
}

func (b storeBackend) OrganizationsForUser(ctx context.Context, userID uuid.UUID) ([]store.OrganizationMembership, error) {
	return b.s.OrganizationsForUser(ctx, userID)
}

func (b storeBackend) OrganizationByID(ctx context.Context, id uuid.UUID) (store.Organization, error) {
	return b.s.OrganizationByID(ctx, id)
}

func (b storeBackend) OrganizationBySlugOrID(ctx context.Context, value string) (store.Organization, error) {
	return b.s.OrganizationBySlugOrID(ctx, value)
}

func (b storeBackend) UserIsMember(ctx context.Context, organizationID, userID uuid.UUID) (bool, error) {
	return b.s.UserIsMember(ctx, organizationID, userID)
}

func (b storeBackend) ProjectsForUser(ctx context.Context, userID uuid.UUID) ([]store.Project, error) {
	return b.s.ProjectsForUser(ctx, userID)
}

func (b storeBackend) ProjectByRef(ctx context.Context, ref string) (store.Project, error) {
	return b.s.ProjectByRef(ctx, ref)
}

func (b storeBackend) CreateProject(ctx context.Context, actor store.Actor, params store.CreateProjectParams) (store.Project, error) {
	return b.s.CreateProject(ctx, actor, params)
}

func (b storeBackend) AddBackend(ctx context.Context, actor store.Actor, ref string) (store.Project, error) {
	return b.s.AddBackend(ctx, actor, ref)
}

func (b storeBackend) RemoveBackend(ctx context.Context, actor store.Actor, ref string, backupsOn bool) (store.Project, store.BackendRemoval, error) {
	return b.s.RemoveBackend(ctx, actor, ref, backupsOn)
}

func (b storeBackend) BackendRemovalOf(ctx context.Context, ref string) (store.BackendRemoval, error) {
	return b.s.BackendRemovalOf(ctx, ref)
}

func (b storeBackend) MarkBackendClosed(ctx context.Context, ref string, details map[string]any) error {
	return b.s.MarkBackendClosed(ctx, ref, details)
}

func (b storeBackend) MarkAwaitingRestore(ctx context.Context, ref, reason string) (store.Project, error) {
	return b.s.MarkAwaitingRestore(ctx, ref, reason)
}

func (b storeBackend) FinishBackendRemoval(ctx context.Context, ref string) (store.Project, error) {
	return b.s.FinishBackendRemoval(ctx, ref)
}

func (b storeBackend) SetProjectStatus(ctx context.Context, actor store.Actor, ref string, status store.ProjectStatus) (store.Project, error) {
	return b.s.SetProjectStatus(ctx, actor, ref, status)
}

func (b storeBackend) SetProjectStatusWithReason(ctx context.Context, actor store.Actor, ref string, status store.ProjectStatus, reason string) (store.Project, error) {
	return b.s.SetProjectStatusWithReason(ctx, actor, ref, status, reason)
}

func (b storeBackend) ProjectAuthSettings(ctx context.Context, ref string) (store.ProjectAuthSettings, error) {
	return b.s.ProjectAuthSettings(ctx, ref)
}

func (b storeBackend) SetProjectAuthSettings(ctx context.Context, actor store.Actor, ref string, params store.ProjectAuthSettingsParams) (store.ProjectAuthSettings, error) {
	return b.s.SetProjectAuthSettings(ctx, actor, ref, params)
}

func (b storeBackend) ProjectMailSettings(ctx context.Context, ref string) (store.MailSettings, error) {
	return b.s.ProjectMailSettings(ctx, ref)
}

func (b storeBackend) ProjectMailTemplate(ctx context.Context, ref, kind string) (string, error) {
	return b.s.ProjectMailTemplate(ctx, ref, kind)
}

func (b storeBackend) ProjectsWithPendingSettings(ctx context.Context) ([]store.Project, error) {
	return b.s.ProjectsWithPendingSettings(ctx)
}

func (b storeBackend) SMTPRevisions(ctx context.Context, ref string) (int, int, error) {
	return b.s.SMTPRevisions(ctx, ref)
}

func (b storeBackend) MarkSMTPSettingsApplied(ctx context.Context, ref string, revision int) error {
	return b.s.MarkSMTPSettingsApplied(ctx, ref, revision)
}

func (b storeBackend) MarkAuthSettingsApplied(ctx context.Context, ref string, revision int) (store.ProjectAuthSettings, error) {
	return b.s.MarkAuthSettingsApplied(ctx, ref, revision)
}

func (b storeBackend) MarkProjectDeleted(ctx context.Context, actor store.Actor, ref string) (store.Project, error) {
	return b.s.MarkProjectDeleted(ctx, actor, ref)
}

func (b storeBackend) ProjectsByStatus(ctx context.Context, statuses ...store.ProjectStatus) ([]store.Project, error) {
	return b.s.ProjectsByStatus(ctx, statuses...)
}

func (b storeBackend) FunctionsForProject(ctx context.Context, projectRef string) ([]store.Function, error) {
	return b.s.FunctionsForProject(ctx, projectRef)
}

func (b storeBackend) FunctionBySlug(ctx context.Context, projectRef, slug string) (store.Function, error) {
	return b.s.FunctionBySlug(ctx, projectRef, slug)
}

func (b storeBackend) FunctionBody(ctx context.Context, projectRef, slug string) ([]byte, error) {
	return b.s.FunctionBody(ctx, projectRef, slug)
}

func (b storeBackend) FunctionFiles(ctx context.Context, projectRef, slug string) (map[string][]byte, error) {
	return b.s.FunctionFiles(ctx, projectRef, slug)
}

func (b storeBackend) CreateFunctionBundle(ctx context.Context, actor store.Actor, projectRef string, bundle store.FunctionBundle) (store.Function, error) {
	return b.s.CreateFunctionBundle(ctx, actor, projectRef, bundle)
}

func (b storeBackend) UpdateFunctionBundle(ctx context.Context, actor store.Actor, projectRef, slug string, bundle store.FunctionBundle) (store.Function, error) {
	return b.s.UpdateFunctionBundle(ctx, actor, projectRef, slug, bundle)
}

func (b storeBackend) DeployFunctionSources(ctx context.Context, actor store.Actor, projectRef string, sources store.FunctionSources) (store.Function, error) {
	return b.s.DeployFunctionSources(ctx, actor, projectRef, sources)
}

func (b storeBackend) UpdateFunctionMetadata(ctx context.Context, actor store.Actor, projectRef string, items []store.FunctionMetadata) ([]store.Function, error) {
	return b.s.UpdateFunctionMetadata(ctx, actor, projectRef, items)
}

func (b storeBackend) DeleteFunction(ctx context.Context, actor store.Actor, projectRef, slug string) (store.Function, error) {
	return b.s.DeleteFunction(ctx, actor, projectRef, slug)
}

func (b storeBackend) ProjectSite(ctx context.Context, projectRef string) (store.ProjectSite, error) {
	return b.s.ProjectSite(ctx, projectRef)
}

func (b storeBackend) DeploySite(ctx context.Context, actor store.Actor, projectRef string, input store.SiteDeployInput) (store.SiteDeploy, error) {
	return b.s.DeploySite(ctx, actor, projectRef, input)
}

func (b storeBackend) RollbackSite(ctx context.Context, actor store.Actor, projectRef string, number int) (store.SiteDeploy, error) {
	return b.s.RollbackSite(ctx, actor, projectRef, number)
}

func (b storeBackend) SiteDomains(ctx context.Context, projectRef string) ([]store.SiteDomain, error) {
	return b.s.SiteDomains(ctx, projectRef)
}

func (b storeBackend) ServedSiteDomains(ctx context.Context) ([]store.SiteDomain, error) {
	return b.s.ServedSiteDomains(ctx)
}

func (b storeBackend) ServedSites(ctx context.Context) ([]store.ServedSite, error) {
	return b.s.ServedSites(ctx)
}

func (b storeBackend) AddSiteDomain(ctx context.Context, actor store.Actor, projectRef, host string) (store.SiteDomain, error) {
	return b.s.AddSiteDomain(ctx, actor, projectRef, host)
}

func (b storeBackend) RemoveSiteDomain(ctx context.Context, actor store.Actor, projectRef, host string) error {
	return b.s.RemoveSiteDomain(ctx, actor, projectRef, host)
}

func (b storeBackend) RecordAudit(ctx context.Context, actor store.Actor, organizationID uuid.UUID, projectRef, action string, details map[string]any) error {
	return b.s.RecordAudit(ctx, actor, organizationID, projectRef, action, details)
}

func (b storeBackend) PasswordHash(ctx context.Context, email string) (store.User, string, error) {
	return b.s.PasswordHash(ctx, email)
}

func (b storeBackend) SetPassword(ctx context.Context, actor store.Actor, userID uuid.UUID, hash string) error {
	return b.s.SetPassword(ctx, actor, userID, hash)
}

func (b storeBackend) RecordSignIn(ctx context.Context, actor store.Actor) error {
	return b.s.RecordSignIn(ctx, actor)
}

func (b storeBackend) RecordFailedSignIn(ctx context.Context, email, reason string) error {
	return b.s.RecordFailedSignIn(ctx, email, reason)
}

func (b storeBackend) TokensForUser(ctx context.Context, userID uuid.UUID) ([]store.AccessToken, error) {
	return b.s.TokensForUser(ctx, userID)
}

func (b storeBackend) IssueToken(ctx context.Context, actor store.Actor, params store.IssueTokenParams) (store.AccessToken, string, error) {
	return b.s.IssueToken(ctx, actor, params)
}

func (b storeBackend) RevokeToken(ctx context.Context, actor store.Actor, tokenID uuid.UUID) error {
	return b.s.RevokeToken(ctx, actor, tokenID)
}

func (b storeBackend) SyncTokenProject(ctx context.Context, token, projectRef string) (store.Project, error) {
	return b.s.SyncTokenProject(ctx, token, projectRef)
}

func (b storeBackend) EnsureSyncToken(ctx context.Context, projectRef, digest string) (string, error) {
	return b.s.EnsureSyncToken(ctx, projectRef, digest)
}

func (b storeBackend) PlatformRevision(ctx context.Context, ref string) (int, int, error) {
	return b.s.PlatformRevision(ctx, ref)
}

func (b storeBackend) MarkPlatformApplied(ctx context.Context, ref string, revision int) error {
	return b.s.MarkPlatformApplied(ctx, ref, revision)
}

func (b storeBackend) DeploySiteImage(ctx context.Context, actor store.Actor, projectRef string, input store.ImageDeployInput) (store.SiteDeploy, error) {
	return b.s.DeploySiteImage(ctx, actor, projectRef, input)
}

func (b storeBackend) SiteDeployByNumber(ctx context.Context, projectRef string, number int) (store.SiteDeploy, error) {
	return b.s.SiteDeployByNumber(ctx, projectRef, number)
}

func (b storeBackend) AppTargets(ctx context.Context) ([]store.AppTarget, error) {
	return b.s.AppTargets(ctx)
}

func (b storeBackend) MarkAppReady(ctx context.Context, projectRef string, number int) error {
	return b.s.MarkAppReady(ctx, projectRef, number)
}

func (b storeBackend) FailAppDeploy(ctx context.Context, projectRef string, number int, reason string) error {
	return b.s.FailAppDeploy(ctx, projectRef, number, reason)
}

func (b storeBackend) AppVariables(ctx context.Context, projectRef string) ([]store.AppVariable, error) {
	return b.s.AppVariables(ctx, projectRef)
}

func (b storeBackend) SetAppVariables(ctx context.Context, actor store.Actor, projectRef string, set map[string]string, unset []string) ([]store.AppVariable, error) {
	return b.s.SetAppVariables(ctx, actor, projectRef, set, unset)
}

func (b storeBackend) AppRegistryOf(ctx context.Context, projectRef string) (store.AppRegistry, error) {
	return b.s.AppRegistryOf(ctx, projectRef)
}

func (b storeBackend) SetAppRegistry(ctx context.Context, actor store.Actor, projectRef string, registry store.AppRegistry) (store.AppRegistry, error) {
	return b.s.SetAppRegistry(ctx, actor, projectRef, registry)
}

func (b storeBackend) DeleteAppRegistry(ctx context.Context, actor store.Actor, projectRef string) error {
	return b.s.DeleteAppRegistry(ctx, actor, projectRef)
}

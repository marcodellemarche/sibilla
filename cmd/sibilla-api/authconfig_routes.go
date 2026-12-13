package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"sibilla/internal/engine"
	"sibilla/internal/store"
)

// authSettingsOf reads a project's settings, the site's address for both URL
// settings when its owner never set any.
func (a *api) authSettingsOf(ctx context.Context, project store.Project) (authSettings, error) {
	stored, err := a.backend.ProjectAuthSettings(ctx, project.Ref)
	if err != nil {
		return authSettings{}, err
	}
	mail, err := a.backend.ProjectMailSettings(ctx, project.Ref)
	if err != nil {
		return authSettings{}, err
	}
	settings := defaultAuthSettings(stored, a.engine.PublicURL(project.Ref), a.siteURL(project.Ref))
	settings.Mail = mail
	return settings, nil
}

// authConfigOf builds the answer both routes give: the settings, then the ones
// the platform fixes for every project.
func authConfigOf(settings authSettings) (authConfigResponse, error) {
	response, err := fixedAuthResponse()
	if err != nil {
		return authConfigResponse{}, err
	}
	response.SiteURL = settings.SiteURL
	response.URIAllowList = settings.URIAllowList
	response.setMail(settings.Mail)
	return response, nil
}

// healthyAuthProject is the project check both auth config routes start with:
// another organization's project and an unknown ref are 404, a project that is
// not healthy is 409.
func (a *api) healthyAuthProject(w http.ResponseWriter, r *http.Request, user store.User) (store.Project, bool) {
	project, ok := a.backendProject(w, r, user)
	if !ok {
		return store.Project{}, false
	}
	if project.Status != store.ProjectHealthy {
		writeError(w, http.StatusConflict,
			"project "+project.Ref+" is "+managementStatus(project.Status)+", its auth settings are not ready")
		return store.Project{}, false
	}
	return project, true
}

// handleAuthConfigGet answers the project's auth URL settings.
func (a *api) handleAuthConfigGet(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.healthyAuthProject(w, r, user)
	if !ok {
		return
	}
	settings, err := a.authSettingsOf(r.Context(), project)
	if err != nil {
		a.logger.Printf("read the auth settings of %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot read the project's auth settings")
		return
	}
	a.writeAuthConfig(w, project, settings)
}

// handleAuthConfigUpdate takes UpdateAuthConfigBody. A field this platform does
// not support is refused, unless the caller sends what GET already answers.
func (a *api) handleAuthConfigUpdate(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.healthyAuthProject(w, r, user)
	if !ok {
		return
	}
	settings, err := a.authSettingsOf(r.Context(), project)
	if err != nil {
		a.logger.Printf("read the auth settings of %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot read the project's auth settings")
		return
	}
	current, err := authConfigOf(settings)
	if err != nil {
		a.logger.Printf("build the auth config of %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot read the project's auth settings")
		return
	}

	var body map[string]json.RawMessage
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "the request body is not valid JSON")
		return
	}
	unsupported, err := unsupportedAuthFields(body, current)
	if err != nil {
		a.logger.Printf("read the auth config body of %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot read the project's auth settings")
		return
	}
	if len(unsupported) > 0 {
		writeError(w, http.StatusBadRequest, "this platform does not support these auth settings: "+
			strings.Join(unsupported, ", ")+"; it sets site_url, uri_allow_list and the mail's sender, subjects and templates only")
		return
	}

	wanted := settings
	if raw, ok := body["site_url"]; ok && !isNull(raw) {
		if err := json.Unmarshal(raw, &wanted.SiteURL); err != nil {
			writeError(w, http.StatusBadRequest, "site_url must be a string")
			return
		}
	}
	entries := authAllowListEntries(settings.URIAllowList)
	if raw, ok := body["uri_allow_list"]; ok && !isNull(raw) {
		var list string
		if err := json.Unmarshal(raw, &list); err != nil {
			writeError(w, http.StatusBadRequest, "uri_allow_list must be a string of comma-separated entries")
			return
		}
		entries = authAllowListEntries(list)
	}
	wanted.URIAllowList = joinAuthAllowList(entries)

	if err := validateSiteURL(wanted.SiteURL); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateAllowList(entries); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if wanted.Mail, err = readMailFields(body, settings.Mail); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Nothing to write: the answer is what GET would give, and no revision
	// moves, so the auth Deployment is not rolled for a no-op.
	if wanted.same(settings) {
		writeJSON(w, http.StatusOK, current)
		return
	}

	updated, err := a.backend.SetProjectAuthSettings(r.Context(), store.Actor{UserID: user.ID}, project.Ref,
		store.ProjectAuthSettingsParams{SiteURL: wanted.SiteURL, URIAllowList: wanted.URIAllowList, Mail: wanted.Mail})
	switch {
	case errors.Is(err, store.ErrNotMember):
		writeError(w, http.StatusNotFound, "project not found")
		return
	case err != nil:
		a.logger.Printf("write the auth settings of %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot write the project's auth settings")
		return
	}
	a.logger.Printf("auth settings of %s at revision %d, the reconciler applies them", project.Ref, updated.Revision)
	a.writeAuthConfig(w, project, wanted)
}

// writeAuthConfig answers with what GET would answer for these settings.
func (a *api) writeAuthConfig(w http.ResponseWriter, project store.Project, settings authSettings) {
	response, err := authConfigOf(settings)
	if err != nil {
		a.logger.Printf("build the auth config of %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot read the project's auth settings")
		return
	}
	writeJSON(w, http.StatusOK, response)
}

// engineAuthSettings is what a project's install gets: its own settings, or the
// defaults of a project whose owner never set any.
func (r *reconciler) engineAuthSettings(ctx context.Context, ref string) (engine.AuthSettings, error) {
	return installAuth(ctx, r.backend, r.engine, ref)
}

func (r *reconciler) engineAuthFrom(ctx context.Context, ref string, stored store.ProjectAuthSettings) (engine.AuthSettings, error) {
	return authWithMail(ctx, r.backend, r.engine, ref, stored)
}

// installAuth reads a project's settings for its install, as engineAuthSettings.
func installAuth(ctx context.Context, b backend, eng engineBackend, ref string) (engine.AuthSettings, error) {
	stored, err := b.ProjectAuthSettings(ctx, ref)
	if err != nil {
		return engine.AuthSettings{}, err
	}
	return authWithMail(ctx, b, eng, ref, stored)
}

// authWithMail adds the project's mail to the URL settings read in stored.
// The mail is read after them, so it is at least as new as their revision.
func authWithMail(ctx context.Context, b backend, eng engineBackend, ref string, stored store.ProjectAuthSettings) (engine.AuthSettings, error) {
	mail, err := b.ProjectMailSettings(ctx, ref)
	if err != nil {
		return engine.AuthSettings{}, err
	}
	project, err := b.ProjectByRef(ctx, ref)
	if err != nil {
		return engine.AuthSettings{}, err
	}
	settings := defaultAuthSettings(stored, eng.PublicURL(ref), eng.SiteURL(ref))
	settings.Mail = mail
	return engineAuth(settings, project.Name), nil
}

// engineAuth is what the engine renders from the settings: each template by
// the digest of its HTML, which the internal listener serves, and the project's
// name for the mails its owner left to the platform.
func engineAuth(settings authSettings, projectName string) engine.AuthSettings {
	digests := make(map[string]string, len(settings.Mail.Templates))
	for kind, template := range settings.Mail.Templates {
		if template != "" {
			digests[kind] = engine.MailTemplateDigest(template)
		}
	}
	return engine.AuthSettings{
		SiteURL:      settings.SiteURL,
		URIAllowList: settings.URIAllowList,
		ProjectName:  projectName,
		Mail: engine.MailSettings{
			SenderEmail:     settings.Mail.SenderEmail,
			SenderName:      settings.Mail.SenderName,
			Subjects:        copyTexts(settings.Mail.Subjects),
			TemplateDigests: digests,
		},
	}
}

// defaultAuthSettings fills in what a project never had: a sign-in from its site
// lands back on the site, and both the site and the project URL may finish one,
// so nothing has to be set for either to work.
func defaultAuthSettings(stored store.ProjectAuthSettings, projectURL, siteURL string) authSettings {
	settings := authSettings{SiteURL: siteURL, URIAllowList: siteURL + "/**," + projectURL}
	if stored.SiteURL != nil {
		settings.SiteURL = *stored.SiteURL
	}
	if stored.URIAllowList != nil {
		settings.URIAllowList = *stored.URIAllowList
	}
	return settings
}

// applySettings hands a healthy project everything the platform sets for it in
// one upgrade: the auth URLs, the mail credentials and the platform's own
// generation. It records the revisions it brought, and says whether the move
// worked. A failure stays pending and the project stays healthy.
func (r *reconciler) applySettings(ctx context.Context, project store.Project) bool {
	stored, err := r.backend.ProjectAuthSettings(ctx, project.Ref)
	if err != nil {
		r.logger.Printf("reconciler: auth settings of %s: %v", project.Ref, err)
		return false
	}
	smtpRevision, smtpApplied, err := r.backend.SMTPRevisions(ctx, project.Ref)
	if err != nil {
		r.logger.Printf("reconciler: mail settings of %s: %v", project.Ref, err)
		return false
	}
	platformRevision, platformApplied, err := r.backend.PlatformRevision(ctx, project.Ref)
	if err != nil {
		r.logger.Printf("reconciler: platform revision of %s: %v", project.Ref, err)
		return false
	}
	if !stored.Pending() && smtpApplied >= smtpRevision && platformApplied >= platformRevision {
		return true
	}
	if !r.siteReady(ctx, project.Ref) {
		return false
	}

	// The Secret comes before the upgrade: the auth pod reads it at start, and
	// the upgrade is what rolls it. The functions main service is a ConfigMap
	// mounted by subPath, so a pod only sees a new one when it restarts, which
	// is why it is written before the upgrade too.
	if _, err := r.engine.EnsureSMTP(ctx, project.Ref); err != nil {
		r.logger.Printf("reconciler: mail credentials of %s: %v", project.Ref, err)
		return false
	}
	if err := r.engine.WriteFunctionsMainConfigMap(ctx, project.Ref); err != nil {
		r.logger.Printf("reconciler: functions main service of %s: %v", project.Ref, err)
		return false
	}

	// The values and the revisions come from one read each, so a change that
	// lands meanwhile stays pending instead of being marked applied.
	auth, err := r.engineAuthFrom(ctx, project.Ref, stored)
	if err != nil {
		r.logger.Printf("reconciler: mail settings of %s: %v", project.Ref, err)
		return false
	}
	if err := r.engine.ApplySettings(ctx, project.Ref, project.BackendGeneration, auth); err != nil {
		r.logger.Printf("reconciler: apply the settings of %s: %v", project.Ref, err)
		return false
	}
	if stored.Pending() {
		if _, err := r.backend.MarkAuthSettingsApplied(ctx, project.Ref, stored.Revision); err != nil {
			r.logger.Printf("reconciler: mark the auth settings of %s applied: %v", project.Ref, err)
			return false
		}
	}
	if smtpApplied < smtpRevision {
		if err := r.backend.MarkSMTPSettingsApplied(ctx, project.Ref, smtpRevision); err != nil {
			r.logger.Printf("reconciler: mark the mail settings of %s applied: %v", project.Ref, err)
			return false
		}
	}
	if platformApplied < platformRevision {
		// The next project moves only once this one serves again, so an upgrade
		// that restarts every Postgres restarts them one at a time.
		if !r.waitServing(ctx, project.Ref) && ctx.Err() != nil {
			return false
		}
		if err := r.backend.MarkPlatformApplied(ctx, project.Ref, platformRevision); err != nil {
			r.logger.Printf("reconciler: mark the platform of %s applied: %v", project.Ref, err)
			return false
		}
	}
	return true
}

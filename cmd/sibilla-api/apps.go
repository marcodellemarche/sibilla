package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"sibilla/internal/appimage"
	"sibilla/internal/engine"
	"sibilla/internal/store"
)

// An app (decision 0027) is a project's site served by an image its owner
// built: a deploy names the image, and these routes set its variables, its
// pull credentials and read its logs.

const (
	defaultAppPort      = 3000
	defaultAppMemoryMiB = 512
	// minAppMemoryMiB is the least an app may ask for: below it hardly any
	// runtime starts.
	minAppMemoryMiB = 64
	defaultLogLines = 200
	maxLogLines     = 1000
)

// imageResolver pins a reference to a digest; the tests replace it.
type imageResolver func(ctx context.Context, reference string, credentials *appimage.Credentials) (appimage.Pinned, error)

type imageDeployRequest struct {
	Image     string `json:"image"`
	Port      *int   `json:"port"`
	MemoryMiB *int   `json:"memory_mib"`
}

// handleImageDeploy stores an image deploy as pending: the reconciler runs the
// image and moves the live pointer once its pod takes connections.
func (a *api) handleImageDeploy(w http.ResponseWriter, r *http.Request, user store.User, project store.Project) {
	var body imageDeployRequest
	if !readJSONBody(w, r, &body) {
		return
	}
	if body.Image == "" {
		writeError(w, http.StatusBadRequest, "an image deploy needs \"image\", a reference such as ghcr.io/me/app:1.0")
		return
	}
	port := defaultAppPort
	if body.Port != nil {
		port = *body.Port
	}
	if port < 1 || port > 65535 {
		writeError(w, http.StatusBadRequest, "port must be between 1 and 65535")
		return
	}
	memory := min(defaultAppMemoryMiB, a.maxAppMemoryMiB)
	if body.MemoryMiB != nil {
		memory = *body.MemoryMiB
	}
	if memory < minAppMemoryMiB || memory > a.maxAppMemoryMiB {
		writeError(w, http.StatusBadRequest, "memory_mib must be between "+strconv.Itoa(minAppMemoryMiB)+
			" and this install's max_app_memory, "+strconv.Itoa(a.maxAppMemoryMiB)+" MiB")
		return
	}

	credentials, ok := a.appCredentials(w, r, project.Ref)
	if !ok {
		return
	}
	pinned, err := a.resolveImage(r.Context(), body.Image, credentials)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	deploy, err := a.backend.DeploySiteImage(r.Context(), store.Actor{UserID: user.ID}, project.Ref, store.ImageDeployInput{
		Image: body.Image, ImageDigest: pinned.Reference, Port: port, MemoryMiB: memory,
	})
	switch {
	case errors.Is(err, store.ErrProjectGoingAway):
		writeError(w, http.StatusConflict, "the project is being deleted, so the deploy was not stored")
		return
	case err != nil:
		a.logger.Printf("deploy an image to %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot store the deploy")
		return
	}
	deploy.CreatedByEmail = user.Email
	writeJSON(w, http.StatusAccepted, siteDeployedResponse{
		URL:               a.siteURL(project.Ref),
		siteDeploySummary: renderSiteDeploy(deploy, nil),
	})
}

// appCredentials reads the project's pull credentials, nil when it has none.
func (a *api) appCredentials(w http.ResponseWriter, r *http.Request, ref string) (*appimage.Credentials, bool) {
	registry, err := a.backend.AppRegistryOf(r.Context(), ref)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, true
	case err != nil:
		a.logger.Printf("read the pull credentials of %s: %v", ref, err)
		writeError(w, http.StatusInternalServerError, "cannot read the project's pull credentials")
		return nil, false
	}
	return &appimage.Credentials{Registry: registry.Registry, Username: registry.Username, Password: registry.Password}, true
}

// handleSiteDeployGet answers one deploy, with its state and, for a failed
// one, the reason.
func (a *api) handleSiteDeployGet(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.siteProject(w, r, user)
	if !ok {
		return
	}
	number, err := strconv.Atoi(r.PathValue("number"))
	if err != nil || number < 1 {
		writeError(w, http.StatusBadRequest, "a deploy number is a whole number from 1")
		return
	}
	deploy, err := a.backend.SiteDeployByNumber(r.Context(), project.Ref, number)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "deploy "+strconv.Itoa(number)+" does not exist")
		return
	}
	if err != nil {
		a.logger.Printf("read deploy %d of %s: %v", number, project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot read the deploy")
		return
	}
	site, err := a.backend.ProjectSite(r.Context(), project.Ref)
	if err != nil {
		a.logger.Printf("read the site of %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot read the deploy")
		return
	}
	writeJSON(w, http.StatusOK, renderSiteDeploy(deploy, site.LiveDeploy))
}

type appVariableSummary struct {
	Name      string `json:"name"`
	UpdatedAt string `json:"updated_at"`
}

type appVariablesResponse struct {
	Variables []appVariableSummary `json:"variables"`
}

func renderAppVariables(variables []store.AppVariable) appVariablesResponse {
	response := appVariablesResponse{Variables: make([]appVariableSummary, 0, len(variables))}
	for _, variable := range variables {
		response.Variables = append(response.Variables, appVariableSummary{
			Name: variable.Name, UpdatedAt: variable.UpdatedAt.UTC().Format(time.RFC3339),
		})
	}
	return response
}

// handleAppEnvGet lists the variables' names and when each was set, never a value.
func (a *api) handleAppEnvGet(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.siteProject(w, r, user)
	if !ok {
		return
	}
	variables, err := a.backend.AppVariables(r.Context(), project.Ref)
	if err != nil {
		a.logger.Printf("list the variables of %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot read the app's variables")
		return
	}
	writeJSON(w, http.StatusOK, renderAppVariables(variables))
}

// handleAppEnvPut sets and removes variables; the reconciler writes them into
// the app's Secret and the app restarts with them.
func (a *api) handleAppEnvPut(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.siteProject(w, r, user)
	if !ok {
		return
	}
	var body struct {
		Set   map[string]string `json:"set"`
		Unset []string          `json:"unset"`
	}
	if !readJSONBody(w, r, &body) {
		return
	}
	if len(body.Set) == 0 && len(body.Unset) == 0 {
		writeError(w, http.StatusBadRequest, "the request names nothing to set and nothing to unset")
		return
	}
	variables, err := a.backend.SetAppVariables(r.Context(), store.Actor{UserID: user.ID}, project.Ref, body.Set, body.Unset)
	switch {
	case errors.Is(err, store.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, err.Error())
		return
	case errors.Is(err, store.ErrProjectGoingAway):
		writeError(w, http.StatusConflict, "the project is being deleted, so nothing was changed")
		return
	case err != nil:
		a.logger.Printf("set the variables of %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot change the app's variables")
		return
	}
	writeJSON(w, http.StatusOK, renderAppVariables(variables))
}

type appRegistryResponse struct {
	Registry  string `json:"registry"`
	Username  string `json:"username"`
	UpdatedAt string `json:"updated_at"`
}

func renderAppRegistry(registry store.AppRegistry) appRegistryResponse {
	return appRegistryResponse{
		Registry: registry.Registry, Username: registry.Username, UpdatedAt: registry.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

// handleAppRegistryGet answers the registry and the user of the pull
// credentials, never the password.
func (a *api) handleAppRegistryGet(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.siteProject(w, r, user)
	if !ok {
		return
	}
	registry, err := a.backend.AppRegistryOf(r.Context(), project.Ref)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "the project has no pull credentials")
		return
	case err != nil:
		a.logger.Printf("read the pull credentials of %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot read the pull credentials")
		return
	}
	writeJSON(w, http.StatusOK, renderAppRegistry(registry))
}

func (a *api) handleAppRegistryPut(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.siteProject(w, r, user)
	if !ok {
		return
	}
	var body struct {
		Registry string `json:"registry"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !readJSONBody(w, r, &body) {
		return
	}
	if body.Registry == "" || body.Username == "" || body.Password == "" {
		writeError(w, http.StatusBadRequest, "pull credentials need \"registry\", \"username\" and \"password\"")
		return
	}
	if appimage.RegistryOf(body.Registry+"/image") == "" {
		writeError(w, http.StatusBadRequest, body.Registry+" is not a registry host, such as ghcr.io or registry.example.com:5000")
		return
	}
	registry, err := a.backend.SetAppRegistry(r.Context(), store.Actor{UserID: user.ID}, project.Ref,
		store.AppRegistry{Registry: body.Registry, Username: body.Username, Password: body.Password})
	switch {
	case errors.Is(err, store.ErrProjectGoingAway):
		writeError(w, http.StatusConflict, "the project is being deleted, so nothing was changed")
		return
	case err != nil:
		a.logger.Printf("set the pull credentials of %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot keep the pull credentials")
		return
	}
	writeJSON(w, http.StatusOK, renderAppRegistry(registry))
}

func (a *api) handleAppRegistryDelete(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.siteProject(w, r, user)
	if !ok {
		return
	}
	err := a.backend.DeleteAppRegistry(r.Context(), store.Actor{UserID: user.ID}, project.Ref)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "the project has no pull credentials")
		return
	case errors.Is(err, store.ErrProjectGoingAway):
		writeError(w, http.StatusConflict, "the project is being deleted, so nothing was changed")
		return
	case err != nil:
		a.logger.Printf("remove the pull credentials of %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot remove the pull credentials")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleAppLogs answers the last lines of the app's container as plain text.
func (a *api) handleAppLogs(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.siteProject(w, r, user)
	if !ok {
		return
	}
	tail := defaultLogLines
	if raw := r.URL.Query().Get("tail"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > maxLogLines {
			writeError(w, http.StatusBadRequest, "tail is a number of lines from 1 to "+strconv.Itoa(maxLogLines))
			return
		}
		tail = value
	}
	previous := false
	if raw := r.URL.Query().Get("previous"); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "previous is true or false")
			return
		}
		previous = value
	}
	logs, err := a.engine.AppLogs(r.Context(), project.Ref, int64(tail), previous)
	switch {
	case errors.Is(err, engine.ErrNoApp):
		message := "the project has no app running"
		if previous {
			message = "the app has not restarted, so it has no previous run"
		}
		writeError(w, http.StatusNotFound, message)
		return
	case err != nil:
		a.logger.Printf("read the logs of the app of %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot read the app's logs")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(logs))
}

// readJSONBody decodes a small JSON body and refuses a field it does not know,
// so a typo is an error and not a silent default.
func readJSONBody(w http.ResponseWriter, r *http.Request, into any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		writeError(w, http.StatusBadRequest, "the request body is not the JSON this route takes: "+err.Error())
		return false
	}
	return true
}

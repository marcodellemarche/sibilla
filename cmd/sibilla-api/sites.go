package main

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"sibilla/internal/store"
)

// siteResponse is the answer GET /platform/projects/{ref}/site gives: where the
// site is, which deploy is live, and the latest deploys newest first.
type siteResponse struct {
	URL  string `json:"url"`
	Live *int   `json:"live"`
	// Pending is the image deploy waiting for its app to be ready.
	Pending *int                `json:"pending"`
	Deploys []siteDeploySummary `json:"deploys"`
}

// siteDeploySummary is one deploy in that list.
type siteDeploySummary struct {
	Number    int     `json:"number"`
	CreatedAt string  `json:"created_at"`
	CreatedBy *string `json:"created_by"`
	Files     int     `json:"files"`
	Bytes     int64   `json:"bytes"`
	Live      bool    `json:"live"`
	// Kind is files or image; an image deploy names its image, its digest,
	// its port and its memory, which are null for files.
	Kind      string  `json:"kind"`
	Image     *string `json:"image"`
	Digest    *string `json:"digest"`
	Port      *int    `json:"port"`
	MemoryMiB *int    `json:"memory_mib"`
	// State is pending, ready or failed, and Reason says why one failed.
	State  string `json:"state"`
	Reason string `json:"reason"`
}

// siteDeployedResponse is the answer a deploy and a rollback give: the deploy
// that is live now, and the address that serves it.
type siteDeployedResponse struct {
	URL string `json:"url"`
	siteDeploySummary
}

// siteURL is the address a browser uses for a project's site.
func (a *api) siteURL(ref string) string {
	return a.engine.SiteURL(ref)
}

// siteProject is the project check the site routes start with: another
// organization's project and an unknown ref are 404, a project that is going
// away is 409. The site does not wait for the backend, so every other status
// passes, one with no backend included.
func (a *api) siteProject(w http.ResponseWriter, r *http.Request, user store.User) (store.Project, bool) {
	project, ok := a.projectForUser(w, r, user)
	if !ok {
		return store.Project{}, false
	}
	if project.Status.GoingAway() {
		writeError(w, http.StatusConflict,
			"project "+project.Ref+" is "+managementStatus(project.Status)+", its site cannot be changed")
		return store.Project{}, false
	}
	return project, true
}

func renderSiteDeploy(deploy store.SiteDeploy, live *int) siteDeploySummary {
	summary := siteDeploySummary{
		Number:    deploy.Number,
		CreatedAt: deploy.CreatedAt.UTC().Format(time.RFC3339),
		Files:     deploy.Files,
		Bytes:     deploy.Bytes,
		Live:      live != nil && *live == deploy.Number,
		Kind:      deploy.Kind,
		State:     deploy.State,
		Reason:    deploy.Reason,
	}
	if deploy.CreatedByEmail != "" {
		email := deploy.CreatedByEmail
		summary.CreatedBy = &email
	}
	if deploy.Kind == store.DeployImage {
		image, port, memory := deploy.Image, deploy.Port, deploy.MemoryMiB
		_, digest, _ := strings.Cut(deploy.ImageDigest, "@")
		summary.Image, summary.Digest, summary.Port, summary.MemoryMiB = &image, &digest, &port, &memory
	}
	return summary
}

// liveIfReady is the live pointer a deploy just made answers with: a pending
// image is not live yet.
func liveIfReady(deploy store.SiteDeploy) *int {
	if deploy.State != store.DeployReady {
		return nil
	}
	return &deploy.Number
}

func (a *api) handleSiteGet(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.siteProject(w, r, user)
	if !ok {
		return
	}
	site, err := a.backend.ProjectSite(r.Context(), project.Ref)
	if err != nil {
		a.logger.Printf("read the site of %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot read the project's site")
		return
	}
	response := siteResponse{
		URL:     a.siteURL(project.Ref),
		Live:    site.LiveDeploy,
		Pending: site.PendingDeploy,
		Deploys: make([]siteDeploySummary, 0, len(site.Deploys)),
	}
	for _, deploy := range site.Deploys {
		response.Deploys = append(response.Deploys, renderSiteDeploy(deploy, site.LiveDeploy))
	}
	writeJSON(w, http.StatusOK, response)
}

// handleSiteDeploy takes one gzipped tar of the built folder and makes it the
// live deploy. The upload is spooled and checked before the store is touched, so
// a refused or broken upload changes nothing.
func (a *api) handleSiteDeploy(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.siteProject(w, r, user)
	if !ok {
		return
	}
	if mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mediaType == "application/json" {
		a.handleImageDeploy(w, r, user, project)
		return
	}

	archive, err := readSiteArchive(w, r)
	if err != nil {
		var refusal *siteUploadError
		if errors.As(err, &refusal) {
			writeError(w, refusal.status, refusal.message)
			return
		}
		a.logger.Printf("read the site upload of %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot read the upload")
		return
	}
	defer archive.Close()

	deploy, err := a.backend.DeploySite(r.Context(), store.Actor{UserID: user.ID}, project.Ref,
		store.SiteDeployInput{Files: archive.files, Bodies: archive.Bodies})
	switch {
	case errors.Is(err, store.ErrProjectGoingAway):
		// The project was deleted while the upload was arriving: the deploy
		// is refused rather than stored on a project that is going away.
		writeError(w, http.StatusConflict, "the project is being deleted, so the deploy was not stored")
		return
	case err != nil:
		a.logger.Printf("deploy the site of %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot store the deploy")
		return
	}
	deploy.CreatedByEmail = user.Email
	writeJSON(w, http.StatusCreated, siteDeployedResponse{
		URL:               a.siteURL(project.Ref),
		siteDeploySummary: renderSiteDeploy(deploy, &deploy.Number),
	})
}

// handleSiteRollback moves the live pointer to an earlier deploy. Without a
// number it is the highest one below the live deploy.
func (a *api) handleSiteRollback(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.siteProject(w, r, user)
	if !ok {
		return
	}

	number, ok := readRollbackNumber(w, r)
	if !ok {
		return
	}

	deploy, err := a.backend.RollbackSite(r.Context(), store.Actor{UserID: user.ID}, project.Ref, number)
	switch {
	case errors.Is(err, store.ErrDeployNotFound):
		writeError(w, http.StatusNotFound, rollbackMessage(err))
		return
	case errors.Is(err, store.ErrProjectGoingAway):
		writeError(w, http.StatusConflict, "the project is being deleted, so nothing was rolled back")
		return
	case errors.Is(err, store.ErrNoLiveDeploy), errors.Is(err, store.ErrDeployLive):
		writeError(w, http.StatusConflict, rollbackMessage(err))
		return
	case errors.Is(err, store.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, err.Error())
		return
	case err != nil:
		a.logger.Printf("roll back the site of %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot roll back the site")
		return
	}
	status := http.StatusOK
	if deploy.State == store.DeployPending {
		status = http.StatusAccepted
	}
	writeJSON(w, status, siteDeployedResponse{
		URL:               a.siteURL(project.Ref),
		siteDeploySummary: renderSiteDeploy(deploy, liveIfReady(deploy)),
	})
}

// rollbackMessage is what a person is told when a rollback is refused: the
// store's sentence, never the sentinel that names the kind of refusal.
func rollbackMessage(err error) string {
	var refusal *store.Refusal
	if errors.As(err, &refusal) {
		return refusal.Message
	}
	return "the rollback was refused"
}

// readRollbackNumber reads the deploy a rollback names: an empty body or {} is
// the deploy before the live one, and anything else has to be a number.
func readRollbackNumber(w http.ResponseWriter, r *http.Request) (int, bool) {
	var body struct {
		Number *int `json:"number"`
	}
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body)
	if err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "the request body is not {\"number\": n}")
		return 0, false
	}
	if body.Number == nil {
		return 0, true
	}
	if *body.Number < 1 {
		writeError(w, http.StatusBadRequest, "a deploy number is at least 1")
		return 0, false
	}
	return *body.Number, true
}

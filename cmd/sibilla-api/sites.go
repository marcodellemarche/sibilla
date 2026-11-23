package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"sibilla/internal/store"
)

// siteResponse is the answer GET /platform/projects/{ref}/site gives: where the
// site is, which deploy is live, and the latest deploys newest first.
type siteResponse struct {
	URL     string              `json:"url"`
	Live    *int                `json:"live"`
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
}

// siteDeployedResponse is the answer a deploy and a rollback give: the deploy
// that is live now, and the address that serves it.
type siteDeployedResponse struct {
	URL string `json:"url"`
	siteDeploySummary
}

// siteHost is where a project's site answers: a label of its own next to the
// project's API host and its Studio host, so one wildcard Ingress covers them
// all.
func (a *api) siteHost(ref string) string {
	return ref + ".site." + a.publicURL.Domain
}

// siteURL is the address a browser uses for a project's site.
func (a *api) siteURL(ref string) string {
	return siteURLOf(a.publicURL, ref)
}

// siteProject is the project check the site routes start with: another
// organization's project and an unknown ref are 404, a project that is not
// healthy is 409.
func (a *api) siteProject(w http.ResponseWriter, r *http.Request, user store.User) (store.Project, bool) {
	project, ok := a.projectForUser(w, r, user)
	if !ok {
		return store.Project{}, false
	}
	if project.Status != store.ProjectHealthy {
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
	}
	if deploy.CreatedByEmail != "" {
		email := deploy.CreatedByEmail
		summary.CreatedBy = &email
	}
	return summary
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
		store.SiteDeployInput{Files: archive.files, Open: archive.Open})
	if err != nil {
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
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "there is no deploy to roll back to")
		return
	case errors.Is(err, store.ErrInvalidTransition):
		writeError(w, http.StatusConflict, err.Error())
		return
	case errors.Is(err, store.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, err.Error())
		return
	case err != nil:
		a.logger.Printf("roll back the site of %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot roll back the site")
		return
	}
	writeJSON(w, http.StatusOK, siteDeployedResponse{
		URL:               a.siteURL(project.Ref),
		siteDeploySummary: renderSiteDeploy(deploy, &deploy.Number),
	})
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

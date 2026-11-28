package main

import (
	"net/http"

	"sibilla/internal/store"
)

// handleBackups answers whether the project's backups work, when the newest WAL
// and base backup reached S3, and the window a restore can reach.
func (a *api) handleBackups(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.backendProject(w, r, user)
	if !ok {
		return
	}
	status, err := a.engine.BackupStatus(r.Context(), project.Ref)
	if err != nil {
		a.logger.Printf("read the backups of %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot read the project's backups")
		return
	}
	writeJSON(w, http.StatusOK, status)
}

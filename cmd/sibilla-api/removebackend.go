package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"sibilla/internal/engine"
	"sibilla/internal/store"
)

// removeBackendRequest is the body of DELETE /platform/projects/{ref}/backend:
// the project's name typed back, and the explicit yes to losing the database
// on an install that keeps no copy.
type removeBackendRequest struct {
	Name        string `json:"name"`
	WithoutCopy bool   `json:"without_copy"`
}

// handleBackendRemove takes a project's stack away and keeps the project: the
// row moves to removing_backend, and the reconciler takes the final copy,
// deletes the namespace and leaves the project with its site alone.
func (a *api) handleBackendRemove(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.projectForUser(w, r, user)
	if !ok {
		return
	}
	var body removeBackendRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, `the body must be {"name": "<the project's name>"}`)
		return
	}
	if body.Name != project.Name {
		writeError(w, http.StatusBadRequest, "the name does not match: type "+project.Name+" to remove the backend of "+project.Ref)
		return
	}
	backupsOn := a.engine.BackupsOn()
	switch {
	case backupsOn && body.WithoutCopy:
		writeError(w, http.StatusBadRequest,
			"this install keeps a final copy of every backend it removes: send the removal without without_copy")
		return
	case !backupsOn && !body.WithoutCopy:
		writeError(w, http.StatusConflict, "this install has no backup settings, so the database of "+project.Name+
			" ("+project.Ref+") cannot be kept: send \"without_copy\": true to remove the backend and lose its data")
		return
	}

	removed, _, err := a.backend.RemoveBackend(r.Context(), store.Actor{UserID: user.ID}, project.Ref, backupsOn)
	switch {
	case errors.Is(err, store.ErrInvalidTransition):
		if current, readErr := a.backend.ProjectByRef(r.Context(), project.Ref); readErr == nil {
			project = current
		}
		writeError(w, http.StatusConflict, "project "+project.Name+" ("+project.Ref+") is "+string(project.Status)+
			": only a backend that is creating, healthy or failed can be removed")
		return
	case err != nil:
		a.logger.Printf("remove the backend of %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot remove the backend")
		return
	}
	a.studio.endProject(project.Ref)
	a.envoyAuth.forget(project.Ref)

	response, err := a.render(r.Context(), removed)
	if err != nil {
		a.logger.Printf("render project %s: %v", removed.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot read the project")
		return
	}
	response.Database = nil
	writeJSON(w, http.StatusAccepted, response)
}

// closeRetry is how long a final copy that could not be taken waits before
// the next try. The backend keeps running meanwhile.
const closeRetry = 5 * time.Minute

// removeBackend takes a backend away in three steps, each of which a later
// pass repeats until it holds: the fence and the final copy, the stack, the
// rows. The fence stays up until the stack goes.
func (r *reconciler) removeBackend(ctx context.Context, project store.Project) {
	removal, err := r.backend.BackendRemovalOf(ctx, project.Ref)
	if err != nil {
		r.logger.Printf("reconciler: read the removal of %s: %v", project.Ref, err)
		return
	}
	if removal.Copy && removal.ClosedAt == nil && !r.closeArchive(ctx, project, removal.Generation) {
		return
	}

	deleteCtx, cancel := context.WithTimeout(ctx, r.deleteTimeout)
	defer cancel()
	if err := r.engine.Delete(deleteCtx, project.Ref); err != nil {
		r.logger.Printf("reconciler: remove the stack of %s: %v", project.Ref, err)
		return
	}
	if _, err := r.backend.FinishBackendRemoval(ctx, project.Ref); err != nil {
		r.logger.Printf("reconciler: drop the stack's rows of %s: %v", project.Ref, err)
		return
	}
	r.logger.Printf("reconciler: %s has no backend now", project.Ref)
	r.syncSites(ctx)
}

// closeArchive fences the backend, takes the final copy and records it, and
// says whether it did. A fence or a copy that fails lifts the fence, so the
// backend serves again; it is logged, audited when its reason changes and
// tried again after closeRetry. A lift that fails is tried again meanwhile.
func (r *reconciler) closeArchive(ctx context.Context, project store.Project, generation int) bool {
	r.mu.Lock()
	next, waiting := r.closeAfter[project.Ref]
	unlifted := r.unlifted[project.Ref]
	r.mu.Unlock()
	if waiting && r.now().Before(next) {
		if unlifted {
			r.liftFence(ctx, project.Ref)
		}
		return false
	}

	// The site's Ingress names the API host for the whole removal; the fence
	// makes it the one that answers.
	r.syncSites(ctx)
	err := r.engine.FenceBackend(ctx, project.Ref)
	var closed engine.ClosedArchive
	if err == nil {
		closed, err = r.engine.CloseArchive(ctx, project.Ref, generation)
	}
	if err != nil {
		r.liftFence(ctx, project.Ref)
		r.mu.Lock()
		r.closeAfter[project.Ref] = r.now().Add(closeRetry)
		changed := r.closeFailures[project.Ref] != err.Error()
		r.closeFailures[project.Ref] = err.Error()
		r.mu.Unlock()
		r.logger.Printf("reconciler: the final copy of %s failed, trying again in %s: %v", project.Ref, closeRetry, err)
		if changed {
			if err := r.backend.RecordAudit(ctx, store.SystemActor, project.OrganizationID, project.Ref,
				"project.backend_copy_failed", map[string]any{"generation": generation, "reason": err.Error()}); err != nil {
				r.logger.Printf("reconciler: audit the failed copy of %s: %v", project.Ref, err)
			}
		}
		return false
	}
	r.mu.Lock()
	delete(r.closeAfter, project.Ref)
	delete(r.closeFailures, project.Ref)
	r.mu.Unlock()

	if err := r.backend.MarkBackendClosed(ctx, project.Ref, map[string]any{
		"archive": closed.Path, "segment": closed.Segment, "base_backup": closed.BaseBackup,
		"archive_to": closed.ArchiveTo.UTC().Format(time.RFC3339),
	}); err != nil {
		r.logger.Printf("reconciler: record the final copy of %s: %v", project.Ref, err)
		return false
	}
	r.logger.Printf("reconciler: the final copy of %s is %s, up to %s", project.Ref, closed.Path, closed.Segment)
	return true
}

// liftFence lets a backend whose copy failed serve again, and remembers a lift
// that failed so the next pass tries it again.
func (r *reconciler) liftFence(ctx context.Context, ref string) {
	err := r.engine.LiftFence(ctx, ref)
	r.mu.Lock()
	defer r.mu.Unlock()
	if err != nil {
		r.unlifted[ref] = true
		r.logger.Printf("reconciler: lift the fence of %s: %v", ref, err)
		return
	}
	delete(r.unlifted, ref)
}

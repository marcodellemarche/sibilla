package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"sibilla/internal/engine"
	"sibilla/internal/store"
)

// servingPoll is how often a moved project is asked whether it serves. The
// tests shorten it.
var servingPoll = 5 * time.Second

// reconciler creates the projects in `creating`, deletes the ones in
// `deleting` and takes the stack of the ones in `removing_backend` away. It keeps no state: a restart resumes from the store.
type reconciler struct {
	backend backend
	engine  engineBackend
	logger  *log.Logger
	// interval is how often the loop looks for work, and createDeadline how long
	// a project may stay in `creating`: the operator deletes a finished Job after
	// 30 seconds, so a failed install leaves nothing to read.
	interval       time.Duration
	createDeadline time.Duration
	// deleteTimeout bounds one Delete, so a namespace that will not go does not
	// stall the loop forever.
	deleteTimeout time.Duration
	// A moved project serves on servingSteady checks in a row: pods that lost
	// their Postgres can look ready for a few seconds before they fail.
	servingPoll    time.Duration
	servingSteady  int
	servingTimeout time.Duration
	now            func() time.Time

	// inFlight holds the refs a goroutine is working on, so a project is never
	// created or deleted twice at once.
	mu       sync.Mutex
	inFlight map[string]bool
	// siteWaits holds why each project still waits for its site's certificate.
	siteWaits map[string]string
	// closeAfter holds when a backend being removed may try its final copy
	// again, and closeFailures why the last try failed.
	closeAfter    map[string]time.Time
	closeFailures map[string]string
	// unlifted holds the backends whose fence could not be lifted after a
	// failed copy.
	unlifted map[string]bool
	// appProblems holds the last error each app met, so it is logged once.
	appProblems map[string]string
	wg          sync.WaitGroup
	// platform is how the projects behind the platform's generation are
	// brought forward, one at a time.
	platform *platformMover
}

func newReconciler(b backend, eng engineBackend, logger *log.Logger) *reconciler {
	r := &reconciler{
		backend:        b,
		engine:         eng,
		logger:         logger,
		interval:       5 * time.Second,
		createDeadline: 15 * time.Minute,
		deleteTimeout:  10 * time.Minute,
		servingPoll:    servingPoll,
		servingSteady:  3,
		servingTimeout: 5 * time.Minute,
		now:            time.Now,
		inFlight:       map[string]bool{},
		siteWaits:      map[string]string{},
		closeAfter:     map[string]time.Time{},
		closeFailures:  map[string]string{},
		unlifted:       map[string]bool{},
		appProblems:    map[string]string{},
	}
	r.platform = newPlatformMover(r.applySettings, b.PlatformRevision, r.siteReady)
	return r
}

// run looks for work until ctx ends, then waits for the work already running.
func (r *reconciler) run(ctx context.Context) {
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		r.dispatch(ctx)
		select {
		case <-ctx.Done():
			r.wg.Wait()
			return
		case <-ticker.C:
		}
	}
}

// reconcile runs one pass and waits for it. The tests use it instead of run.
func (r *reconciler) reconcile(ctx context.Context) {
	r.dispatch(ctx)
	r.wg.Wait()
}

// dispatch starts the work for every project that needs it and returns at once:
// an install can take minutes, and the next project must not wait for it.
func (r *reconciler) dispatch(ctx context.Context) {
	projects, err := r.backend.ProjectsByStatus(ctx, store.ProjectCreating, store.ProjectDeleting, store.ProjectRemovingBackend)
	if err != nil {
		r.logger.Printf("reconciler: list the projects: %v", err)
		return
	}
	for _, project := range projects {
		if ctx.Err() != nil {
			return
		}
		r.start(ctx, project)
	}

	pending, err := r.backend.ProjectsWithPendingSettings(ctx)
	if err != nil {
		r.logger.Printf("reconciler: list the projects whose settings are pending: %v", err)
		return
	}
	// The projects behind on something a person set go first, each on its own:
	// they wait for nothing. The ones behind by the platform's generation alone
	// follow one at a time, so a whole install does not roll at once.
	for _, project := range pending {
		if ctx.Err() != nil {
			return
		}
		if r.settingsBehind(ctx, project.Ref) {
			r.startSettings(ctx, project)
		}
	}
	// The sites' Ingresses come before any move: a project moves only once its
	// site has a certificate of its own.
	r.syncSites(ctx)
	r.startPlatformMove(ctx, pending)
	r.syncDomains(ctx)
	r.syncApps(ctx)
}

// syncSites puts back a site's Ingress that went missing or was changed, makes
// the one of a new project and removes the ones of a project that is going away.
func (r *reconciler) syncSites(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := syncSites(ctx, r.backend, r.engine); err != nil {
		r.logger.Printf("reconciler: sync the sites' Ingresses: %v", err)
	}
}

// syncDomains puts back a domain's Ingress that went missing or was changed, and
// removes the ones of a domain or a project that is gone. It is one list and
// rarely a write, so it runs on every pass.
func (r *reconciler) syncDomains(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := syncDomains(ctx, r.backend, r.engine); err != nil {
		r.logger.Printf("reconciler: sync the custom domains: %v", err)
	}
}

// siteReady says whether a project's site is served with the certificate of
// its own Ingress. Until it is, no Helm upgrade runs on the project: an upgrade
// renders the template that no longer names the site host, and the project's
// certificate is then the one that covered it.
// A wait is logged when its reason changes, not on every pass.
func (r *reconciler) siteReady(ctx context.Context, ref string) bool {
	ready, reason, err := r.engine.SiteCertificateReady(ctx, ref)
	if err != nil {
		reason = err.Error()
	}
	r.mu.Lock()
	changed := r.siteWaits[ref] != reason
	if ready {
		delete(r.siteWaits, ref)
	} else {
		r.siteWaits[ref] = reason
	}
	r.mu.Unlock()
	if !ready && changed {
		r.logger.Printf("reconciler: %s waits for its site's own certificate before a Helm upgrade: %s", ref, reason)
	}
	return ready
}

// settingsBehind says whether a project is behind on a setting a person made,
// which is applied at once and does not wait for the projects moving to the
// platform's generation.
func (r *reconciler) settingsBehind(ctx context.Context, ref string) bool {
	stored, err := r.backend.ProjectAuthSettings(ctx, ref)
	if err != nil {
		r.logger.Printf("reconciler: auth settings of %s: %v", ref, err)
		return false
	}
	smtpRevision, smtpApplied, err := r.backend.SMTPRevisions(ctx, ref)
	if err != nil {
		r.logger.Printf("reconciler: mail settings of %s: %v", ref, err)
		return false
	}
	return stored.Pending() || smtpApplied < smtpRevision
}

// startPlatformMove moves the next project that is behind by the platform's
// revision, unless one is being moved already. The move takes the same claim
// create, delete and the settings do, so two of them never run Helm on the
// same release at once.
func (r *reconciler) startPlatformMove(ctx context.Context, pending []store.Project) {
	project, ok := r.platform.next(ctx, pending)
	if !ok {
		return
	}
	if !r.claim(project.Ref) {
		return
	}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer r.release(project.Ref)
		ok := r.platform.move(ctx, project)
		r.platform.done(project.Ref, ok)
		if !ok {
			r.logger.Printf("reconciler: %s is not at the platform's revision yet, trying it again in %s",
				project.Ref, r.platform.retryAfter)
		}
	}()
}

// startSettings hands one project's pending settings to a goroutine of its own,
// under the same claim create and delete take, so two passes never run Helm on
// the same release at once.
func (r *reconciler) startSettings(ctx context.Context, project store.Project) {
	if !r.claim(project.Ref) {
		return
	}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer r.release(project.Ref)
		r.applySettings(ctx, project)
	}()
}

// start hands one project to its own goroutine, unless one is already on it.
func (r *reconciler) start(ctx context.Context, project store.Project) {
	if !r.claim(project.Ref) {
		return
	}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer r.release(project.Ref)
		switch project.Status {
		case store.ProjectCreating:
			r.create(ctx, project)
		case store.ProjectDeleting:
			r.delete(ctx, project)
		case store.ProjectRemovingBackend:
			r.removeBackend(ctx, project)
		}
	}()
}

func (r *reconciler) claim(ref string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.inFlight[ref] {
		return false
	}
	r.inFlight[ref] = true
	return true
}

func (r *reconciler) release(ref string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.inFlight, ref)
}

// create installs a project and moves it to healthy once the engine reports it
// ready. An install failure or the deadline moves it to failed, with the reason
// in the audit event.
func (r *reconciler) create(ctx context.Context, project store.Project) {
	token, err := r.syncToken(ctx, project.Ref)
	if err != nil {
		r.logger.Printf("reconciler: sync token of %s: %v", project.Ref, err)
		r.failIfOverdue(ctx, project, "the sync token could not be drawn")
		return
	}

	auth, err := r.engineAuthSettings(ctx, project.Ref)
	if err != nil {
		r.logger.Printf("reconciler: auth settings of %s: %v", project.Ref, err)
		r.failIfOverdue(ctx, project, "the auth settings could not be read")
		return
	}

	err = r.engine.Create(ctx, project.Ref, engine.CreateParams{SyncToken: token, Auth: auth, Generation: project.BackendGeneration})
	switch {
	case err == nil:
		// The hash lands only after the install that wrote the Secret with
		// this token succeeded: an install that failed leaves no row, so
		// the next pass draws a token that matches what it writes.
		if _, err := r.backend.EnsureSyncToken(ctx, project.Ref, store.SyncTokenDigest(token)); err != nil {
			r.logger.Printf("reconciler: keep the sync token of %s: %v", project.Ref, err)
			r.failIfOverdue(ctx, project, "the sync token could not be kept")
			return
		}
	case errors.Is(err, engine.ErrInstallFailed):
		r.markFailed(ctx, project, "the install failed: "+err.Error())
		return
	case errors.Is(err, engine.ErrInstallInProgress):
		// A release that never finished installing is what a process killed
		// mid-install leaves behind, and nothing will finish it. The operator
		// may have brought the stack up anyway, so Ready wins; otherwise the
		// namespace goes and the next pass installs from scratch.
		if r.ready(ctx, project) {
			return
		}
		r.restartInstall(ctx, project)
		return
	default:
		r.logger.Printf("reconciler: create %s: %v", project.Ref, err)
		r.failIfOverdue(ctx, project, "the install did not finish")
		return
	}

	r.markFromStatus(ctx, project)
}

// syncToken hands the API the plaintext of the project's sync token. The
// Secret in the project's namespace is the only place it lives, so that is
// where a reinstall reads it from; a project without one gets a fresh token,
// kept in the Secret this create is about to write.
func (r *reconciler) syncToken(ctx context.Context, ref string) (string, error) {
	token, err := r.engine.SyncToken(ctx, ref)
	if err == nil {
		return token, nil
	}
	plaintext, _, err := store.NewSyncToken()
	if err != nil {
		return "", fmt.Errorf("draw a sync token: %w", err)
	}
	return plaintext, nil
}

// ready marks a project healthy when the engine reports it ready, and says
// whether it did.
func (r *reconciler) ready(ctx context.Context, project store.Project) bool {
	status, err := r.engine.Status(ctx, project.Ref)
	if err != nil {
		r.logger.Printf("reconciler: status %s: %v", project.Ref, err)
		return false
	}
	if status.State != engine.StateReady {
		return false
	}
	r.setStatus(ctx, project, store.ProjectHealthy, status.Reason)
	return true
}

// restartInstall removes a project whose install died and lets the next pass
// create it again.
func (r *reconciler) restartInstall(ctx context.Context, project store.Project) {
	r.logger.Printf("reconciler: the install of %s never finished, removing it to install it again", project.Ref)
	deleteCtx, cancel := context.WithTimeout(ctx, r.deleteTimeout)
	defer cancel()
	if err := r.engine.Delete(deleteCtx, project.Ref); err != nil {
		r.logger.Printf("reconciler: remove the half-installed %s: %v", project.Ref, err)
	}
}

// markFromStatus moves a project on what the engine reports about it.
func (r *reconciler) markFromStatus(ctx context.Context, project store.Project) {
	status, err := r.engine.Status(ctx, project.Ref)
	if err != nil {
		r.logger.Printf("reconciler: status %s: %v", project.Ref, err)
		r.failIfOverdue(ctx, project, "the project status could not be read")
		return
	}
	switch status.State {
	case engine.StateReady:
		r.setStatus(ctx, project, store.ProjectHealthy, status.Reason)
	case engine.StateFailed:
		r.markFailed(ctx, project, status.Reason)
	default:
		r.failIfOverdue(ctx, project, status.Reason)
	}
}

// delete removes a project from the cluster and marks it deleted. A failed
// delete leaves the project in deleting, and the next pass retries it.
func (r *reconciler) delete(ctx context.Context, project store.Project) {
	deleteCtx, cancel := context.WithTimeout(ctx, r.deleteTimeout)
	defer cancel()
	if err := r.engine.Delete(deleteCtx, project.Ref); err != nil {
		r.logger.Printf("reconciler: delete %s: %v", project.Ref, err)
		return
	}
	if _, err := r.backend.MarkProjectDeleted(ctx, store.SystemActor, project.Ref); err != nil {
		r.logger.Printf("reconciler: mark %s deleted: %v", project.Ref, err)
	}
}

// failIfOverdue moves a project to failed when it has been creating for longer
// than the deadline, and does nothing otherwise. A backend added later counts
// from its add.
func (r *reconciler) failIfOverdue(ctx context.Context, project store.Project, reason string) {
	since := project.CreatedAt
	if project.BackendRequestedAt != nil {
		since = *project.BackendRequestedAt
	}
	if r.now().Sub(since) < r.createDeadline {
		return
	}
	r.markFailed(ctx, project, "not ready after "+r.createDeadline.String()+": "+reason)
}

func (r *reconciler) markFailed(ctx context.Context, project store.Project, reason string) {
	r.setStatus(ctx, project, store.ProjectFailed, reason)
}

// setStatus moves a project and logs a change that lost a race with another
// writer instead of failing the pass: the row is the truth, not this loop.
func (r *reconciler) setStatus(ctx context.Context, project store.Project, status store.ProjectStatus, reason string) {
	if _, err := r.backend.SetProjectStatusWithReason(ctx, store.SystemActor, project.Ref, status, reason); err != nil {
		r.logger.Printf("reconciler: move %s to %s: %v", project.Ref, status, err)
	}
}

// waitServing waits for a moved project to serve again. One that does not is
// logged and counted as moved, so the next one goes on and install.sh names it.
func (r *reconciler) waitServing(ctx context.Context, ref string) bool {
	started := r.now()
	deadline := started.Add(r.servingTimeout)
	steady := 0
	reason := ""
	for {
		serving, why, err := r.engine.Serving(ctx, ref)
		switch {
		case err != nil:
			steady, reason = 0, err.Error()
		case serving:
			steady++
		default:
			steady, reason = 0, why
		}
		if steady >= r.servingSteady {
			r.logger.Printf("reconciler: %s serves on this platform, %s after its move", ref, r.now().Sub(started).Round(time.Second))
			return true
		}
		if !r.now().Before(deadline) {
			r.logger.Printf("reconciler: %s does not serve %s after its move (%s): moving on to the next project",
				ref, r.servingTimeout, reason)
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(r.servingPoll):
		}
	}
}

package main

import (
	"context"
	"errors"
	"strings"
	"time"

	"sibilla/internal/appimage"
	"sibilla/internal/engine"
	"sibilla/internal/store"
)

// appReadyTimeout is how long a pending deploy's pod has to take connections
// before the deploy fails and the live one keeps serving.
const appReadyTimeout = 5 * time.Minute

// appTimeoutLines is how much of a pod that never got ready a failed deploy keeps.
const appTimeoutLines = 20

// syncApps runs the app of every project that has one, as the store says, and
// removes the app namespaces nobody wants: a project gone, or one whose live
// deploy is files again. A pending deploy goes live or fails here.
func (r *reconciler) syncApps(ctx context.Context) {
	if !r.engine.Apps() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	targets, err := r.backend.AppTargets(ctx)
	if err != nil {
		r.logger.Printf("reconciler: list the apps: %v", err)
		return
	}
	wanted := make(map[string]bool, len(targets))
	for _, target := range targets {
		wanted[target.Ref] = true
		r.noteAppProblem(target.Ref, r.runApp(ctx, target))
	}

	refs, err := r.engine.AppRefs(ctx)
	if err != nil {
		r.logger.Printf("reconciler: list the app namespaces: %v", err)
		return
	}
	for _, ref := range refs {
		if wanted[ref] {
			continue
		}
		if err := r.engine.RemoveApp(ctx, ref); err != nil {
			r.logger.Printf("reconciler: remove the app of %s: %v", ref, err)
			continue
		}
		r.logger.Printf("reconciler: removed the app of %s", ref)
	}
}

// runApp applies one app and, while its deploy is pending, moves it live once
// its pod is ready or fails it.
func (r *reconciler) runApp(ctx context.Context, target store.AppTarget) error {
	variables, err := r.backend.AppVariables(ctx, target.Ref)
	if err != nil {
		return err
	}
	env := make(map[string]string, len(variables))
	for _, variable := range variables {
		env[variable.Name] = variable.Value
	}
	var credentials *appimage.Credentials
	registry, err := r.backend.AppRegistryOf(ctx, target.Ref)
	switch {
	case err == nil:
		credentials = &appimage.Credentials{Registry: registry.Registry, Username: registry.Username, Password: registry.Password}
	case !errors.Is(err, store.ErrNotFound):
		return err
	}

	deploy := target.Deploy
	if err := r.engine.ApplyApp(ctx, engine.App{
		Ref: target.Ref, Deploy: deploy.Number, Image: deploy.ImageDigest, Port: deploy.Port,
		MemoryMiB: deploy.MemoryMiB, Env: env, Registry: credentials,
	}); err != nil {
		return err
	}
	if !target.Pending {
		return nil
	}

	state, err := r.engine.AppStateOf(ctx, target.Ref, deploy.Number)
	if err != nil {
		return err
	}
	reason := state.Failed
	switch {
	case state.Ready:
		if err := r.backend.MarkAppReady(ctx, target.Ref, deploy.Number); err != nil {
			return err
		}
		r.logger.Printf("reconciler: deploy %d of %s is live", deploy.Number, target.Ref)
		return nil
	case reason == "" && r.now().Sub(target.PendingSince) >= appReadyTimeout:
		reason = "not ready within " + appReadyTimeout.String() + ": " + state.Waiting
		if logs, err := r.engine.AppLogs(ctx, target.Ref, appTimeoutLines, false); err == nil && strings.TrimSpace(logs) != "" {
			reason += "; its last lines:\n" + strings.TrimRight(logs, "\n")
		}
	}
	if reason == "" {
		return nil
	}
	if err := r.backend.FailAppDeploy(ctx, target.Ref, deploy.Number, reason); err != nil {
		return err
	}
	r.logger.Printf("reconciler: deploy %d of %s failed: %s", deploy.Number, target.Ref, reason)
	return nil
}

// noteAppProblem logs an app's error when it changes, not on every pass.
func (r *reconciler) noteAppProblem(ref string, err error) {
	message := ""
	if err != nil {
		message = err.Error()
	}
	r.mu.Lock()
	changed := r.appProblems[ref] != message
	if message == "" {
		delete(r.appProblems, ref)
	} else {
		r.appProblems[ref] = message
	}
	r.mu.Unlock()
	if changed && message != "" {
		r.logger.Printf("reconciler: the app of %s: %s", ref, message)
	}
}

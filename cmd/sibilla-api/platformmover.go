package main

import (
	"context"
	"time"

	"sibilla/internal/engine"
	"sibilla/internal/store"
)

// retryAfter is how long a project whose platform move failed is left alone
// before the reconciler tries it again.
const retryAfter = 5 * time.Minute

// platformMover brings the projects behind the platform's generation forward,
// one at a time. A project that fails is tried again after retryAfter and the
// next one is moved meanwhile, so one broken project does not hold up the rest.
type platformMover struct {
	// move is one project's move, which is the reconciler's applySettings.
	move func(ctx context.Context, project store.Project) bool
	// current is the platform revision the projects are brought to.
	current func(ctx context.Context, ref string) (revision, applied int, err error)
	// retryAfter is how long a failed project is left alone. The tests shorten it.
	retryAfter time.Duration
	now        func() time.Time

	// failed holds the moment each project's move failed, so it is skipped
	// until the retry is due.
	failed map[string]time.Time
}

func newPlatformMover(move func(context.Context, store.Project) bool,
	current func(context.Context, string) (int, int, error)) *platformMover {
	return &platformMover{
		move:       move,
		current:    current,
		retryAfter: retryAfter,
		now:        time.Now,
		failed:     map[string]time.Time{},
	}
}

// next picks the one project to move now: the first one that is behind and is
// not waiting for a retry. A move already running is the caller's to know about:
// the reconciler asks this only when it has none.
func (m *platformMover) next(ctx context.Context, projects []store.Project) (store.Project, bool) {
	now := m.now()
	for _, project := range projects {
		if failedAt, ok := m.failed[project.Ref]; ok && now.Sub(failedAt) < m.retryAfter {
			continue
		}
		revision, applied, err := m.current(ctx, project.Ref)
		if err != nil {
			// Reading the revision is a store read that a project deleted
			// meanwhile can fail: it is not a move to start.
			continue
		}
		if applied >= revision {
			delete(m.failed, project.Ref)
			continue
		}
		return project, true
	}
	return store.Project{}, false
}

// done records how a move ended: a failure is left alone until its retry, a
// success is forgotten.
func (m *platformMover) done(ref string, ok bool) {
	if ok {
		delete(m.failed, ref)
		return
	}
	m.failed[ref] = m.now()
}

// left lists the projects still behind, for the summary a command prints.
func (m *platformMover) left(ctx context.Context, projects []store.Project) []store.Project {
	var behind []store.Project
	for _, project := range projects {
		revision, applied, err := m.current(ctx, project.Ref)
		if err != nil {
			behind = append(behind, project)
			continue
		}
		if applied < revision {
			behind = append(behind, project)
		}
	}
	return behind
}

// engineSettingsAuth is what a project's install gets: the auth settings it
// stored, or the platform's defaults.
func engineSettingsAuth(r *reconciler, ctx context.Context, ref string) (engine.AuthSettings, bool) {
	stored, err := r.backend.ProjectAuthSettings(ctx, ref)
	if err != nil {
		r.logger.Printf("reconciler: auth settings of %s: %v", ref, err)
		return engine.AuthSettings{}, false
	}
	return engine.AuthSettings(defaultAuthSettings(stored, r.engine.PublicURL(ref), r.engine.SiteURL(ref))), true
}

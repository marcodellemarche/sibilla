package main

import (
	"context"
	"time"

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
	// siteReady says whether a project's site has a certificate of its own, which
	// it needs before a move takes the site host off the project's certificate.
	siteReady func(ctx context.Context, ref string) bool
	// retryAfter is how long a failed project is left alone. The tests shorten it.
	retryAfter time.Duration
	now        func() time.Time

	// failed holds the moment each project's move failed, so it is skipped
	// until the retry is due.
	failed map[string]time.Time
}

func newPlatformMover(move func(context.Context, store.Project) bool,
	current func(context.Context, string) (int, int, error),
	siteReady func(context.Context, string) bool) *platformMover {
	return &platformMover{
		move:       move,
		current:    current,
		siteReady:  siteReady,
		retryAfter: retryAfter,
		now:        time.Now,
		failed:     map[string]time.Time{},
	}
}

// next picks the one project to move now: the first one that is behind, is
// not waiting for a retry and has its site's own certificate. A move already running is the caller's to know about:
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
		if !m.siteReady(ctx, project.Ref) {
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

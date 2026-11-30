package main

import (
	"context"
	"sync"

	"sibilla/internal/engine"
)

// fakeApps is the app side of fakeEngine: the apps applied, by ref, the state
// each deploy reports and the logs a test wants answered.
type fakeApps struct {
	mu      sync.Mutex
	running map[string]engine.App
	removed []string
	states  map[int]engine.AppState
	logs    string
	noApp   bool
}

func (f *fakeEngine) apps() *fakeApps { return f.appsState }

func (f *fakeEngine) Apps() bool { return true }

func (f *fakeEngine) ApplyApp(_ context.Context, app engine.App) error {
	apps := f.apps()
	apps.mu.Lock()
	defer apps.mu.Unlock()
	apps.running[app.Ref] = app
	return nil
}

func (f *fakeEngine) RemoveApp(_ context.Context, ref string) error {
	apps := f.apps()
	apps.mu.Lock()
	defer apps.mu.Unlock()
	if _, ok := apps.running[ref]; ok {
		delete(apps.running, ref)
		apps.removed = append(apps.removed, ref)
	}
	return nil
}

func (f *fakeEngine) AppRefs(context.Context) ([]string, error) {
	apps := f.apps()
	apps.mu.Lock()
	defer apps.mu.Unlock()
	refs := make([]string, 0, len(apps.running))
	for ref := range apps.running {
		refs = append(refs, ref)
	}
	return refs, nil
}

func (f *fakeEngine) AppStateOf(_ context.Context, _ string, deploy int) (engine.AppState, error) {
	apps := f.apps()
	apps.mu.Lock()
	defer apps.mu.Unlock()
	if state, ok := apps.states[deploy]; ok {
		return state, nil
	}
	return engine.AppState{Waiting: "the pod is starting"}, nil
}

func (f *fakeEngine) AppLogs(context.Context, string, int64, bool) (string, error) {
	apps := f.apps()
	apps.mu.Lock()
	defer apps.mu.Unlock()
	if apps.noApp {
		return "", engine.ErrNoApp
	}
	return apps.logs, nil
}

// setAppState makes a deploy report state.
func (f *fakeEngine) setAppState(deploy int, state engine.AppState) {
	apps := f.apps()
	apps.mu.Lock()
	defer apps.mu.Unlock()
	apps.states[deploy] = state
}

// runningApp answers the app a ref runs, if any.
func (f *fakeEngine) runningApp(ref string) (engine.App, bool) {
	apps := f.apps()
	apps.mu.Lock()
	defer apps.mu.Unlock()
	app, ok := apps.running[ref]
	return app, ok
}

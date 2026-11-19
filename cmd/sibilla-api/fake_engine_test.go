package main

import (
	"context"
	"errors"
	"sync"

	"sibilla/deploy"
	"sibilla/internal/engine"
)

// testVersions is the pinned set the tests render responses from. It is the
// real one, so a change to versions.env shows up here.
var testVersions = mustVersions()

func mustVersions() deploy.Versions {
	versions, err := deploy.Load()
	if err != nil {
		panic(err)
	}
	return versions
}

const testProjectDomain = "sibilla.localhost"

// fakeEngine is the engine the route and reconciler tests run against. Every
// call is recorded, so a test can say what the reconciler did, and each ref's
// behaviour is set by the test.
type fakeEngine struct {
	mu sync.Mutex
	// statuses and createErrors are keyed by ref; a missing ref means a
	// project that is creating.
	statuses     map[string]engine.Status
	createErrors map[string]error
	statusErrors map[string]error
	deleteErrors map[string]error
	keys         engine.Keys
	keysError    error
	// createBlock holds a ref's Create until the channel is closed, so a test
	// can prove one slow install does not hold up the others.
	createBlock map[string]chan struct{}

	created []string
	deleted []string
}

func newFakeEngine() *fakeEngine {
	return &fakeEngine{
		statuses:     map[string]engine.Status{},
		createErrors: map[string]error{},
		statusErrors: map[string]error{},
		deleteErrors: map[string]error{},
		createBlock:  map[string]chan struct{}{},
		keys: engine.Keys{
			PublishableKey: "sb_publishable_test",
			SecretKey:      "sb_secret_test",
			AnonKey:        "anon-jwt-test",
			ServiceKey:     "service-jwt-test",
			JWTSecret:      "jwt-secret-test",
			DBPassword:     "db-password-test",
		},
	}
}

func (f *fakeEngine) Create(ctx context.Context, ref string) error {
	f.mu.Lock()
	f.created = append(f.created, ref)
	block := f.createBlock[ref]
	err := f.createErrors[ref]
	f.mu.Unlock()
	if block != nil {
		<-block
	}
	return err
}

// blockCreate makes Create for a ref wait until the returned func is called.
func (f *fakeEngine) blockCreate(ref string) (release func()) {
	block := make(chan struct{})
	f.mu.Lock()
	f.createBlock[ref] = block
	f.mu.Unlock()
	var once sync.Once
	return func() { once.Do(func() { close(block) }) }
}

func (f *fakeEngine) Status(ctx context.Context, ref string) (engine.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.statusErrors[ref]; err != nil {
		return engine.Status{}, err
	}
	status, ok := f.statuses[ref]
	if !ok {
		return engine.Status{State: engine.StateCreating, Reason: "waiting"}, nil
	}
	return status, nil
}

func (f *fakeEngine) Keys(ctx context.Context, ref string) (engine.Keys, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.keysError != nil {
		return engine.Keys{}, f.keysError
	}
	return f.keys, nil
}

func (f *fakeEngine) Delete(ctx context.Context, ref string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, ref)
	return f.deleteErrors[ref]
}

// setStatus makes Status answer this for a ref.
func (f *fakeEngine) setStatus(ref string, status engine.Status) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statuses[ref] = status
}

// setCreateError makes Create fail for a ref.
func (f *fakeEngine) setCreateError(ref string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createErrors[ref] = err
}

// setStatusError makes Status fail for a ref.
func (f *fakeEngine) setStatusError(ref string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statusErrors[ref] = err
}

// setDeleteError makes Delete fail for a ref, and clearDeleteError takes it
// back.
func (f *fakeEngine) setDeleteError(ref string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err == nil {
		delete(f.deleteErrors, ref)
		return
	}
	f.deleteErrors[ref] = err
}

// createdRefs and deletedRefs are what the reconciler asked for, in order.
func (f *fakeEngine) createdRefs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.created...)
}

func (f *fakeEngine) deletedRefs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.deleted...)
}

// errEngineUnavailable is the engine failing for a reason the reconciler can
// only log.
var errEngineUnavailable = errors.New("the cluster is not reachable")

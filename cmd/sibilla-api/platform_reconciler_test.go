package main

// The projects behind the platform's generation: moved one at a time, a failure
// retried after five minutes without holding up the next, the functions main
// service written before the upgrade that restarts the pod mounting it.

import (
	"context"
	"io"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"sibilla/internal/engine"
	"sibilla/internal/store"
)

// setPlatform records a platform generation the way the API does at start, so
// every live project is behind it.
func setPlatform(t *testing.T, s *store.Store, generation string) {
	t.Helper()
	if _, err := s.SetPlatformGeneration(context.Background(), generation); err != nil {
		t.Fatalf("SetPlatformGeneration: %v", err)
	}
}

// platformAPI is a handler, a store and a fake engine with three healthy
// projects that are installed and at the platform they were made with.
func platformAPI(t *testing.T, names ...string) (context.Context, *store.Store, *fakeEngine, []string) {
	t.Helper()
	handler, s, fake, _ := newProjectAPIWithURL(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	ctx := context.Background()

	refs := make([]string, 0, len(names))
	for _, name := range names {
		created := healthyProjectWithToken(t, handler, s, token, org.Slug, name)
		refs = append(refs, created.Ref)
		fake.setStatus(created.Ref, engine.Status{State: engine.StateReady})
	}
	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0))
	r.reconcile(ctx)
	if applied := fake.appliedRefs(); len(applied) != 0 {
		t.Fatalf("the install applied settings it did not need: %v", applied)
	}
	return ctx, s, fake, refs
}

func TestANewPlatformGenerationMovesEveryLiveProject(t *testing.T) {
	ctx, s, fake, refs := platformAPI(t, "one", "two")

	setPlatform(t, s, "generation-1")
	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0))
	for range refs {
		r.reconcile(ctx)
	}

	for _, ref := range refs {
		revision, applied, err := s.PlatformRevision(ctx, ref)
		if err != nil {
			t.Fatalf("PlatformRevision of %s: %v", ref, err)
		}
		if applied != revision {
			t.Errorf("%s is at revision %d applied %d, want them equal", ref, revision, applied)
		}
		if calls := len(fake.authAppliedFor(ref)); calls != 1 {
			t.Errorf("%s was upgraded %d times, want once", ref, calls)
		}
	}

	// And the generation is not moved again by a later pass: a restart of the
	// API with the same image changes nothing.
	r.reconcile(ctx)
	for _, ref := range refs {
		if calls := len(fake.authAppliedFor(ref)); calls != 1 {
			t.Errorf("a later pass upgraded %s again: %d calls", ref, calls)
		}
	}
}

// The same generation twice moves nothing, which is what a restart of the API
// with the same image has to be.
func TestTheSameGenerationMovesNothing(t *testing.T) {
	ctx, s, fake, refs := platformAPI(t, "one")
	setPlatform(t, s, "generation-1")

	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0))
	r.reconcile(ctx)
	setPlatform(t, s, "generation-1")
	r.reconcile(ctx)

	if calls := len(fake.authAppliedFor(refs[0])); calls != 1 {
		t.Errorf("the project was upgraded %d times for one generation, want once", calls)
	}
}

// One at a time: with three projects behind, the first pass starts one move and
// no more, and the second pass starts the next one only once the first is done.
func TestTheProjectsAreMovedOneAtATime(t *testing.T) {
	ctx, s, fake, refs := platformAPI(t, "one", "two", "three")
	setPlatform(t, s, "generation-1")

	release := fake.blockApply()
	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0))
	go r.dispatch(ctx)

	// One move is in flight and the other two are waiting, whichever the order.
	waitFor(t, func() bool { return fake.inFlightApplies() == 1 })
	if started := len(fake.appliedRefs()); started != 1 {
		t.Fatalf("%d moves started at once, want one: %v", started, fake.appliedRefs())
	}
	// A pass while it runs starts nothing else.
	r.dispatch(ctx)
	if started := len(fake.appliedRefs()); started != 1 {
		t.Fatalf("a second pass started another move: %v", fake.appliedRefs())
	}

	release()
	r.wg.Wait()
	if started := len(fake.appliedRefs()); started != 1 {
		t.Fatalf("%d moves ran, want one: %v", started, fake.appliedRefs())
	}

	// The next pass moves the next one, and the one after that the last.
	r.reconcile(ctx)
	r.reconcile(ctx)
	if started := len(fake.appliedRefs()); started != len(refs) {
		t.Fatalf("%d moves ran over three passes, want %d: %v", started, len(refs), fake.appliedRefs())
	}
}

// A move that fails is tried again after five minutes, and the next project is
// moved meanwhile: one broken project does not stop an install.
func TestAFailingProjectDoesNotHoldUpTheNext(t *testing.T) {
	ctx, s, fake, _ := platformAPI(t, "one", "two")
	setPlatform(t, s, "generation-1")
	fake.setAuthApplyError(errFake("the upgrade did not finish"))

	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0))
	r.reconcile(ctx)
	// The second project is moved even though the first one failed.
	r.reconcile(ctx)

	moved := fake.appliedRefs()
	if len(moved) != 2 {
		t.Fatalf("%d moves ran, want two: %v", len(moved), moved)
	}
	failed := moved[0]
	revision, applied, err := s.PlatformRevision(ctx, failed)
	if err != nil {
		t.Fatalf("PlatformRevision: %v", err)
	}
	if applied >= revision {
		t.Fatalf("a failed move was marked applied: revision %d, applied %d", revision, applied)
	}

	// Before its retry is due it is skipped: no pass tries it again.
	fake.setAuthApplyError(nil)
	for i := 0; i < 3; i++ {
		r.reconcile(ctx)
	}
	if calls := len(fake.authAppliedFor(failed)); calls != 1 {
		t.Fatalf("the failed project was tried %d times before its retry, want once", calls)
	}

	// After five minutes it is tried again, and this time it works.
	r.platform.now = func() time.Time { return time.Now().Add(6 * time.Minute) }
	r.reconcile(ctx)
	revision, applied, err = s.PlatformRevision(ctx, failed)
	if err != nil {
		t.Fatalf("PlatformRevision: %v", err)
	}
	if applied != revision {
		t.Errorf("the retry did not bring %s to revision %d: applied %d", failed, revision, applied)
	}
	if calls := len(fake.authAppliedFor(failed)); calls != 2 {
		t.Errorf("the failed project was tried %d times, want twice", calls)
	}
}

// A setting a person made does not wait for the projects moving to the new
// generation: it is applied while a move is in flight.
func TestASettingDoesNotWaitForThePlatformMove(t *testing.T) {
	ctx, s, fake, refs := platformAPI(t, "one", "two")
	setPlatform(t, s, "generation-1")

	release := fake.blockApply()
	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0))
	go r.dispatch(ctx)
	waitFor(t, func() bool { return fake.inFlightApplies() == 1 })

	// The project whose move is not in flight gets a setting of its own.
	moving := fake.appliedRefs()[0]
	var setting string
	for _, ref := range refs {
		if ref != moving {
			setting = ref
		}
	}
	if _, err := s.SetProjectAuthSettings(ctx, store.SystemActor, setting, store.ProjectAuthSettingsParams{
		SiteURL: "https://app.example.test", URIAllowList: "https://app.example.test/**",
	}); err != nil {
		t.Fatalf("write the auth settings: %v", err)
	}
	r.dispatch(ctx)
	waitFor(t, func() bool { return len(fake.authAppliedFor(setting)) == 1 })

	release()
	r.wg.Wait()
	settings, err := s.ProjectAuthSettings(ctx, setting)
	if err != nil {
		t.Fatalf("read the auth settings: %v", err)
	}
	if settings.Pending() {
		t.Errorf("the setting is still pending: %+v", settings)
	}
}

// The functions main service is a ConfigMap mounted by subPath: a pod does not
// see a new one until it restarts, so it is written before the upgrade.
func TestTheFunctionsMainServiceIsWrittenBeforeTheUpgrade(t *testing.T) {
	ctx, s, fake, refs := platformAPI(t, "one")
	setPlatform(t, s, "generation-1")

	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0))
	r.reconcile(ctx)

	if len(fake.configMaps) != 1 || fake.configMaps[0] != refs[0] {
		t.Fatalf("the main service was written for %v, want %s once", fake.configMaps, refs[0])
	}
	order := fake.callOrder()
	want := []string{"configmap", "settings"}
	if len(order) != len(want) || order[0] != want[0] || order[1] != want[1] {
		t.Errorf("the calls were %v, want %v", order, want)
	}
}

// waitFor waits until done says so, and fails the test after ten seconds.
func waitFor(t *testing.T, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if done() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the reconciler did not get there within ten seconds")
}

// appliedRefs is the refs the settings were applied to, in order.
func (f *fakeEngine) appliedRefs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	refs := make([]string, 0, len(f.authApplied))
	for _, call := range f.authApplied {
		refs = append(refs, call.ref)
	}
	return refs
}

// blockApply makes every settings upgrade wait until the returned func is
// called, so a test can watch one move at a time.
func (f *fakeEngine) blockApply() (release func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	block := make(chan struct{})
	f.applyBlock = block
	var once sync.Once
	return func() {
		once.Do(func() { close(block) })
	}
}

// inFlightApplies is how many settings upgrades are running right now.
func (f *fakeEngine) inFlightApplies() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.applying
}

// callOrder is the order the two calls that restart a pod's mounts came in.
func (f *fakeEngine) callOrder() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// A move ends when the project serves again, not when Helm is done: the next
// project's upgrade starts only after the one before it answers.
func TestTheNextProjectMovesOnceTheOneBeforeServes(t *testing.T) {
	ctx, s, fake, refs := platformAPI(t, "one", "two", "three")
	setPlatform(t, s, "generation-1")
	for _, ref := range refs {
		fake.setNotServingFor(ref, 4)
	}

	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0))
	for range refs {
		r.reconcile(ctx)
	}

	moves := fake.moveLog()
	if len(moves) != 2*len(refs) {
		t.Fatalf("the moves were %v, want an upgrade and a serving answer per project", moves)
	}
	for i := 0; i < len(moves); i += 2 {
		ref := moves[i][len("apply "):]
		if moves[i] != "apply "+ref || moves[i+1] != "serves "+ref {
			t.Fatalf("the moves were %v: %s did not serve before the next upgrade", moves, ref)
		}
	}
	for _, ref := range refs {
		if revision, applied, err := s.PlatformRevision(ctx, ref); err != nil || applied != revision {
			t.Errorf("%s is at revision %d applied %d (%v), want it moved", ref, revision, applied, err)
		}
	}
}

// A project that does not come back is logged and counted as moved, so the
// next one is not held up and the next upgrade is not refused for it.
func TestAProjectThatDoesNotServeIsLoggedAndTheNextGoesOn(t *testing.T) {
	ctx, s, fake, refs := platformAPI(t, "one", "two")
	setPlatform(t, s, "generation-1")
	fake.setNotServingFor(refs[0], -1)
	fake.setNotServingFor(refs[1], -1)

	logs := &syncBuffer{}
	r := newReconciler(storeBackend{s}, fake, log.New(logs, "", 0))
	r.servingTimeout = 20 * time.Millisecond
	for range refs {
		r.reconcile(ctx)
	}

	for _, ref := range refs {
		if revision, applied, err := s.PlatformRevision(ctx, ref); err != nil || applied != revision {
			t.Errorf("%s is at revision %d applied %d (%v), want it counted as moved", ref, revision, applied, err)
		}
		if !strings.Contains(logs.String(), ref+" does not serve") {
			t.Errorf("the log does not name %s: %s", ref, logs.String())
		}
	}
	if !strings.Contains(logs.String(), "postgres-0 is not ready") {
		t.Errorf("the log does not say why: %s", logs.String())
	}
}

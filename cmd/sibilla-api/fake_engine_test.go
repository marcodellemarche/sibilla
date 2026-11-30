package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"sibilla/deploy"
	"sibilla/internal/backup"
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

// testPublicJWK is the public JWK the fake signing keys answer, built the way
// the engine builds one out of the operator's jwt-keys.
func testPublicJWK() (kid, ecPublic string) {
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	kid = "0123456789abcdef"
	ecPublic = fmt.Sprintf(`{"kty":"EC","crv":"P-256","x":%q,"y":%q,"kid":%q,"alg":"ES256","use":"sig","key_ops":["verify"]}`,
		base64.RawURLEncoding.EncodeToString(private.X.FillBytes(make([]byte, 32))),
		base64.RawURLEncoding.EncodeToString(private.Y.FillBytes(make([]byte, 32))),
		kid)
	return kid, ecPublic
}

// fakeEngine is the engine the route and reconciler tests run against. Every
// call is recorded, so a test can say what the reconciler did, and each ref's
// behaviour is set by the test.
type fakeEngine struct {
	backups   engine.BackupStatus
	appsState *fakeApps
	mu        sync.Mutex
	// statuses and createErrors are keyed by ref; a missing ref means a
	// project that is creating.
	statuses     map[string]engine.Status
	createErrors map[string]error
	statusErrors map[string]error
	deleteErrors map[string]error
	// missingStacks holds the refs whose namespace is not there; any other
	// ref's is.
	missingStacks map[string]bool
	keys          engine.Keys
	keysError     error
	// createBlock holds a ref's Create until the channel is closed, so a test
	// can prove one slow install does not hold up the others.
	createBlock map[string]chan struct{}
	// syncTokens holds the sync token of each Create, in the order they ran.
	syncTokens []string
	// createParams holds each Create's whole parameters, in the order they ran.
	createParams []createCall

	// The database side: the login role and the secrets a test asked for, and
	// the errors it wants back.
	loginRole      engine.LoginRole
	loginRoleError error
	loginRoleTTL   time.Duration
	loginRoleCalls int
	secrets        map[string]engine.Secret
	secretsError   error
	secretsSet     []map[string]string
	secretsDeleted [][]string
	types          string
	typesError     error
	typesSchemas   [][]string

	// The SQL side: the rows, the history and the errors a test asked for.
	queryCalls      []string
	queryReadOnly   []bool
	queryRows       map[string]fakeRow
	queryError      error
	migrations      []engine.Migration
	migrationsError error
	applyCalls      []struct{ name, query string }
	applyError      error

	// The Envoy side: where Studio is proxied to and the credential added.
	envoyAuth      engine.EnvoyAuth
	envoyAuthError error
	envoyURL       string

	created []string
	deleted []string

	// The auth settings side: every ApplyAuthSettings call and the error a
	// test wants back.
	authApplied     []authApplied
	authApplyError  error
	smtpEnsured     []string
	smtpEnsureError error
	// configMaps is the order the functions main service and the settings
	// were written in, so a test can say the ConfigMap came before the
	// upgrade that restarts the pod mounting it.
	configMaps []string
	onApply    func()
	// publicDomain is what PublicURL builds a project's address from.
	publicDomain string
	// generation is what PlatformGeneration answers.
	generation string
	// applyBlock holds every settings upgrade until it is closed, and applying
	// counts the ones running, so a test can watch one move at a time.
	applyBlock chan struct{}
	applying   int
	// calls is the order the ConfigMap write and the settings upgrade came in.
	calls []string
	// notServingFor is how many Serving checks a ref fails before it serves,
	// -1 for never; moves is every upgrade and every first serving answer, in
	// order, as "apply <ref>" and "serves <ref>".
	notServingFor map[string]int
	moves         []string

	// The custom domains side: whether the install has an issuer, the
	// Ingresses the last sync left, the states a test sets and the errors it
	// wants back.
	noIssuer     bool
	domains      map[string]string
	domainStates map[string]engine.DomainState
	statesError  error
	// sites is the sites whose Ingress the last sync left, and
	// sitesPending the ones whose certificate is not ready yet.
	sites        []engine.Site
	sitesPending map[string]bool
	syncError    error
	syncs        int

	// The removal side: whether the install backs up, every final copy asked
	// for and the error a test wants back from it.
	backupsOn  bool
	closes     []closeCall
	closeError error
	// steps is every fence, lift, copy and delete, in order, as "fence <ref>"
	// and so on; fenceError and liftError are what those answer.
	steps      []string
	fenceError error
	liftError  error
}

type closeCall struct {
	ref        string
	generation int
}

func (f *fakeEngine) BackupsOn() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.backupsOn
}

// CloseArchive records the copy asked for and answers the test's error, or an
// archive named as the engine would.
func (f *fakeEngine) CloseArchive(_ context.Context, ref string, generation int) (engine.ClosedArchive, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closes = append(f.closes, closeCall{ref: ref, generation: generation})
	f.steps = append(f.steps, "close "+ref)
	if f.closeError != nil {
		return engine.ClosedArchive{}, f.closeError
	}
	return engine.ClosedArchive{
		Path: backup.ArchivePath("test", ref, generation), Segment: "000000010000000000000003", BaseBackup: "base_000000010000000000000002",
	}, nil
}

func (f *fakeEngine) FenceBackend(_ context.Context, ref string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.steps = append(f.steps, "fence "+ref)
	return f.fenceError
}

func (f *fakeEngine) LiftFence(_ context.Context, ref string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.steps = append(f.steps, "lift "+ref)
	return f.liftError
}

// removalSteps is every fence, lift, copy and delete so far, in order.
func (f *fakeEngine) removalSteps() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.steps...)
}

func (f *fakeEngine) setFenceErrors(fence, lift error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fenceError, f.liftError = fence, lift
}

func (f *fakeEngine) closeCalls() []closeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]closeCall(nil), f.closes...)
}

func (f *fakeEngine) setCloseError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closeError = err
}

func newFakeEngine() *fakeEngine {
	kid, ecPublic := testPublicJWK()
	return &fakeEngine{
		appsState:     &fakeApps{running: map[string]engine.App{}, states: map[int]engine.AppState{}},
		statuses:      map[string]engine.Status{},
		notServingFor: map[string]int{},
		createErrors:  map[string]error{},
		statusErrors:  map[string]error{},
		deleteErrors:  map[string]error{},
		missingStacks: map[string]bool{},
		createBlock:   map[string]chan struct{}{},
		secrets:       map[string]engine.Secret{},
		domains:       map[string]string{},
		domainStates:  map[string]engine.DomainState{},
		sitesPending:  map[string]bool{},
		queryRows:     map[string]fakeRow{},
		loginRole: engine.LoginRole{
			Role:     "cli_login_test",
			Password: "login-role-password",
			TTL:      loginRoleTTL,
		},
		types:        "export type Database = { public: { Tables: {} } }\n",
		envoyAuth:    engine.EnvoyAuth{Username: "supabase", Password: "envoy-password-test"},
		publicDomain: testProjectDomain,
		generation:   "sibilla.local/sibilla-api:test@sha256:0000",
		keys: engine.Keys{
			PublishableKey: "sb_publishable_test",
			SecretKey:      "sb_secret_test",
			AnonKey:        "anon-jwt-test",
			ServiceKey:     "service-jwt-test",
			JWTSecret:      "jwt-secret-test",
			DBPassword:     "db-password-test",
			CreatedAt:      metav1.Now(),
			SigningKeys: []engine.SigningKey{
				{KeyID: kid, Algorithm: "ES256", PublicJWK: json.RawMessage(ecPublic)},
				{KeyID: "legacy", Algorithm: "HS256"},
			},
		},
	}
}

func (f *fakeEngine) Create(ctx context.Context, ref string, params engine.CreateParams) error {
	f.mu.Lock()
	f.created = append(f.created, ref)
	f.syncTokens = append(f.syncTokens, params.SyncToken)
	f.createParams = append(f.createParams, createCall{ref: ref, params: params})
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

func (f *fakeEngine) Serving(ctx context.Context, ref string) (bool, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch left := f.notServingFor[ref]; {
	case left < 0:
		return false, "postgres-0 is not ready", nil
	case left > 0:
		f.notServingFor[ref] = left - 1
		return false, "postgres-0 is not ready", nil
	}
	if len(f.moves) == 0 || f.moves[len(f.moves)-1] != "serves "+ref {
		f.moves = append(f.moves, "serves "+ref)
	}
	return true, "serving", nil
}

func (f *fakeEngine) setNotServingFor(ref string, checks int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notServingFor[ref] = checks
}

func (f *fakeEngine) moveLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.moves...)
}

func (f *fakeEngine) Keys(ctx context.Context, ref string) (engine.Keys, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.keysError != nil {
		return engine.Keys{}, f.keysError
	}
	return f.keys, nil
}

// setKeysError makes every key read fail, for the routes that answer 503 on
// a cluster that does not answer.
func (f *fakeEngine) setKeysError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keysError = err
}

func (f *fakeEngine) Delete(ctx context.Context, ref string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, ref)
	f.steps = append(f.steps, "delete "+ref)
	return f.deleteErrors[ref]
}

func (f *fakeEngine) StackPresent(ctx context.Context, ref string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.missingStacks[ref], nil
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

// createCall is one Create call: the ref and what it was given.
type createCall struct {
	ref    string
	params engine.CreateParams
}

// createParamsFor is what Create was given for one ref, in order.
func (f *fakeEngine) createParamsFor(ref string) []createCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []createCall
	for _, call := range f.createParams {
		if call.ref == ref {
			out = append(out, call)
		}
	}
	return out
}

// errEngineUnavailable is the engine failing for a reason the reconciler can
// only log.
var errEngineUnavailable = errors.New("the cluster is not reachable")

func (f *fakeEngine) CreateLoginRole(ctx context.Context, ref string, ttl time.Duration) (engine.LoginRole, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loginRoleTTL = ttl
	f.loginRoleCalls++
	if f.loginRoleError != nil {
		return engine.LoginRole{}, f.loginRoleError
	}
	role := f.loginRole
	role.TTL = ttl
	return role, nil
}

func (f *fakeEngine) Secrets(ctx context.Context, ref string) ([]engine.Secret, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.secretsError != nil {
		return nil, f.secretsError
	}
	out := make([]engine.Secret, 0, len(f.secrets))
	for _, secret := range f.secrets {
		out = append(out, secret)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (f *fakeEngine) SetSecrets(ctx context.Context, ref string, values map[string]string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.secretsError != nil {
		return f.secretsError
	}
	f.secretsSet = append(f.secretsSet, values)
	for name, value := range values {
		f.secrets[name] = engine.Secret{Name: name, Value: value, UpdatedAt: time.Now().UTC()}
	}
	return nil
}

func (f *fakeEngine) DeleteSecrets(ctx context.Context, ref string, names []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.secretsError != nil {
		return f.secretsError
	}
	f.secretsDeleted = append(f.secretsDeleted, names)
	for _, name := range names {
		delete(f.secrets, name)
	}
	return nil
}

func (f *fakeEngine) TypeScriptTypes(ctx context.Context, ref string, includedSchemas []string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.typesSchemas = append(f.typesSchemas, includedSchemas)
	if f.typesError != nil {
		return "", f.typesError
	}
	return f.types, nil
}

// setSecretsError makes every secrets call fail.
func (f *fakeEngine) setSecretsError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.secretsError = err
}

// setLoginRoleError makes the login role mint fail.
func (f *fakeEngine) setLoginRoleError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loginRoleError = err
}

// EnvoyAuth answers the credential the proxy adds. The password is a value a
// test can look for in what reaches the browser.
func (f *fakeEngine) EnvoyAuth(ctx context.Context, ref string) (engine.EnvoyAuth, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.envoyAuthError != nil {
		return engine.EnvoyAuth{}, f.envoyAuthError
	}
	return f.envoyAuth, nil
}

// EnvoyURL is where the fake Studio upstream answers; a test points it at its
// own httptest server.
func (f *fakeEngine) EnvoyURL(ref string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.envoyURL
}

// setEnvoyURL points the proxy at a test server.
func (f *fakeEngine) setEnvoyURL(url string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.envoyURL = url
}

// setTypesError makes the types call fail.
func (f *fakeEngine) setTypesError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.typesError = err
}

// The SQL side: one fake database per fake engine, so the SQL routes can be
// tested through the HTTP layer against something that really answers.

type fakeRow struct {
	columns []string
	values  [][]any
}

// Query answers with the rows a test set, or the error it asked for. The
// fake interprets no SQL: the tests use it for the routes' behaviour, not for
// the database's.
func (f *fakeEngine) Query(ctx context.Context, ref string, query string, parameters []any, readOnly bool) (engine.QueryResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queryCalls = append(f.queryCalls, query)
	f.queryReadOnly = append(f.queryReadOnly, readOnly)
	if f.queryError != nil {
		return engine.QueryResult{}, f.queryError
	}
	if row, ok := f.queryRows[ref]; ok {
		return engine.QueryResult{Columns: row.columns, Rows: row.values}, nil
	}
	return engine.QueryResult{}, nil
}

// Migrations answers the history a test set.
func (f *fakeEngine) Migrations(ctx context.Context, ref string) ([]engine.Migration, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.migrationsError != nil {
		return nil, f.migrationsError
	}
	return append([]engine.Migration(nil), f.migrations...), nil
}

// ApplyMigration records the call and appends to the history.
func (f *fakeEngine) ApplyMigration(ctx context.Context, ref, name, query string) (engine.Migration, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.applyCalls = append(f.applyCalls, struct{ name, query string }{name, query})
	if f.applyError != nil {
		return engine.Migration{}, f.applyError
	}
	migration := engine.Migration{Version: fmt.Sprintf("%06d", len(f.applyCalls)), Name: name}
	f.migrations = append(f.migrations, migration)
	return migration, nil
}

// SyncToken answers with the sync token the reconciler passed to the previous
// Create, so a second pass finds the token the first one left in the namespace.
func (f *fakeEngine) SyncToken(ctx context.Context, ref string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.created) - 1; i >= 0; i-- {
		if f.created[i] == ref && f.syncTokens[i] != "" {
			return f.syncTokens[i], nil
		}
	}
	return "", fmt.Errorf("engine: read the sync token of %s: not found", ref)
}

func (f *fakeEngine) EnsureSyncToken(ctx context.Context, projectRef, digest string) (string, error) {
	return digest, nil // tests use a real store for this, so the fake here is unreachable
}

// authApplied is one ApplySettings call: the ref and what it was given.
type authApplied struct {
	ref        string
	generation int
	auth       engine.AuthSettings
}

// EnsureSMTP records what a create wrote and how many passes found it already
// there, which is what a rotation test looks at.
func (f *fakeEngine) EnsureSMTP(ctx context.Context, ref string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.smtpEnsured = append(f.smtpEnsured, ref)
	return false, f.smtpEnsureError
}

// WriteFunctionsMainConfigMap records that the main service was written, in the
// order it happened next to the settings' upgrades.
func (f *fakeEngine) WriteFunctionsMainConfigMap(ctx context.Context, ref string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.configMaps = append(f.configMaps, ref)
	f.calls = append(f.calls, "configmap")
	return nil
}

// ApplySettings records the call and fails when the test asked for it.
func (f *fakeEngine) ApplySettings(ctx context.Context, ref string, generation int, auth engine.AuthSettings) error {
	f.mu.Lock()
	f.authApplied = append(f.authApplied, authApplied{ref: ref, generation: generation, auth: auth})
	f.calls = append(f.calls, "settings")
	f.moves = append(f.moves, "apply "+ref)
	f.applying++
	err := f.authApplyError
	onApply := f.onApply
	block := f.applyBlock
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.applying--
		f.mu.Unlock()
	}()
	if block != nil {
		<-block
	}
	// A change landing while the engine is working is what a second PATCH is.
	if onApply != nil {
		onApply()
	}
	return err
}

// setOnApply runs fn during every ApplyAuthSettings call, which is how a test
// puts a change in flight.
func (f *fakeEngine) setOnApply(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.onApply = fn
}

// PublicURL is a project's address as the fake's domain builds it.
func (f *fakeEngine) PublicURL(ref string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return "https://" + ref + "." + f.publicDomain
}

func (f *fakeEngine) BackupStatus(_ context.Context, ref string) (engine.BackupStatus, error) {
	return f.backups, nil
}

func (f *fakeEngine) SiteURL(ref string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return "https://" + ref + ".site." + f.publicDomain
}

// setAuthApplyError makes ApplyAuthSettings fail for every ref.
func (f *fakeEngine) setAuthApplyError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.authApplyError = err
}

// authAppliedFor is what ApplyAuthSettings was given for one ref, in order.
func (f *fakeEngine) authAppliedFor(ref string) []engine.AuthSettings {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []engine.AuthSettings
	for _, call := range f.authApplied {
		if call.ref == ref {
			out = append(out, call.auth)
		}
	}
	return out
}

// platformGeneration is what the fake tells the store it is running. A test
// changes it to say the platform moved.
func (f *fakeEngine) PlatformGeneration() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.generation
}

func (f *fakeEngine) SiteHost(ref string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return ref + ".site." + f.publicDomain
}

func (f *fakeEngine) HostURL(host string) string { return "https://" + host }

func (f *fakeEngine) CustomDomains() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.noIssuer
}

// SyncDomains keeps what the wanted list says, host to ref, the way the engine
// keeps one Ingress per host.
func (f *fakeEngine) SyncDomains(ctx context.Context, wanted func(context.Context) ([]engine.Domain, error)) error {
	want, err := wanted(ctx)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.syncs++
	if f.syncError != nil {
		return f.syncError
	}
	f.domains = map[string]string{}
	for _, d := range want {
		f.domains[d.Host] = d.ProjectRef
	}
	return nil
}

func (f *fakeEngine) DomainStates(ctx context.Context, hosts []string) (map[string]engine.DomainState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.statesError != nil {
		return nil, f.statesError
	}
	states := map[string]engine.DomainState{}
	for _, host := range hosts {
		if state, ok := f.domainStates[host]; ok {
			states[host] = state
			continue
		}
		states[host] = engine.DomainState{State: engine.DomainWaiting, Reason: "waiting for the certificate"}
	}
	return states, nil
}

func (f *fakeEngine) SyncSites(ctx context.Context, wanted func(context.Context) ([]engine.Site, error)) error {
	sites, err := wanted(ctx)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sites = sites
	return nil
}

func (f *fakeEngine) SiteCertificateReady(ctx context.Context, ref string) (bool, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sitesPending[ref] {
		return false, "waiting for the certificate", nil
	}
	return true, "", nil
}

// syncedSites is the refs whose site Ingress the last sync left.
func (f *fakeEngine) syncedSites() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	refs := make([]string, 0, len(f.sites))
	for _, site := range f.sites {
		refs = append(refs, site.Ref)
	}
	return refs
}

// syncedSite is the site Ingress the last sync left for a ref.
func (f *fakeEngine) syncedSite(ref string) (engine.Site, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, site := range f.sites {
		if site.Ref == ref {
			return site, true
		}
	}
	return engine.Site{}, false
}

// setSitePending holds a site's certificate back, or lets it be ready.
func (f *fakeEngine) setSitePending(ref string, pending bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sitesPending[ref] = pending
}

// syncedDomains is what the last sync left in the cluster, host to ref.
func (f *fakeEngine) syncedDomains() map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[string]string, len(f.domains))
	for host, ref := range f.domains {
		out[host] = ref
	}
	return out
}

// Package engine turns a project ref into a running stack: it installs and
// uninstalls the pinned project chart through the Helm Go SDK, and reads
// readiness and keys back from the cluster.
package engine

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"

	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/cli"
	"helm.sh/helm/v4/pkg/kube"
	"helm.sh/helm/v4/pkg/release"
	"helm.sh/helm/v4/pkg/storage/driver"

	"sibilla/deploy"
)

// refLength is the length of a project ref, the shape internal/store and the
// CLI both use.
const refLength = 20

// projectResource is the operator's custom resource for a project.
var projectResource = schema.GroupVersionResource{Group: "core.supabase.io", Version: "v1alpha1", Resource: "projects"}

// Errors a caller tells apart with errors.Is.
var (
	// ErrInvalidRef is a ref that is not 20 lowercase letters. Nothing touches
	// the cluster for one.
	ErrInvalidRef = errors.New("engine: a project ref is exactly 20 lowercase letters")
	// ErrInstallInProgress is a project whose last release revision never
	// finished installing: another Create is running, or one died mid-install.
	ErrInstallInProgress = errors.New("engine: an install is in progress")
	// ErrInstallFailed is a project whose last release revision failed. The
	// caller deletes and recreates it.
	ErrInstallFailed = errors.New("engine: the install failed")
	// ErrNotDeployed is a project whose release is not deployed, so there is
	// nothing to change its settings on.
	ErrNotDeployed = errors.New("engine: the project is not deployed")
	// ErrUpgradeInProgress is a project whose last upgrade or rollback has not
	// finished and may still be running. The caller tries again later.
	ErrUpgradeInProgress = errors.New("engine: an upgrade is in progress")
)

// Config is what the engine needs to know about its surroundings.
type Config struct {
	// Kubeconfig is the path to a kubeconfig file. Empty means in-cluster.
	Kubeconfig string
	// ProjectDomain is the domain a project's host lives under:
	// <ref>.<ProjectDomain>.
	ProjectDomain string
	// PublicURLScheme and PublicURLPort build a project's public URL. A zero
	// port is left out.
	PublicURLScheme string
	PublicURLPort   int
	// IngressClass is the ingress class the project's Ingress is created for.
	IngressClass string
	// TLSIssuer is the cert-manager ClusterIssuer a project's Ingress asks for
	// its certificate. Empty means the ingress's default certificate covers
	// every project (decision 0018).
	TLSIssuer string
	// How a project's auth sends mail. SMTPFrom defaults to admin@<domain>, and
	// with no SMTPUser no credentials are sent. SMTPCAPEM signs a server no
	// public authority does.
	SMTPHost     string
	SMTPPort     int
	SMTPSender   string
	SMTPFrom     string
	SMTPUser     string
	SMTPPassword string
	SMTPCAPEM    string
	// SMTPGeneration is a value the install draws when it writes the
	// credentials, so a project can tell a rotated password from the same one.
	SMTPGeneration string
	// ServiceAccountName and ServiceAccountNamespace are who the engine acts
	// as inside the cluster; each project namespace gets a RoleBinding for
	// this account. Empty skips the RoleBinding, which suits an admin kubeconfig.
	ServiceAccountName      string
	ServiceAccountNamespace string

	// APIImage is the image the functions-sync sidecar runs: the API's own.
	// APIURL is where a project pod reaches the platform API from inside the
	// cluster.
	APIImage string
	APIURL   string
	// InternalURL is the API's internal listener, which only the cluster
	// reaches: a project's auth fetches its mail templates from there.
	InternalURL string

	// BackupImage is the image of the backup sidecar, and BackupSettings the
	// files of the install's backup Secret; none means backups are off.
	BackupImage    string
	BackupSettings map[string][]byte
}

// Engine creates, reads and deletes projects. It is safe for concurrent use.
type Engine struct {
	config     Config
	versions   deploy.Versions
	settings   *cli.EnvSettings
	clientset  kubernetes.Interface
	dynamic    dynamic.Interface
	installTTL time.Duration
	// domainsMu keeps one SyncDomains at a time, sitesMu one SyncSites.
	domainsMu sync.Mutex
	sitesMu   sync.Mutex
}

// New builds an engine from config and the pinned versions. It reads the
// kubeconfig but does not contact the cluster.
func New(config Config) (*Engine, error) {
	if config.ProjectDomain == "" {
		return nil, errors.New("engine: Config.ProjectDomain is empty")
	}
	if config.PublicURLScheme == "" {
		return nil, errors.New("engine: Config.PublicURLScheme is empty")
	}
	if config.IngressClass == "" {
		return nil, errors.New("engine: Config.IngressClass is empty")
	}
	if config.SMTPUser != "" && config.SMTPPassword == "" {
		return nil, errors.New("engine: Config.SMTPUser is set and Config.SMTPPassword is empty")
	}
	if len(config.BackupSettings) > 0 && config.BackupImage == "" {
		return nil, errors.New("engine: Config.BackupSettings is set and Config.BackupImage is empty")
	}
	if config.SMTPPassword != "" && config.SMTPUser == "" {
		return nil, errors.New("engine: Config.SMTPPassword is set and Config.SMTPUser is empty")
	}
	versions, err := deploy.Load()
	if err != nil {
		return nil, err
	}

	settings := cli.New()
	if config.Kubeconfig != "" {
		settings.KubeConfig = config.Kubeconfig
	}
	restConfig, err := settings.RESTClientGetter().ToRESTConfig()
	if err != nil {
		return nil, fmt.Errorf("engine: read the kubeconfig: %w", err)
	}
	clientset, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return nil, fmt.Errorf("engine: build the Kubernetes client: %w", err)
	}
	dynamicClient, err := dynamic.NewForConfig(restConfig)
	if err != nil {
		return nil, fmt.Errorf("engine: build the Kubernetes dynamic client: %w", err)
	}

	return &Engine{
		config:     config,
		versions:   versions,
		settings:   settings,
		clientset:  clientset,
		dynamic:    dynamicClient,
		installTTL: 10 * time.Minute,
	}, nil
}

// SMTPFrom is the sender address mail carries: the one the operator chose, or
// admin@<domain>.
func (e *Engine) SMTPFrom() string {
	if e.config.SMTPFrom != "" {
		return e.config.SMTPFrom
	}
	return "admin@" + e.config.ProjectDomain
}

// Host is the host name a project answers on.
func (e *Engine) Host(ref string) string { return ref + "." + e.config.ProjectDomain }

// StudioHost is where the API serves the project's Studio. The project's
// certificate covers it, so one certificate per project serves both hosts.
func (e *Engine) StudioHost(ref string) string { return ref + ".studio." + e.config.ProjectDomain }

// SiteHost is where a project's site answers: a label of its own next to the
// project's host and its Studio host, so one wildcard Ingress serves them all.
func (e *Engine) SiteHost(ref string) string { return ref + ".site." + e.config.ProjectDomain }

// SiteURL is the address a browser uses for a project's site.
func (e *Engine) SiteURL(ref string) string { return e.HostURL(e.SiteHost(ref)) }

// HostURL is the address of any host the platform serves, on its public scheme
// and port.
func (e *Engine) HostURL(host string) string {
	if e.config.PublicURLPort == 0 {
		return e.config.PublicURLScheme + "://" + host
	}
	return fmt.Sprintf("%s://%s:%d", e.config.PublicURLScheme, host, e.config.PublicURLPort)
}

// IngressTLSSecretName is the Secret cert-manager writes the project's HTTPS
// certificate into when TLSIssuer is set.
func (e *Engine) IngressTLSSecretName(ref string) string { return e.fullname(ref) + "-https" }

// PublicURL is the URL a project's clients use.
func (e *Engine) PublicURL(ref string) string {
	host := e.Host(ref)
	if e.config.PublicURLPort == 0 {
		return e.config.PublicURLScheme + "://" + host
	}
	return fmt.Sprintf("%s://%s:%d", e.config.PublicURLScheme, host, e.config.PublicURLPort)
}

// ValidateRef refuses anything but 20 lowercase letters.
func ValidateRef(ref string) error {
	if len(ref) != refLength {
		return fmt.Errorf("%w: %q is %d characters", ErrInvalidRef, ref, len(ref))
	}
	for _, r := range ref {
		if r < 'a' || r > 'z' {
			return fmt.Errorf("%w: %q has %q", ErrInvalidRef, ref, r)
		}
	}
	return nil
}

// NewRef draws a random ref. The store draws its own; this one is for tests and
// for anything that needs a name before the store has one.
func NewRef() (string, error) {
	buf := make([]byte, refLength)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("engine: draw a ref: %w", err)
	}
	ref := make([]byte, refLength)
	for i, b := range buf {
		// 26 does not divide 256, so the modulo is slightly biased. A ref is a
		// name, not a secret.
		ref[i] = 'a' + b%26
	}
	return string(ref), nil
}

// Create installs the project's chart in a namespace named after the ref.
// A project whose release is deployed is left as it is. A release that never
// finished installing is ErrInstallInProgress, one that failed is
// ErrInstallFailed: an install that died must not pass for a created project.
// CreateParams is what Create takes besides the ref. SyncToken is the
// plaintext sidecar token: the API draws it once per project, remembers only
// its hash, and hands it to every Create so the Secret in the project's
// namespace always carries the token the hash belongs to.
type CreateParams struct {
	SyncToken string
	// Auth is the project's auth URL settings.
	Auth AuthSettings
	// Restored is a project whose volume and keys a restore made: the operator
	// is handed them while the chart installs.
	Restored bool
	// Generation is which of the project's backends this is; 0 is read as the
	// first.
	Generation int
}

func (e *Engine) Create(ctx context.Context, ref string, params CreateParams) error {
	if err := ValidateRef(ref); err != nil {
		return err
	}

	// The namespace and its RoleBinding come first: reading the release history
	// needs the secret access the RoleBinding grants, and a project whose
	// namespace exists without it (an install that died early) needs it too.
	if err := e.ensureNamespace(ctx, ref); err != nil {
		return err
	}
	// The chart mounts the certificate, so it has to be there before the
	// install, and it must be the same one on every later reconcile.
	if err := e.ensureTLSCertificate(ctx, ref); err != nil {
		return err
	}
	if err := e.ensureSyncSecret(ctx, ref, params.SyncToken); err != nil {
		return err
	}
	if _, err := e.EnsureSMTP(ctx, ref); err != nil {
		return err
	}
	if err := e.ensureFunctionsMainConfigMap(ctx, ref); err != nil {
		return err
	}
	if err := e.ensureBackupSecret(ctx, ref); err != nil {
		return err
	}

	last, err := e.lastReleaseStatus(ctx, ref)
	if err != nil {
		return err
	}
	next, err := createDecision(last)
	if err != nil {
		return fmt.Errorf("project %s: %w", ref, err)
	}
	if next == createDone {
		return nil
	}

	values, err := e.values(ref, params.Generation, params.Auth)
	if err != nil {
		return err
	}

	loaded, err := e.loadChart()
	if err != nil {
		return err
	}

	actions, err := e.actionConfig(ref)
	if err != nil {
		return err
	}
	install := action.NewInstall(actions)
	install.ReleaseName = ref
	install.Namespace = ref
	install.WaitStrategy = kube.StatusWatcherStrategy
	install.Timeout = e.installTTL
	install.RollbackOnFailure = true
	install.Description = "sibilla engine create"
	adopted := make(chan error, 1)
	adoptCtx, stopAdopting := context.WithCancel(ctx)
	defer stopAdopting()
	if params.Restored {
		go func() { adopted <- e.adoptRestored(adoptCtx, ref) }()
	} else {
		adopted <- nil
	}
	if _, err := install.RunWithContext(ctx, loaded, values); err != nil {
		return fmt.Errorf("engine: install project %s: %w", ref, err)
	}
	return <-adopted
}

// ApplySettings brings a deployed project to the platform's current settings in
// one Helm upgrade, rolling back an abandoned one first (upgradeDecision). A
// project with no deployed release is ErrNotDeployed. generation is the
// backend's, which the install was rendered with.
func (e *Engine) ApplySettings(ctx context.Context, ref string, generation int, auth AuthSettings) error {
	if err := ValidateRef(ref); err != nil {
		return err
	}

	actions, err := e.actionConfig(ref)
	if err != nil {
		return err
	}
	history, err := actions.Releases.History(ref)
	if err != nil {
		if errors.Is(err, driver.ErrReleaseNotFound) {
			return fmt.Errorf("%w: %s has no release", ErrNotDeployed, ref)
		}
		return fmt.Errorf("engine: read the release history of %s: %w", ref, err)
	}
	rollbackTo, err := upgradeDecision(history, time.Now(), e.installTTL)
	if err != nil {
		return fmt.Errorf("project %s: %w", ref, err)
	}
	if rollbackTo > 0 {
		rollback := action.NewRollback(actions)
		rollback.Version = rollbackTo
		rollback.WaitStrategy = kube.StatusWatcherStrategy
		rollback.Timeout = e.installTTL
		rollback.Description = "sibilla engine recover an abandoned upgrade"
		if err := rollback.Run(ref); err != nil {
			return fmt.Errorf("engine: roll %s back to revision %d: %w", ref, rollbackTo, err)
		}
	}

	// The sidecar reads the backup settings at start, which the upgrade is.
	if err := e.ensureBackupSecret(ctx, ref); err != nil {
		return err
	}
	values, err := e.values(ref, generation, auth)
	if err != nil {
		return err
	}
	loaded, err := e.loadChart()
	if err != nil {
		return err
	}

	upgrade := action.NewUpgrade(actions)
	upgrade.Namespace = ref
	upgrade.WaitStrategy = kube.StatusWatcherStrategy
	upgrade.Timeout = e.installTTL
	upgrade.RollbackOnFailure = true
	upgrade.Description = "sibilla engine settings"
	if _, err := upgrade.RunWithContext(ctx, ref, loaded, values); err != nil {
		return fmt.Errorf("engine: apply the auth settings of %s: %w", ref, err)
	}
	return nil
}

// Delete uninstalls the project and removes its namespace, and returns once
// the namespace is gone or ctx ends. A project that does not exist is not an
// error.
func (e *Engine) Delete(ctx context.Context, ref string) error {
	if err := ValidateRef(ref); err != nil {
		return err
	}

	actions, err := e.actionConfig(ref)
	if err != nil {
		return err
	}
	uninstall := action.NewUninstall(actions)
	uninstall.IgnoreNotFound = true
	uninstall.WaitStrategy = kube.StatusWatcherStrategy
	uninstall.Timeout = e.installTTL
	uninstall.Description = "sibilla engine delete"
	if _, err := uninstall.Run(ref); err != nil && !errors.Is(err, driver.ErrReleaseNotFound) {
		return fmt.Errorf("engine: uninstall project %s: %w", ref, err)
	}

	if err := e.clientset.CoreV1().Namespaces().Delete(ctx, ref, metav1.DeleteOptions{}); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("engine: delete namespace %s: %w", ref, err)
	}
	return e.waitNamespaceGone(ctx, ref)
}

// The Helm release statuses Create and ApplyAuthSettings act on.
const (
	statusDeployed        = "deployed"
	statusPendingInstall  = "pending-install"
	statusSuperseded      = "superseded"
	statusPendingUpgrade  = "pending-upgrade"
	statusPendingRollback = "pending-rollback"
	statusFailed          = "failed"
)

// lastReleaseStatus is the status of the project's last release revision, or
// an empty string when the project has no release at all.
func (e *Engine) lastReleaseStatus(ctx context.Context, ref string) (string, error) {
	actions, err := e.actionConfig(ref)
	if err != nil {
		return "", err
	}
	history, err := actions.Releases.History(ref)
	if err != nil {
		if errors.Is(err, driver.ErrReleaseNotFound) {
			return "", nil
		}
		return "", fmt.Errorf("engine: read the release history of %s: %w", ref, err)
	}
	return lastStatus(history), nil
}

// upgradeDecision says which revision to roll back to before upgrading (0 for
// none). A live upgrade gives up after ttl, so one pending for longer is dead.
func upgradeDecision(history []release.Releaser, now time.Time, ttl time.Duration) (int, error) {
	newest, newestStatus, startedAt := 0, "", time.Time{}
	lastGood := 0
	for _, entry := range history {
		accessor, err := release.NewAccessor(entry)
		if err != nil {
			continue
		}
		version, status := accessor.Version(), accessor.Status()
		if version >= newest {
			newest, newestStatus, startedAt = version, status, accessor.DeployedAt()
		}
		if (status == statusDeployed || status == statusSuperseded) && version > lastGood {
			lastGood = version
		}
	}

	switch newestStatus {
	case statusDeployed:
		return 0, nil
	case statusPendingUpgrade, statusPendingRollback, statusFailed:
		if newestStatus != statusFailed && now.Sub(startedAt) < ttl {
			return 0, fmt.Errorf("%w: the release is %s since %s", ErrUpgradeInProgress, newestStatus, startedAt.UTC().Format(time.RFC3339))
		}
		if lastGood == 0 || lastGood == newest {
			return 0, fmt.Errorf("%w: the release is %s with no earlier revision to go back to", ErrNotDeployed, newestStatus)
		}
		return lastGood, nil
	case "":
		return 0, fmt.Errorf("%w: there is no release", ErrNotDeployed)
	default:
		return 0, fmt.Errorf("%w: the release is %s", ErrNotDeployed, newestStatus)
	}
}

// createAction is what Create does about a project that has, or has not, a
// release.
type createAction int

const (
	// createInstall is a project to install: no release, or none that counts.
	createInstall createAction = iota
	// createDone is a project already installed.
	createDone
)

// createDecision reads a release status and says whether Create installs or
// stops. It is separate from the cluster so the rule is testable on a status
// alone.
func createDecision(status string) (createAction, error) {
	switch status {
	case "":
		return createInstall, nil
	case statusDeployed:
		return createDone, nil
	case statusPendingInstall:
		return createInstall, ErrInstallInProgress
	default:
		return createInstall, fmt.Errorf("%w: the release is %s", ErrInstallFailed, status)
	}
}

// lastStatus is the status of the newest revision, and an empty string when
// there is none.
func lastStatus(history []release.Releaser) string {
	newest := ""
	highest := 0
	for _, entry := range history {
		accessor, err := release.NewAccessor(entry)
		if err != nil {
			continue
		}
		if accessor.Version() >= highest {
			highest = accessor.Version()
			newest = accessor.Status()
		}
	}
	return newest
}

// ProjectNamespaceLabel marks a namespace as one the engine created for a
// project. The admission policy on the cluster lets the engine's account
// manage RoleBindings and delete only namespaces carrying it.
const ProjectNamespaceLabel = "sibilla.dev/project"

// ensureNamespace makes sure a project's namespace exists, labeled as
// engine-created, and that the engine's account holds the sibilla-project role
// in it. Both steps tolerate what is already there.
func (e *Engine) ensureNamespace(ctx context.Context, ref string) error {
	if _, err := e.clientset.CoreV1().Namespaces().Create(ctx, ProjectNamespace(ref), metav1.CreateOptions{}); err != nil {
		if !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("engine: create namespace %s: %w", ref, err)
		}
	}
	if e.config.ServiceAccountName == "" || e.config.ServiceAccountNamespace == "" {
		return nil
	}
	binding := ProjectRoleBinding(e.config, ref)
	if _, err := e.clientset.RbacV1().RoleBindings(ref).Create(ctx, binding, metav1.CreateOptions{}); err != nil {
		if !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("engine: create the RoleBinding in %s: %w", ref, err)
		}
	}
	return nil
}

// ProjectNamespace is the namespace a project's stack runs in, labeled as
// engine-created.
func ProjectNamespace(ref string) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name:   ref,
		Labels: map[string]string{ProjectNamespaceLabel: "true"},
	}}
}

// ProjectRoleBinding is the role binding that grants the engine's account the
// sibilla-project role in one project's namespace.
func ProjectRoleBinding(config Config, ref string) *rbacv1.RoleBinding {
	return &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ref + "-engine",
			Namespace: ref,
		},
		RoleRef: rbacv1.RoleRef{
			APIGroup: "rbac.authorization.k8s.io",
			Kind:     "ClusterRole",
			Name:     "sibilla-project",
		},
		Subjects: []rbacv1.Subject{
			{
				Kind:      rbacv1.ServiceAccountKind,
				Name:      config.ServiceAccountName,
				Namespace: config.ServiceAccountNamespace,
			},
		},
	}
}

// StackPresent says whether a project's namespace exists, which is where all of
// its stack lives.
func (e *Engine) StackPresent(ctx context.Context, ref string) (bool, error) {
	if err := ValidateRef(ref); err != nil {
		return false, err
	}
	_, err := e.clientset.CoreV1().Namespaces().Get(ctx, ref, metav1.GetOptions{})
	switch {
	case err == nil:
		return true, nil
	case apierrors.IsNotFound(err):
		return false, nil
	default:
		return false, fmt.Errorf("engine: read namespace %s: %w", ref, err)
	}
}

func (e *Engine) waitNamespaceGone(ctx context.Context, ref string) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		_, err := e.clientset.CoreV1().Namespaces().Get(ctx, ref, metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
			return nil
		case err != nil && ctx.Err() != nil:
			return fmt.Errorf("engine: wait for namespace %s to go: %w", ref, ctx.Err())
		case err != nil:
			return fmt.Errorf("engine: wait for namespace %s to go: %w", ref, err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("engine: namespace %s is still there: %w", ref, ctx.Err())
		case <-ticker.C:
		}
	}
}

// actionConfig is a Helm action configuration scoped to the project's
// namespace, which is the ref. The namespace has to be on the settings: the
// actions take it from there, not from Install.Namespace.
func (e *Engine) actionConfig(ref string) (*action.Configuration, error) {
	settings := cli.New()
	settings.KubeConfig = e.settings.KubeConfig
	settings.SetNamespace(ref)

	actions := action.NewConfiguration()
	if err := actions.Init(settings.RESTClientGetter(), ref, "secret"); err != nil {
		return nil, fmt.Errorf("engine: set up the Helm client for %s: %w", ref, err)
	}
	return actions, nil
}

// fullname is the release fullname: the chart joins the release name and its
// own name with a hyphen, and the release name is the ref.
func (e *Engine) fullname(ref string) string { return ref + "-" + e.versions.ProjectChart }

// keySecretName is the secret the operator writes a project's keys to.
func (e *Engine) keySecretName(ref string) string { return e.fullname(ref) + "-jwt" }

// authSecretName is the secret the operator writes the database password to.
func (e *Engine) authSecretName(ref string) string { return e.fullname(ref) + "-postgres-auth" }

// envoyAuthSecretName is the secret the operator writes the Envoy basic auth
// credential to.
func (e *Engine) envoyAuthSecretName(ref string) string { return e.fullname(ref) + "-envoy-auth" }

// projectName is the name of the operator's Project resource, which is the
// fullname too.
func (e *Engine) projectName(ref string) string { return e.fullname(ref) }

// secretString trims the whitespace a secret may carry.
func secretString(value []byte) string { return strings.TrimSpace(string(value)) }

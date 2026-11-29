package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"

	"sibilla/internal/backup"
)

// The fence stays out of the WAL and the data directory, so a restore of the
// final copy never starts fenced (docs/spec/projects.md, "Remove a backend").

const (
	// FencePolicyName is the NetworkPolicy that cuts a fenced stack off.
	FencePolicyName = "sibilla-fence"
	fenceCheckPod   = "sibilla-fence-check"
	// apiPodLabel is the label of the API's pods in deploy/platform.yaml: the
	// only pods a fenced database still takes connections from.
	apiPodLabel = "sibilla-api"

	// During a removal the site's Ingress names the API host too, ranked by its
	// rule's length; the stack's Ingress goes below or above it.
	ingressPriority = "traefik.ingress.kubernetes.io/router.priority"
	fencedPriority  = "1"
	liftedPriority  = "10000"
)

// fencePath is where the fence's settings live: /etc/postgresql-custom is on
// the database's volume but outside its data directory, and the stock
// postgresql.conf reads every file of its conf.d, in name order.
const fencePath = "/etc/postgresql-custom/" + backup.FenceFile

// fenceSettings stop pg_cron from starting jobs and make every transaction
// that does not ask otherwise read-only, which covers what runs inside the
// database. liftedSettings is what the file holds once the fence is lifted.
var (
	fenceSettings  = []string{"cron.launch_active_jobs = off", "default_transaction_read_only = on"}
	liftedSettings = []string{"# no fence: the backend serves"}
)

// The waits of a fence: the settings reaching this session after a reload,
// the connections that come back after being ended, the check's pod.
var (
	fenceReloadTimeout = 15 * time.Second
	fenceReloadPoll    = 200 * time.Millisecond
	fenceSettle        = time.Second
	fenceRounds        = 5
	fenceCheckTime     = 3 * time.Minute
)

// FenceBackend stops every way of writing to a project's database but the
// platform's own. Each step can be repeated; LiftFence undoes them all.
func (e *Engine) FenceBackend(ctx context.Context, ref string) error {
	if err := ValidateRef(ref); err != nil {
		return err
	}
	if e.config.ServiceAccountNamespace == "" {
		return errors.New("engine: fencing a backend needs the namespace the platform runs in")
	}
	if err := e.setIngressPriority(ctx, ref, fencedPriority); err != nil {
		return err
	}
	if err := e.applyFencePolicy(ctx, ref); err != nil {
		return err
	}
	if err := e.checkFenceHolds(ctx, ref); err != nil {
		return err
	}
	conn, err := e.adminConn(ctx, ref)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	if err := fenceDatabase(ctx, conn); err != nil {
		return fmt.Errorf("engine: fence the database of %s: %w", ref, err)
	}
	return nil
}

// LiftFence lets a fenced backend serve again: the database first, while
// nothing else reaches it yet, then the network, then the API host. Every
// step is tried, and the error names the ones that failed.
func (e *Engine) LiftFence(ctx context.Context, ref string) error {
	if err := ValidateRef(ref); err != nil {
		return err
	}
	var failed []error
	conn, err := e.adminConn(ctx, ref)
	if err == nil {
		err = liftDatabase(ctx, conn)
		_ = conn.Close(context.WithoutCancel(ctx))
	}
	if err != nil {
		failed = append(failed, fmt.Errorf("engine: lift the fence of the database of %s: %w", ref, err))
	}
	err = e.clientset.NetworkingV1().NetworkPolicies(ref).Delete(ctx, FencePolicyName, metav1.DeleteOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		failed = append(failed, fmt.Errorf("engine: remove the fence policy of %s: %w", ref, err))
	}
	if err := e.setIngressPriority(ctx, ref, liftedPriority); err != nil {
		failed = append(failed, err)
	}
	return errors.Join(failed...)
}

// setIngressPriority sets the Traefik priority of the stack's Ingress that
// names the project's API host. A stack with no such Ingress has nothing that
// serves the host.
func (e *Engine) setIngressPriority(ctx context.Context, ref, priority string) error {
	ingresses := e.clientset.NetworkingV1().Ingresses(ref)
	list, err := ingresses.List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("engine: list the Ingresses of %s: %w", ref, err)
	}
	patch := fmt.Appendf(nil, `{"metadata":{"annotations":{%q:%q}}}`, ingressPriority, priority)
	for i := range list.Items {
		if !namesHost(&list.Items[i], e.Host(ref)) {
			continue
		}
		if _, err := ingresses.Patch(ctx, list.Items[i].Name, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
			return fmt.Errorf("engine: set the priority of the Ingress of %s: %w", ref, err)
		}
	}
	return nil
}

// fencePolicy selects every pod of the project and lets in only the API's
// pods, on Postgres and on the backup sidecar's status: no client, no router,
// no Traefik, and none of the stack's own services.
func (e *Engine) fencePolicy(ref string) *networkingv1.NetworkPolicy {
	tcp := corev1.ProtocolTCP
	postgres, status := intstr.FromInt32(5432), intstr.FromInt32(backup.StatusPort)
	return &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: FencePolicyName, Namespace: ref},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
			Ingress: []networkingv1.NetworkPolicyIngressRule{{
				From: []networkingv1.NetworkPolicyPeer{{
					NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{
						"kubernetes.io/metadata.name": e.config.ServiceAccountNamespace,
					}},
					PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": apiPodLabel}},
				}},
				Ports: []networkingv1.NetworkPolicyPort{
					{Protocol: &tcp, Port: &postgres},
					{Protocol: &tcp, Port: &status},
				},
			}},
		},
	}
}

func (e *Engine) applyFencePolicy(ctx context.Context, ref string) error {
	policies := e.clientset.NetworkingV1().NetworkPolicies(ref)
	want := e.fencePolicy(ref)
	current, err := policies.Get(ctx, FencePolicyName, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		_, err = policies.Create(ctx, want, metav1.CreateOptions{})
	case err == nil:
		current.Spec = want.Spec
		_, err = policies.Update(ctx, current, metav1.UpdateOptions{})
	}
	if err != nil {
		return fmt.Errorf("engine: write the fence policy of %s: %w", ref, err)
	}
	return nil
}

// fenceCheckScript is what the check's pod runs: Postgres must stop
// answering a pod of its own namespace, which the policy does not let in. A
// cluster that does not enforce NetworkPolicy fails here.
const fenceCheckScript = `i=0
while [ "$i" -lt 30 ]; do
	pg_isready -q -h "$1" -p 5432 -t 2
	if [ "$?" -eq 2 ]; then echo "the database no longer answers"; exit 0; fi
	i=$((i+1))
	sleep 2
done
echo "the database still answers a pod the fence does not let in"
exit 1`

// checkFenceHolds proves the policy is enforced before the connections are
// ended, so none can come back. It dials the pod's address: a name that does
// not resolve would look like a refusal.
func (e *Engine) checkFenceHolds(ctx context.Context, ref string) error {
	database, err := e.clientset.CoreV1().Pods(ref).Get(ctx, e.fullname(ref)+"-postgres-0", metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("engine: read the database pod of %s: %w", ref, err)
	}
	if database.Status.PodIP == "" {
		return fmt.Errorf("engine: the database pod of %s has no address", ref)
	}
	pod := e.restorePod(ref, fenceCheckPod)
	pod.Spec.Volumes = nil
	pod.Spec.SecurityContext = nil
	pod.Spec.Containers = []corev1.Container{{
		Name:    "check",
		Image:   "supabase/postgres:" + e.versions.ProjectPostgresVersion,
		Command: []string{"sh", "-c", fenceCheckScript, "fence-check", database.Status.PodIP},
	}}
	if _, err := e.runPod(ctx, pod, fenceCheckTime); err != nil {
		return fmt.Errorf("engine: the fence of %s does not hold: %w", ref, err)
	}
	return nil
}

// adminConn connects to a project's database as supabase_admin.
func (e *Engine) adminConn(ctx context.Context, ref string) (*pgx.Conn, error) {
	password, err := e.databasePassword(ctx, ref)
	if err != nil {
		return nil, err
	}
	connectCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	conn, err := pgx.Connect(connectCtx, e.databaseURL(ref, password))
	if err != nil {
		return nil, fmt.Errorf("engine: connect to the database of %s: %w", ref, describeSecretError(err))
	}
	return conn, nil
}

// fenceSQL is what the fence and its lift need of a connection.
type fenceSQL interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// fenceDatabase writes the settings, waits until they hold, and ends every
// other connection until none from outside the pod comes back.
func fenceDatabase(ctx context.Context, db fenceSQL) error {
	if err := writeSettings(ctx, db, fenceSettings); err != nil {
		return err
	}
	if err := waitSettings(ctx, db, "off", "on"); err != nil {
		return err
	}
	for round := 1; ; round++ {
		if _, err := db.Exec(ctx, terminateOthers); err != nil {
			return fmt.Errorf("end the open connections: %w", err)
		}
		if err := sleepCtx(ctx, fenceSettle); err != nil {
			return err
		}
		var outside int
		if err := db.QueryRow(ctx, countOutside).Scan(&outside); err != nil {
			return fmt.Errorf("count the open connections: %w", err)
		}
		if outside == 0 {
			return nil
		}
		if round == fenceRounds {
			return fmt.Errorf("%d connections from outside the database's pod are still open after %d tries", outside, fenceRounds)
		}
	}
}

// liftDatabase puts the settings back to the image's and waits until they hold.
func liftDatabase(ctx context.Context, db fenceSQL) error {
	if err := writeSettings(ctx, db, liftedSettings); err != nil {
		return err
	}
	return waitSettings(ctx, db, "on", "off")
}

// countOutside leaves out connections from inside the pod (the backup sidecar,
// a pg_cron job): the policy cannot stop them, the settings make them harmless.
const (
	terminateOthers = `select count(pg_terminate_backend(pid)) from pg_stat_activity
		where pid <> pg_backend_pid() and backend_type in ('client backend', 'walsender')`
	countOutside = `select count(*) from pg_stat_activity
		where pid <> pg_backend_pid() and backend_type in ('client backend', 'walsender')
		and client_addr is not null and not (client_addr <<= '127.0.0.0/8' or client_addr = '::1')`
)

// writeSettings replaces the fence's file with lines, refuses a file Postgres
// cannot read, and asks Postgres to reload its configuration.
func writeSettings(ctx context.Context, db fenceSQL, lines []string) error {
	rows := make([]string, len(lines))
	for i, line := range lines {
		rows[i] = "(" + quoteLiteral(line) + ")"
	}
	if _, err := db.Exec(ctx, "copy (values "+strings.Join(rows, ", ")+") to "+quoteLiteral(fencePath)); err != nil {
		return fmt.Errorf("write %s: %w", fencePath, err)
	}
	var problems *string
	if err := db.QueryRow(ctx,
		"select string_agg(error, '; ') from pg_file_settings where sourcefile = $1 and error is not null",
		fencePath).Scan(&problems); err != nil {
		return fmt.Errorf("read back %s: %w", fencePath, err)
	}
	if problems != nil {
		return fmt.Errorf("postgres cannot read %s: %s", fencePath, *problems)
	}
	if _, err := db.Exec(ctx, "select pg_reload_conf()"); err != nil {
		return fmt.Errorf("reload the configuration: %w", err)
	}
	return nil
}

// waitSettings waits until this session sees pg_cron's launch and the default
// read-only as given: a backend takes a reload between two statements.
func waitSettings(ctx context.Context, db fenceSQL, launch, readOnly string) error {
	deadline := time.Now().Add(fenceReloadTimeout)
	for {
		var gotLaunch, gotReadOnly *string
		if err := db.QueryRow(ctx,
			"select current_setting('cron.launch_active_jobs', true), current_setting('default_transaction_read_only')").
			Scan(&gotLaunch, &gotReadOnly); err != nil {
			return fmt.Errorf("read the settings: %w", err)
		}
		if gotLaunch != nil && *gotLaunch == launch && gotReadOnly != nil && *gotReadOnly == readOnly {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("after %s cron.launch_active_jobs is %s and default_transaction_read_only is %s, want %s and %s",
				fenceReloadTimeout, orNone(gotLaunch), orNone(gotReadOnly), launch, readOnly)
		}
		if err := sleepCtx(ctx, fenceReloadPoll); err != nil {
			return err
		}
	}
}

func orNone(value *string) string {
	if value == nil {
		return "not set"
	}
	return *value
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

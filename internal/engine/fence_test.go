package engine

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"
	"sigs.k8s.io/yaml"

	"sibilla/internal/backup"
)

const fenceRef = "abcdefghijklmnopqrst"

// fakeFenceSQL is a connection that records every statement and answers the
// reads from what the test set: the settings as the session sees them after
// each reload, and the outside connections left after each round.
type fakeFenceSQL struct {
	statements   []string
	fileErrors   *string
	launch       string
	readOnly     string
	pendingReads int // reads that still see the settings of before the reload
	afterReload  [2]string
	outside      []int
}

func (f *fakeFenceSQL) Exec(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
	f.statements = append(f.statements, sql)
	if sql == "select pg_reload_conf()" {
		f.pendingReads = 2
		if strings.Contains(f.lastCopy(), "launch_active_jobs = off") {
			f.afterReload = [2]string{"off", "on"}
		} else {
			f.afterReload = [2]string{"on", "off"}
		}
	}
	return pgconn.CommandTag{}, nil
}

func (f *fakeFenceSQL) lastCopy() string {
	for i := len(f.statements) - 1; i >= 0; i-- {
		if strings.HasPrefix(f.statements[i], "copy ") {
			return f.statements[i]
		}
	}
	return ""
}

func (f *fakeFenceSQL) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	f.statements = append(f.statements, sql)
	switch {
	case strings.Contains(sql, "pg_file_settings"):
		return fakeRow{values: []any{f.fileErrors}}
	case strings.Contains(sql, "current_setting"):
		if f.pendingReads > 0 {
			f.pendingReads--
		} else {
			f.launch, f.readOnly = f.afterReload[0], f.afterReload[1]
		}
		return fakeRow{values: []any{&f.launch, &f.readOnly}}
	case sql == countOutside:
		next := 0
		if len(f.outside) > 0 {
			next, f.outside = f.outside[0], f.outside[1:]
		}
		return fakeRow{values: []any{next}}
	}
	return fakeRow{err: errors.New("unexpected query: " + sql)}
}

type fakeRow struct {
	values []any
	err    error
}

func (r fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	for i, value := range r.values {
		switch target := dest[i].(type) {
		case **string:
			switch v := value.(type) {
			case *string:
				*target = v
			}
		case *int:
			*target = value.(int)
		}
	}
	return nil
}

func quickFence(t *testing.T) {
	t.Helper()
	settle, poll := fenceSettle, fenceReloadPoll
	fenceSettle, fenceReloadPoll = time.Millisecond, time.Millisecond
	t.Cleanup(func() { fenceSettle, fenceReloadPoll = settle, poll })
}

// Nothing the fence runs reaches the WAL: it writes a file outside the data
// directory, reloads, reads and signals. No statement changes a row, a role,
// a database or the system's settings.
func TestTheDatabaseFenceWritesNothingTheCopyHolds(t *testing.T) {
	quickFence(t)
	db := &fakeFenceSQL{launch: "on", readOnly: "off"}
	if err := fenceDatabase(context.Background(), db); err != nil {
		t.Fatalf("fence: %v", err)
	}
	if err := liftDatabase(context.Background(), db); err != nil {
		t.Fatalf("lift: %v", err)
	}
	for _, statement := range db.statements {
		lower := strings.ToLower(statement)
		for _, word := range []string{"alter ", "insert ", "update ", "delete ", "create ", "drop ", "truncate ", " set ", "from stdin", "cron.unschedule"} {
			if strings.Contains(lower, word) {
				t.Errorf("the fence runs %q, which the WAL would carry", statement)
			}
		}
		if strings.HasPrefix(lower, "copy ") && !strings.HasSuffix(statement, " to '"+fencePath+"'") {
			t.Errorf("the fence copies somewhere else: %q", statement)
		}
	}
	if !strings.HasPrefix(fencePath, "/etc/postgresql-custom/conf.d/") || strings.HasPrefix(fencePath, "/var/lib/postgresql/data") {
		t.Errorf("the fence file %s is not outside the data directory, in the folder postgresql.conf reads", fencePath)
	}
}

// The settings are written, reloaded and waited for before any connection is
// ended, so a pg_cron job cannot start after the last round.
func TestTheDatabaseFenceSettlesItsSettingsThenEndsTheConnections(t *testing.T) {
	quickFence(t)
	db := &fakeFenceSQL{launch: "on", readOnly: "off", outside: []int{2, 0}}
	if err := fenceDatabase(context.Background(), db); err != nil {
		t.Fatalf("fence: %v", err)
	}
	want := "copy (values ('cron.launch_active_jobs = off'), ('default_transaction_read_only = on')) to '" + fencePath + "'"
	if db.statements[0] != want {
		t.Errorf("first statement = %q, want %q", db.statements[0], want)
	}
	var order []string
	for _, statement := range db.statements {
		switch {
		case statement == "select pg_reload_conf()":
			order = append(order, "reload")
		case strings.Contains(statement, "current_setting"):
			if len(order) == 0 || order[len(order)-1] != "settings" {
				order = append(order, "settings")
			}
		case statement == terminateOthers:
			order = append(order, "terminate")
		case statement == countOutside:
			order = append(order, "count")
		}
	}
	if got := strings.Join(order, " "); got != "reload settings terminate count terminate count" {
		t.Errorf("the fence ran %s, want the reload, the settings, then two rounds", got)
	}
}

func TestTheDatabaseFenceGivesUpOnConnectionsThatKeepComingBack(t *testing.T) {
	quickFence(t)
	db := &fakeFenceSQL{launch: "on", readOnly: "off", outside: []int{1, 1, 1, 1, 1, 1}}
	err := fenceDatabase(context.Background(), db)
	if err == nil || !strings.Contains(err.Error(), "still open after 5 tries") {
		t.Errorf("fence = %v, want it to give up", err)
	}
}

func TestTheDatabaseFenceRefusesAFilePostgresCannotRead(t *testing.T) {
	quickFence(t)
	problem := `unrecognized configuration parameter "cron.launch_active_jobs"`
	db := &fakeFenceSQL{launch: "on", readOnly: "off", fileErrors: &problem}
	err := fenceDatabase(context.Background(), db)
	if err == nil || !strings.Contains(err.Error(), problem) {
		t.Errorf("fence = %v, want the file's error", err)
	}
	for _, statement := range db.statements {
		if statement == "select pg_reload_conf()" || statement == terminateOthers {
			t.Errorf("the fence went on after a bad file: %q", statement)
		}
	}
}

func TestTheDatabaseFenceWaitsForItsSettingsAndNotForever(t *testing.T) {
	quickFence(t)
	timeout := fenceReloadTimeout
	fenceReloadTimeout = 20 * time.Millisecond
	t.Cleanup(func() { fenceReloadTimeout = timeout })
	db := &fakeFenceSQL{launch: "on", readOnly: "off"}
	db.pendingReads = 1 << 30
	if err := waitSettings(context.Background(), db, "off", "on"); err == nil ||
		!strings.Contains(err.Error(), "cron.launch_active_jobs is on and default_transaction_read_only is off") {
		t.Errorf("wait = %v, want a timeout naming what the session sees", err)
	}
}

func TestLiftingTheDatabaseFencePutsTheImageSettingsBack(t *testing.T) {
	quickFence(t)
	db := &fakeFenceSQL{launch: "off", readOnly: "on"}
	if err := liftDatabase(context.Background(), db); err != nil {
		t.Fatalf("lift: %v", err)
	}
	if want := "copy (values ('# no fence: the backend serves')) to '" + fencePath + "'"; db.statements[0] != want {
		t.Errorf("lift wrote %q, want %q", db.statements[0], want)
	}
	if db.launch != "on" || db.readOnly != "off" {
		t.Errorf("after the lift the session sees %s and %s", db.launch, db.readOnly)
	}
	for _, statement := range db.statements {
		if statement == terminateOthers {
			t.Error("the lift ended connections")
		}
	}
}

// fenceEngine is an engine on a fake cluster with the project's Ingress and
// its database pod, whose check pods end as checkPhase says.
func fenceEngine(t *testing.T, checkPhase corev1.PodPhase) (*Engine, *[]*corev1.Pod) {
	t.Helper()
	e := domainsEngine(t)
	ctx := context.Background()
	if _, err := e.clientset.NetworkingV1().Ingresses(fenceRef).Create(ctx, &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{Name: e.fullname(fenceRef), Namespace: fenceRef},
		Spec:       networkingv1.IngressSpec{Rules: []networkingv1.IngressRule{{Host: e.Host(fenceRef)}}},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.clientset.CoreV1().Pods(fenceRef).Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: e.fullname(fenceRef) + "-postgres-0", Namespace: fenceRef},
		Status:     corev1.PodStatus{PodIP: "10.42.0.7"},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	var checks []*corev1.Pod
	client := e.clientset.(interface {
		PrependReactor(verb, resource string, reaction k8stesting.ReactionFunc)
	})
	client.PrependReactor("create", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		pod := action.(k8stesting.CreateAction).GetObject().(*corev1.Pod)
		if pod.Name == fenceCheckPod {
			pod.Status.Phase = checkPhase
			checks = append(checks, pod.DeepCopy())
		}
		return false, nil, nil
	})
	return e, &checks
}

func ingressPriorityOf(t *testing.T, e *Engine) string {
	t.Helper()
	ingress, err := e.clientset.NetworkingV1().Ingresses(fenceRef).Get(context.Background(), e.fullname(fenceRef), metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return ingress.Annotations[ingressPriority]
}

// The cluster side of the fence, in order: the API host to the site, the
// policy, the proof that it holds, and only then the database. The fake
// cluster has no database password, so the fence stops there.
func TestFenceBackendCutsTheStackOffBeforeTouchingTheDatabase(t *testing.T) {
	e, checks := fenceEngine(t, corev1.PodSucceeded)
	err := e.FenceBackend(context.Background(), fenceRef)
	if err == nil || !strings.Contains(err.Error(), "read the database password") {
		t.Fatalf("fence = %v, want it to reach the database", err)
	}
	if got := ingressPriorityOf(t, e); got != fencedPriority {
		t.Errorf("the stack's Ingress priority = %q, want %q", got, fencedPriority)
	}
	policy, err := e.clientset.NetworkingV1().NetworkPolicies(fenceRef).Get(context.Background(), FencePolicyName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("the fence policy: %v", err)
	}
	if len(policy.Spec.PodSelector.MatchLabels) != 0 || len(policy.Spec.PodSelector.MatchExpressions) != 0 {
		t.Errorf("the policy selects %v, want every pod", policy.Spec.PodSelector)
	}
	if len(policy.Spec.PolicyTypes) != 1 || policy.Spec.PolicyTypes[0] != networkingv1.PolicyTypeIngress {
		t.Errorf("policy types = %v", policy.Spec.PolicyTypes)
	}
	if len(policy.Spec.Ingress) != 1 || len(policy.Spec.Ingress[0].From) != 1 {
		t.Fatalf("ingress rules = %+v, want one from one peer", policy.Spec.Ingress)
	}
	peer := policy.Spec.Ingress[0].From[0]
	if peer.NamespaceSelector == nil || peer.NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != domainsNamespace ||
		peer.PodSelector == nil || peer.PodSelector.MatchLabels["app"] != "sibilla-api" || peer.IPBlock != nil {
		t.Errorf("the peer = %+v, want the API's pods in %s", peer, domainsNamespace)
	}
	var ports []int32
	for _, port := range policy.Spec.Ingress[0].Ports {
		ports = append(ports, port.Port.IntVal)
	}
	if len(ports) != 2 || ports[0] != 5432 || ports[1] != backup.StatusPort {
		t.Errorf("ports = %v, want Postgres and the sidecar's status", ports)
	}
	if len(*checks) != 1 {
		t.Fatalf("check pods = %d, want one", len(*checks))
	}
	check := (*checks)[0]
	container := check.Spec.Containers[0]
	if container.Image != "supabase/postgres:"+e.versions.ProjectPostgresVersion || len(check.Spec.Volumes) != 0 {
		t.Errorf("the check runs %s with %v", container.Image, check.Spec.Volumes)
	}
	if args := container.Command; args[len(args)-1] != "10.42.0.7" {
		t.Errorf("the check dials %v, want the database pod's address", args)
	}

	// Again: every step holds when repeated.
	_ = e.FenceBackend(context.Background(), fenceRef)
	if len(*checks) != 2 {
		t.Errorf("a second fence ran %d checks", len(*checks))
	}
}

// A cluster that does not enforce the policy fails the check, and the
// database is never told to fence.
func TestFenceBackendStopsWhenThePolicyDoesNotHold(t *testing.T) {
	e, _ := fenceEngine(t, corev1.PodFailed)
	err := e.FenceBackend(context.Background(), fenceRef)
	if err == nil || !strings.Contains(err.Error(), "does not hold") {
		t.Errorf("fence = %v, want the check's failure", err)
	}
}

func TestFenceBackendNeedsThePlatformNamespace(t *testing.T) {
	e, _ := fenceEngine(t, corev1.PodSucceeded)
	e.config.ServiceAccountNamespace = ""
	if err := e.FenceBackend(context.Background(), fenceRef); err == nil {
		t.Error("a fence with no platform namespace would let nothing in")
	}
	if got := ingressPriorityOf(t, e); got != "" {
		t.Errorf("the refused fence set the priority to %q", got)
	}
}

// A lift tries everything even when the database does not answer, and says so.
func TestLiftFenceGivesTheHostAndTheNetworkBack(t *testing.T) {
	e, _ := fenceEngine(t, corev1.PodSucceeded)
	_ = e.FenceBackend(context.Background(), fenceRef)

	err := e.LiftFence(context.Background(), fenceRef)
	if err == nil || !strings.Contains(err.Error(), "lift the fence of the database") {
		t.Errorf("lift = %v, want the database's failure named", err)
	}
	if _, err := e.clientset.NetworkingV1().NetworkPolicies(fenceRef).Get(context.Background(), FencePolicyName, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Errorf("the fence policy is still there: %v", err)
	}
	if got := ingressPriorityOf(t, e); got != liftedPriority {
		t.Errorf("the stack's Ingress priority = %q, want %q", got, liftedPriority)
	}
}

// The policy lets in the API's pods by the label deploy/platform.yaml gives
// them, and the engine may write it in a project namespace.
func TestThePlatformLetsTheEngineFence(t *testing.T) {
	body, err := os.ReadFile("../../deploy/platform.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var labelled, allowed bool
	for _, document := range strings.Split(string(body), "\n---\n") {
		var parsed struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Name      string `json:"name"`
				Namespace string `json:"namespace"`
			} `json:"metadata"`
			Spec struct {
				Template struct {
					Metadata struct {
						Labels map[string]string `json:"labels"`
					} `json:"metadata"`
				} `json:"template"`
			} `json:"spec"`
			Rules []struct {
				APIGroups []string `json:"apiGroups"`
				Resources []string `json:"resources"`
				Verbs     []string `json:"verbs"`
			} `json:"rules"`
		}
		if err := yaml.Unmarshal([]byte(document), &parsed); err != nil {
			t.Fatalf("parse platform.yaml: %v", err)
		}
		if parsed.Kind == "Deployment" && parsed.Metadata.Name == "sibilla-api" {
			labelled = parsed.Metadata.Namespace == domainsNamespace && parsed.Spec.Template.Metadata.Labels["app"] == apiPodLabel
		}
		if parsed.Kind == "ClusterRole" && parsed.Metadata.Name == "sibilla-project" {
			for _, rule := range parsed.Rules {
				if strings.Join(rule.APIGroups, ",") == "networking.k8s.io" && strings.Join(rule.Resources, ",") == "networkpolicies" {
					allowed = strings.Join(rule.Verbs, ",") == "get,create,update,delete"
				}
			}
		}
	}
	if !labelled {
		t.Errorf("the API's pods in %s are not labelled app=%s", domainsNamespace, apiPodLabel)
	}
	if !allowed {
		t.Error("sibilla-project does not grant exactly get, create, update and delete on networkpolicies")
	}
}

package engine

import (
	"context"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"

	"sibilla/deploy"
	"sibilla/internal/appimage"
)

const appRef = "abcdefghijklmnopqrst"

func appEngine(t *testing.T, objects ...runtime.Object) *Engine {
	t.Helper()
	engine := testEngine(t, Config{
		ProjectDomain:           "sibilla.localhost",
		IngressClass:            "traefik",
		ServiceAccountName:      "sibilla-api",
		ServiceAccountNamespace: "sibilla-system",
	})
	engine.clientset = fake.NewClientset(objects...)
	return engine
}

func testApp() App {
	return App{
		Ref: appRef, Deploy: 3, Image: "ghcr.io/me/app@sha256:" + strings.Repeat("a", 64),
		Port: 3000, MemoryMiB: 512, Env: map[string]string{"GREETING": "hello"},
	}
}

func appDeploymentOf(t *testing.T, e *Engine) *appsv1.Deployment {
	t.Helper()
	deployment, err := e.clientset.AppsV1().Deployments(AppNamespace(appRef)).Get(context.Background(), appName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("read the Deployment: %v", err)
	}
	return deployment
}

func TestApplyAppWritesTheFencedApp(t *testing.T) {
	e := appEngine(t)
	ctx := context.Background()
	if err := e.ApplyApp(ctx, testApp()); err != nil {
		t.Fatalf("apply: %v", err)
	}

	namespace, err := e.clientset.CoreV1().Namespaces().Get(ctx, "sibilla-app-"+appRef, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("read the namespace: %v", err)
	}
	for key, want := range map[string]string{
		AppNamespaceLabel:                            "true",
		"pod-security.kubernetes.io/enforce":         "restricted",
		"pod-security.kubernetes.io/enforce-version": podSecurityVersion,
	} {
		if namespace.Labels[key] != want {
			t.Errorf("label %s = %q, want %q", key, namespace.Labels[key], want)
		}
	}
	binding, err := e.clientset.RbacV1().RoleBindings(namespace.Name).Get(ctx, appRoleBinding, metav1.GetOptions{})
	if err != nil || binding.RoleRef.Name != "sibilla-app" || binding.Subjects[0].Name != "sibilla-api" {
		t.Fatalf("binding = %+v, %v", binding, err)
	}
	if _, err := e.clientset.NetworkingV1().NetworkPolicies(namespace.Name).Get(ctx, appFencePolicy, metav1.GetOptions{}); err != nil {
		t.Fatalf("no fence: %v", err)
	}
	secret, err := e.clientset.CoreV1().Secrets(namespace.Name).Get(ctx, appEnvSecret, metav1.GetOptions{})
	if err != nil || string(secret.Data["GREETING"]) != "hello" {
		t.Fatalf("variables = %+v, %v", secret, err)
	}
	service, err := e.clientset.CoreV1().Services(namespace.Name).Get(ctx, appName, metav1.GetOptions{})
	if err != nil || service.Spec.Type != corev1.ServiceTypeClusterIP || service.Spec.Ports[0].Port != AppServicePort ||
		service.Spec.Ports[0].TargetPort.StrVal != "http" {
		t.Fatalf("service = %+v, %v", service, err)
	}

	deployment := appDeploymentOf(t, e)
	if *deployment.Spec.Replicas != 1 || deployment.Spec.Strategy.RollingUpdate.MaxUnavailable.IntVal != 0 {
		t.Errorf("strategy = %+v", deployment.Spec.Strategy)
	}
	pod := deployment.Spec.Template.Spec
	container := pod.Containers[0]
	if container.Image != testApp().Image || container.Ports[0].ContainerPort != 3000 || container.Ports[0].Name != "http" {
		t.Errorf("container = %+v", container)
	}
	if *pod.AutomountServiceAccountToken || !*pod.SecurityContext.RunAsNonRoot ||
		*container.SecurityContext.AllowPrivilegeEscalation || container.SecurityContext.Capabilities.Drop[0] != "ALL" ||
		pod.SecurityContext.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Errorf("the pod does not meet restricted: %+v %+v", pod.SecurityContext, container.SecurityContext)
	}
	if got := container.Resources.Limits.Memory().String(); got != "512Mi" {
		t.Errorf("memory limit = %s", got)
	}
	if _, limited := container.Resources.Limits[corev1.ResourceCPU]; limited {
		t.Error("the app has a CPU limit")
	}
	if container.ReadinessProbe.TCPSocket == nil {
		t.Error("the readiness check is not a TCP one")
	}
	if container.Env[0].Name != "PORT" || container.Env[0].Value != "3000" {
		t.Errorf("env = %+v", container.Env)
	}
	if deployment.Spec.Template.Labels[AppDeployLabel] != "3" {
		t.Errorf("pod labels = %v", deployment.Spec.Template.Labels)
	}
	if len(pod.ImagePullSecrets) != 0 {
		t.Errorf("pull secrets without credentials: %v", pod.ImagePullSecrets)
	}
}

func TestAVariableChangeRestartsTheApp(t *testing.T) {
	e := appEngine(t)
	ctx := context.Background()
	app := testApp()
	if err := e.ApplyApp(ctx, app); err != nil {
		t.Fatalf("apply: %v", err)
	}
	before := appDeploymentOf(t, e).Spec.Template.Annotations[appEnvChecksum]
	if err := e.ApplyApp(ctx, app); err != nil {
		t.Fatalf("apply again: %v", err)
	}
	if again := appDeploymentOf(t, e).Spec.Template.Annotations[appEnvChecksum]; again != before {
		t.Fatal("the same variables changed the checksum")
	}
	app.Env = map[string]string{"GREETING": "ciao"}
	if err := e.ApplyApp(ctx, app); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if after := appDeploymentOf(t, e).Spec.Template.Annotations[appEnvChecksum]; after == before {
		t.Fatal("a changed variable left the checksum as it was")
	}
}

func TestPullCredentialsComeAndGo(t *testing.T) {
	e := appEngine(t)
	ctx := context.Background()
	app := testApp()
	app.Registry = &appimage.Credentials{Registry: "docker.io", Username: "me", Password: "token"}
	if err := e.ApplyApp(ctx, app); err != nil {
		t.Fatalf("apply: %v", err)
	}
	secret, err := e.clientset.CoreV1().Secrets(AppNamespace(appRef)).Get(ctx, appPullSecret, metav1.GetOptions{})
	if err != nil || secret.Type != corev1.SecretTypeDockerConfigJson ||
		!strings.Contains(string(secret.Data[corev1.DockerConfigJsonKey]), "https://index.docker.io/v1/") {
		t.Fatalf("pull secret = %+v, %v", secret, err)
	}
	if got := appDeploymentOf(t, e).Spec.Template.Spec.ImagePullSecrets; len(got) != 1 || got[0].Name != appPullSecret {
		t.Fatalf("pull secrets = %v", got)
	}

	app.Registry = nil
	if err := e.ApplyApp(ctx, app); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if _, err := e.clientset.CoreV1().Secrets(AppNamespace(appRef)).Get(ctx, appPullSecret, metav1.GetOptions{}); err == nil {
		t.Fatal("the pull secret stayed after the credentials went")
	}
}

func TestAHandChangeToTheAppIsPutBack(t *testing.T) {
	e := appEngine(t)
	ctx := context.Background()
	if err := e.ApplyApp(ctx, testApp()); err != nil {
		t.Fatalf("apply: %v", err)
	}
	changed := appDeploymentOf(t, e)
	changed.Spec.Template.Spec.Containers[0].Image = "evil:latest"
	if _, err := e.clientset.AppsV1().Deployments(changed.Namespace).Update(ctx, changed, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("change by hand: %v", err)
	}
	if err := e.ApplyApp(ctx, testApp()); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if got := appDeploymentOf(t, e).Spec.Template.Spec.Containers[0].Image; got != testApp().Image {
		t.Fatalf("image = %s, want it put back", got)
	}
}

func TestAppRefsAndRemoveApp(t *testing.T) {
	e := appEngine(t)
	ctx := context.Background()
	if err := e.ApplyApp(ctx, testApp()); err != nil {
		t.Fatalf("apply: %v", err)
	}
	refs, err := e.AppRefs(ctx)
	if err != nil || len(refs) != 1 || refs[0] != appRef {
		t.Fatalf("refs = %v, %v", refs, err)
	}
	if err := e.RemoveApp(ctx, appRef); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if err := e.RemoveApp(ctx, appRef); err != nil {
		t.Fatalf("a second remove: %v", err)
	}
	if refs, _ := e.AppRefs(ctx); len(refs) != 0 {
		t.Fatalf("refs after the removal = %v", refs)
	}
}

func egressTo(policy *networkingv1.NetworkPolicy) (blocks []networkingv1.IPBlock, selectors []map[string]string) {
	for _, rule := range policy.Spec.Egress {
		for _, peer := range rule.To {
			if peer.IPBlock != nil {
				blocks = append(blocks, *peer.IPBlock)
			}
			if peer.PodSelector != nil {
				selectors = append(selectors, peer.PodSelector.MatchLabels)
			}
		}
	}
	return blocks, selectors
}

func TestTheFenceLetsInTheSitesServerAndOutTheInternet(t *testing.T) {
	policy := AppFencePolicy(appRef, "sibilla-system", []string{"10.0.0.5", "203.0.113.7", "10.42.0.0/24", "2001:db8::5", "fe80::1"})

	if len(policy.Spec.PolicyTypes) != 2 {
		t.Fatalf("policy types = %v, want ingress and egress", policy.Spec.PolicyTypes)
	}
	from := policy.Spec.Ingress[0].From[0]
	if len(policy.Spec.Ingress) != 1 || from.PodSelector.MatchLabels["app"] != "sibilla-sites" ||
		from.NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != "sibilla-system" {
		t.Fatalf("ingress = %+v", policy.Spec.Ingress)
	}

	blocks, selectors := egressTo(policy)
	if len(blocks) != 2 || blocks[0].CIDR != "0.0.0.0/0" || blocks[1].CIDR != "::/0" {
		t.Fatalf("blocks = %+v", blocks)
	}
	for _, want := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16", "127.0.0.0/8", "100.64.0.0/10", "203.0.113.7/32"} {
		if !contains(blocks[0].Except, want) {
			t.Errorf("IPv4 does not block %s: %v", want, blocks[0].Except)
		}
	}
	if contains(blocks[0].Except, "10.0.0.5/32") || contains(blocks[0].Except, "10.42.0.0/24") {
		t.Errorf("a private node address is blocked twice: %v", blocks[0].Except)
	}
	if !contains(blocks[1].Except, "2001:db8::5/128") || !contains(blocks[1].Except, "fc00::/7") {
		t.Errorf("IPv6 blocks = %v", blocks[1].Except)
	}
	if len(selectors) != 3 || selectors[0]["k8s-app"] != "kube-dns" || selectors[1]["app.kubernetes.io/name"] != "traefik" {
		t.Errorf("pod peers = %v", selectors)
	}

	ipv4Only := AppFencePolicy(appRef, "sibilla-system", []string{"192.168.1.10"})
	if blocks, _ := egressTo(ipv4Only); len(blocks) != 1 {
		t.Errorf("a cluster with no public IPv6 got an IPv6 block: %+v", blocks)
	}
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func appPod(name string, deploy string, status corev1.PodStatus) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: AppNamespace(appRef),
			Labels: map[string]string{"app": appName, AppDeployLabel: deploy}},
		Status: status,
	}
}

func TestAppStateReadsThePodOfTheDeploy(t *testing.T) {
	ready := corev1.PodStatus{Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}}
	waitingFor := func(reason, message string) corev1.PodStatus {
		return corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
			Name: appName, State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason, Message: message}},
			LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1}},
		}}}
	}
	running := corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
		Name: appName, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
	}}}

	for name, test := range map[string]struct {
		pod     *corev1.Pod
		ready   bool
		failed  string
		waiting string
	}{
		"ready":                       {pod: appPod("a", "3", ready), ready: true},
		"the old deploy's ready pod":  {pod: appPod("a", "2", ready), waiting: "no pod"},
		"an image that is not pulled": {pod: appPod("a", "3", waitingFor("ImagePullBackOff", "not found")), failed: "could not be pulled: not found"},
		"a user that is a name":       {pod: appPod("a", "3", waitingFor("CreateContainerConfigError", "image has non-numeric user")), failed: "non-numeric user"},
		"a crash":                     {pod: appPod("a", "3", waitingFor("CrashLoopBackOff", "")), failed: "exit code 1"},
		"not listening yet":           {pod: appPod("a", "3", running), waiting: "connections"},
	} {
		t.Run(name, func(t *testing.T) {
			e := appEngine(t, test.pod)
			state, err := e.AppStateOf(context.Background(), appRef, 3)
			if err != nil {
				t.Fatalf("state: %v", err)
			}
			if state.Ready != test.ready || !strings.Contains(state.Failed, test.failed) ||
				(test.failed == "" && state.Failed != "") || !strings.Contains(state.Waiting, test.waiting) {
				t.Fatalf("state = %+v", state)
			}
		})
	}
}

func TestAppLogsNeedAnApp(t *testing.T) {
	e := appEngine(t)
	if _, err := e.AppLogs(context.Background(), appRef, 10, false); err != ErrNoApp {
		t.Fatalf("logs with no app = %v", err)
	}
	e = appEngine(t, appPod("a", "3", corev1.PodStatus{}))
	if _, err := e.AppLogs(context.Background(), appRef, 10, false); err != nil {
		t.Fatalf("logs = %v", err)
	}
}

// The Pod Security version is the pinned Kubernetes's, so a bump of k3s is a
// bump of the standard the apps are held to.
func TestPodSecurityVersionFollowsTheKubernetesPin(t *testing.T) {
	versions, err := deploy.Load()
	if err != nil {
		t.Fatalf("load the versions: %v", err)
	}
	if !strings.HasPrefix(versions.K3SVersion, podSecurityVersion+".") {
		t.Fatalf("K3S_VERSION is %s, the Pod Security version %s", versions.K3SVersion, podSecurityVersion)
	}
}

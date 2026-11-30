package engine

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"

	"sibilla/internal/appimage"
)

// An app (decision 0027) is a project's own image, in a namespace of its own
// that Pod Security and a NetworkPolicy fence: only sibilla-sites gets in, and
// only DNS, Traefik and the internet get out.

const (
	// AppNamespaceLabel marks a namespace the engine made for an app; the
	// admission policies let the engine's account act only in those.
	AppNamespaceLabel  = "sibilla.dev/app"
	appNamespacePrefix = "sibilla-app-"
	// appName names the Deployment, its container and the Service.
	appName = "app"
	// AppDeployLabel says which deploy a pod runs, which is how readiness
	// tells the new pod from the one still serving.
	AppDeployLabel  = "sibilla.dev/app-deploy"
	appEnvChecksum  = "sibilla.dev/env-checksum"
	appEnvSecret    = "app-env"
	appPullSecret   = "app-registry"
	appFencePolicy  = "sibilla-app-fence"
	appRoleBinding  = "sibilla-app-engine"
	appClusterRole  = "sibilla-app"
	appFieldManager = "sibilla-engine"
	// AppServicePort is where the sites server reaches every app: the Service
	// maps it to the port the live pod names, so a deploy that changes port
	// does not move it.
	AppServicePort = 80
	// podSecurityVersion is the Pod Security standard of the pinned
	// Kubernetes; a test keeps it in line with K3S_VERSION.
	podSecurityVersion = "v1.37"
	// appCPURequest is what an app is sure to get; it has no CPU limit.
	appCPURequest = "50m"
	// appCrashLines is how much of a crashed app's log a failed deploy keeps.
	appCrashLines = 20
)

// ErrNoApp is a project with no app running.
var ErrNoApp = errors.New("engine: the project has no app")

// App is what one project's app runs: its deploy, the image by digest, the
// port it listens on, its memory, its variables and its pull credentials.
type App struct {
	Ref       string
	Deploy    int
	Image     string
	Port      int
	MemoryMiB int
	Env       map[string]string
	Registry  *appimage.Credentials
}

// Apps says whether this engine runs apps: their fence names the namespace the
// sites server runs in.
func (e *Engine) Apps() bool { return e.config.ServiceAccountNamespace != "" }

// AppNamespace is the namespace of a project's app.
func AppNamespace(ref string) string { return appNamespacePrefix + ref }

// AppHost is where the sites server reaches a project's app.
func AppHost(ref string) string {
	return appName + "." + AppNamespace(ref) + ".svc:" + strconv.Itoa(AppServicePort)
}

// ApplyApp makes a project's app what app says, creating what is missing and
// putting back any change made by hand. The fence goes in before the pod.
func (e *Engine) ApplyApp(ctx context.Context, app App) error {
	if err := ValidateRef(app.Ref); err != nil {
		return err
	}
	if !e.Apps() {
		return errors.New("engine: apps need the namespace the platform runs in")
	}
	namespace := AppNamespace(app.Ref)
	if err := e.ensureAppNamespace(ctx, app.Ref); err != nil {
		return err
	}
	policy, err := e.appFence(ctx, app.Ref)
	if err != nil {
		return err
	}
	if err := e.applyObject(ctx, "networkpolicies", namespace, appFencePolicy, policy); err != nil {
		return err
	}
	if err := e.applyObject(ctx, "secrets", namespace, appEnvSecret, appEnvSecretOf(app)); err != nil {
		return err
	}
	if app.Registry != nil {
		if err := e.applyObject(ctx, "secrets", namespace, appPullSecret, appPullSecretOf(app)); err != nil {
			return err
		}
	} else if err := e.clientset.CoreV1().Secrets(namespace).Delete(ctx, appPullSecret, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("engine: remove the pull credentials of %s: %w", app.Ref, err)
	}
	if err := e.applyObject(ctx, "services", namespace, appName, appService(app.Ref)); err != nil {
		return err
	}
	return e.applyObject(ctx, "deployments", namespace, appName, appDeployment(app))
}

// ensureAppNamespace creates the app's namespace, labelled for Pod Security
// and for the policies, and binds the sibilla-app role in it.
func (e *Engine) ensureAppNamespace(ctx context.Context, ref string) error {
	namespace := AppNamespaceObject(ref)
	if _, err := e.clientset.CoreV1().Namespaces().Create(ctx, namespace, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("engine: create the namespace of the app of %s: %w", ref, err)
	}
	if e.config.ServiceAccountName == "" {
		return nil
	}
	if _, err := e.clientset.RbacV1().RoleBindings(namespace.Name).Create(ctx, AppRoleBinding(e.config, ref), metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("engine: create the RoleBinding of the app of %s: %w", ref, err)
	}
	return nil
}

// AppNamespaceObject is the namespace of a project's app with its labels: the
// engine has no patch on namespaces, so they are what it was created with.
func AppNamespaceObject(ref string) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: AppNamespace(ref),
		Labels: map[string]string{
			AppNamespaceLabel:                            "true",
			"pod-security.kubernetes.io/enforce":         "restricted",
			"pod-security.kubernetes.io/enforce-version": podSecurityVersion,
		},
	}}
}

// AppRoleBinding grants the engine's account the sibilla-app role in one app's
// namespace.
func AppRoleBinding(config Config, ref string) *rbacv1.RoleBinding {
	return &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: appRoleBinding, Namespace: AppNamespace(ref)},
		RoleRef:    rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: appClusterRole},
		Subjects: []rbacv1.Subject{{
			Kind:      rbacv1.ServiceAccountKind,
			Name:      config.ServiceAccountName,
			Namespace: config.ServiceAccountNamespace,
		}},
	}
}

// applyObject writes object with a server-side apply under the engine's field
// manager, which takes back any field someone else changed and writes nothing
// when nothing differs.
func (e *Engine) applyObject(ctx context.Context, resource, namespace, name string, object any) error {
	body, err := json.Marshal(object)
	if err != nil {
		return fmt.Errorf("engine: encode the %s %s/%s: %w", resource, namespace, name, err)
	}
	force := true
	options := metav1.PatchOptions{FieldManager: appFieldManager, Force: &force}
	switch resource {
	case "networkpolicies":
		_, err = e.clientset.NetworkingV1().NetworkPolicies(namespace).Patch(ctx, name, types.ApplyPatchType, body, options)
	case "secrets":
		_, err = e.clientset.CoreV1().Secrets(namespace).Patch(ctx, name, types.ApplyPatchType, body, options)
	case "services":
		_, err = e.clientset.CoreV1().Services(namespace).Patch(ctx, name, types.ApplyPatchType, body, options)
	case "deployments":
		_, err = e.clientset.AppsV1().Deployments(namespace).Patch(ctx, name, types.ApplyPatchType, body, options)
	default:
		return fmt.Errorf("engine: apps write no %s", resource)
	}
	if err != nil {
		return fmt.Errorf("engine: write the %s %s/%s: %w", resource, namespace, name, err)
	}
	return nil
}

// appEnvSecretOf is the Secret the app's variables are read from.
func appEnvSecretOf(app App) *corev1.Secret {
	data := make(map[string][]byte, len(app.Env))
	for name, value := range app.Env {
		data[name] = []byte(value)
	}
	return &corev1.Secret{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: metav1.ObjectMeta{Name: appEnvSecret, Namespace: AppNamespace(app.Ref)},
		Type:       corev1.SecretTypeOpaque,
		Data:       data,
	}
}

// appPullSecretOf is the image pull Secret of the project's credentials. The
// kubelet looks Docker Hub up under its historical key.
func appPullSecretOf(app App) *corev1.Secret {
	host := app.Registry.Registry
	if appimage.SameRegistry(host, "index.docker.io") {
		host = "https://index.docker.io/v1/"
	}
	auth := base64.StdEncoding.EncodeToString([]byte(app.Registry.Username + ":" + app.Registry.Password))
	config, _ := json.Marshal(map[string]any{"auths": map[string]any{host: map[string]string{
		"username": app.Registry.Username, "password": app.Registry.Password, "auth": auth,
	}}})
	return &corev1.Secret{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: metav1.ObjectMeta{Name: appPullSecret, Namespace: AppNamespace(app.Ref)},
		Type:       corev1.SecretTypeDockerConfigJson,
		Data:       map[string][]byte{corev1.DockerConfigJsonKey: config},
	}
}

func appService(ref string) *corev1.Service {
	return &corev1.Service{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Service"},
		ObjectMeta: metav1.ObjectMeta{Name: appName, Namespace: AppNamespace(ref)},
		Spec: corev1.ServiceSpec{
			Type:     corev1.ServiceTypeClusterIP,
			Selector: map[string]string{"app": appName},
			Ports: []corev1.ServicePort{{
				Name: "http", Protocol: corev1.ProtocolTCP, Port: AppServicePort, TargetPort: intstr.FromString("http"),
			}},
		},
	}
}

// envChecksum changes whenever a variable does, so the pod is replaced and the
// app starts with the new values.
func envChecksum(env map[string]string) string {
	names := make([]string, 0, len(env))
	for name := range env {
		names = append(names, name)
	}
	slices.Sort(names)
	sum := sha256.New()
	for _, name := range names {
		fmt.Fprintf(sum, "%d:%s=%d:%s\n", len(name), name, len(env[name]), env[name])
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// appDeployment is one replica, surged on a change so the pod serving keeps
// serving until the new one takes connections, and a pod spec that meets the
// restricted Pod Security standard with the image's own numeric user.
func appDeployment(app App) *appsv1.Deployment {
	replicas := int32(1)
	history := int32(2)
	maxUnavailable, maxSurge := intstr.FromInt32(0), intstr.FromInt32(1)
	noToken, noLinks, nonRoot, noEscalation := false, false, true, false
	memory := resource.MustParse(strconv.Itoa(app.MemoryMiB) + "Mi")
	seccomp := &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}
	optional := true

	pod := corev1.PodSpec{
		AutomountServiceAccountToken: &noToken,
		EnableServiceLinks:           &noLinks,
		SecurityContext:              &corev1.PodSecurityContext{RunAsNonRoot: &nonRoot, SeccompProfile: seccomp},
		Containers: []corev1.Container{{
			Name:  appName,
			Image: app.Image,
			Ports: []corev1.ContainerPort{{Name: "http", ContainerPort: int32(app.Port), Protocol: corev1.ProtocolTCP}},
			Env:   []corev1.EnvVar{{Name: "PORT", Value: strconv.Itoa(app.Port)}},
			EnvFrom: []corev1.EnvFromSource{{SecretRef: &corev1.SecretEnvSource{
				LocalObjectReference: corev1.LocalObjectReference{Name: appEnvSecret}, Optional: &optional,
			}}},
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceMemory: memory, corev1.ResourceCPU: resource.MustParse(appCPURequest)},
				Limits:   corev1.ResourceList{corev1.ResourceMemory: memory},
			},
			ReadinessProbe: &corev1.Probe{
				ProbeHandler:     corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromString("http")}},
				PeriodSeconds:    2,
				FailureThreshold: 3,
			},
			SecurityContext: &corev1.SecurityContext{
				AllowPrivilegeEscalation: &noEscalation,
				RunAsNonRoot:             &nonRoot,
				Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
				SeccompProfile:           seccomp,
			},
		}},
	}
	if app.Registry != nil {
		pod.ImagePullSecrets = []corev1.LocalObjectReference{{Name: appPullSecret}}
	}

	return &appsv1.Deployment{
		TypeMeta:   metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
		ObjectMeta: metav1.ObjectMeta{Name: appName, Namespace: AppNamespace(app.Ref)},
		Spec: appsv1.DeploymentSpec{
			Replicas:             &replicas,
			RevisionHistoryLimit: &history,
			Selector:             &metav1.LabelSelector{MatchLabels: map[string]string{"app": appName}},
			Strategy: appsv1.DeploymentStrategy{
				Type:          appsv1.RollingUpdateDeploymentStrategyType,
				RollingUpdate: &appsv1.RollingUpdateDeployment{MaxUnavailable: &maxUnavailable, MaxSurge: &maxSurge},
			},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels:      map[string]string{"app": appName, AppDeployLabel: strconv.Itoa(app.Deploy)},
					Annotations: map[string]string{appEnvChecksum: envChecksum(app.Env)},
				},
				Spec: pod,
			},
		},
	}
}

// RemoveApp deletes a project's app namespace and everything in it. A project
// with none has nothing to remove.
func (e *Engine) RemoveApp(ctx context.Context, ref string) error {
	err := e.clientset.CoreV1().Namespaces().Delete(ctx, AppNamespace(ref), metav1.DeleteOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("engine: remove the app of %s: %w", ref, err)
	}
	return nil
}

// AppRefs lists the projects that have an app namespace, one going away
// included.
func (e *Engine) AppRefs(ctx context.Context) ([]string, error) {
	list, err := e.clientset.CoreV1().Namespaces().List(ctx, metav1.ListOptions{LabelSelector: AppNamespaceLabel + "=true"})
	if err != nil {
		return nil, fmt.Errorf("engine: list the app namespaces: %w", err)
	}
	refs := make([]string, 0, len(list.Items))
	for _, namespace := range list.Items {
		if ref, ok := strings.CutPrefix(namespace.Name, appNamespacePrefix); ok && namespace.DeletionTimestamp == nil {
			refs = append(refs, ref)
		}
	}
	return refs, nil
}

// AppState is where a deploy's pod is: ready, failed for good with the reason,
// or still on its way, with what it waits for.
type AppState struct {
	Ready   bool
	Failed  string
	Waiting string
}

// AppStateOf reads where the pod of one deploy of a project's app is.
func (e *Engine) AppStateOf(ctx context.Context, ref string, deploy int) (AppState, error) {
	namespace := AppNamespace(ref)
	pods, err := e.clientset.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{
		LabelSelector: AppDeployLabel + "=" + strconv.Itoa(deploy),
	})
	if err != nil {
		return AppState{}, fmt.Errorf("engine: list the pods of the app of %s: %w", ref, err)
	}
	waiting := "no pod has started yet"
	for i := range pods.Items {
		pod := &pods.Items[i]
		if pod.DeletionTimestamp != nil {
			continue
		}
		if podReady(*pod) {
			return AppState{Ready: true}, nil
		}
		state := e.podState(ctx, pod)
		if state.Failed != "" {
			return state, nil
		}
		waiting = state.Waiting
	}
	if len(pods.Items) == 0 {
		deployment, err := e.clientset.AppsV1().Deployments(namespace).Get(ctx, appName, metav1.GetOptions{})
		if err != nil && !apierrors.IsNotFound(err) {
			return AppState{}, fmt.Errorf("engine: read the app of %s: %w", ref, err)
		}
		if err == nil {
			for _, condition := range deployment.Status.Conditions {
				if condition.Type == appsv1.DeploymentReplicaFailure && condition.Status == corev1.ConditionTrue {
					return AppState{Failed: "the cluster refused the app's pod: " + condition.Message}, nil
				}
			}
		}
	}
	return AppState{Waiting: waiting}, nil
}

// podState reads why a pod that is not ready is not, and whether it ever will be.
func (e *Engine) podState(ctx context.Context, pod *corev1.Pod) AppState {
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodScheduled && condition.Status == corev1.ConditionFalse {
			return AppState{Waiting: "the pod cannot be placed on a node: " + condition.Message}
		}
	}
	for _, status := range pod.Status.ContainerStatuses {
		if waiting := status.State.Waiting; waiting != nil {
			switch waiting.Reason {
			case "ImagePullBackOff", "InvalidImageName", "ErrImageNeverPull":
				return AppState{Failed: "the image could not be pulled: " + waiting.Message}
			case "CreateContainerConfigError", "CreateContainerError":
				return AppState{Failed: "the container could not start: " + waiting.Message}
			case "CrashLoopBackOff":
				return AppState{Failed: e.crashReason(ctx, pod, status)}
			default:
				return AppState{Waiting: "the container is waiting: " + waiting.Reason}
			}
		}
		if status.State.Running != nil {
			return AppState{Waiting: "the app does not take connections on its port yet"}
		}
	}
	return AppState{Waiting: "the pod is starting"}
}

// crashReason says how the app ended and what it last wrote.
func (e *Engine) crashReason(ctx context.Context, pod *corev1.Pod, status corev1.ContainerStatus) string {
	reason := "the app keeps crashing"
	if ended := status.LastTerminationState.Terminated; ended != nil {
		if ended.Reason == "OOMKilled" {
			reason = "the app ran out of its memory"
		} else {
			reason = fmt.Sprintf("the app keeps crashing (exit code %d)", ended.ExitCode)
		}
	}
	logs, err := e.podLogs(ctx, pod, appCrashLines, true)
	if err != nil || strings.TrimSpace(logs) == "" {
		return reason
	}
	return reason + "; its last lines:\n" + strings.TrimRight(logs, "\n")
}

// AppLogs answers the last lines of the newest pod's container, of its current
// run or, when asked, of the run before its last restart.
func (e *Engine) AppLogs(ctx context.Context, ref string, tail int64, previous bool) (string, error) {
	pods, err := e.clientset.CoreV1().Pods(AppNamespace(ref)).List(ctx, metav1.ListOptions{LabelSelector: "app=" + appName})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return "", ErrNoApp
		}
		return "", fmt.Errorf("engine: list the pods of the app of %s: %w", ref, err)
	}
	var newest *corev1.Pod
	for i := range pods.Items {
		pod := &pods.Items[i]
		if pod.DeletionTimestamp == nil && (newest == nil || newest.CreationTimestamp.Before(&pod.CreationTimestamp)) {
			newest = pod
		}
	}
	if newest == nil {
		return "", ErrNoApp
	}
	return e.podLogs(ctx, newest, tail, previous)
}

// appLogLimit bounds one answer of logs, whatever the lines hold.
const appLogLimit = 1 << 20

func (e *Engine) podLogs(ctx context.Context, pod *corev1.Pod, tail int64, previous bool) (string, error) {
	limit := int64(appLogLimit)
	body, err := e.clientset.CoreV1().Pods(pod.Namespace).GetLogs(pod.Name, &corev1.PodLogOptions{
		Container: appName, TailLines: &tail, Previous: previous, LimitBytes: &limit,
	}).DoRaw(ctx)
	if err != nil {
		if apierrors.IsBadRequest(err) || apierrors.IsNotFound(err) {
			return "", fmt.Errorf("%w: %v", ErrNoApp, err)
		}
		return "", fmt.Errorf("engine: read the logs of %s: %w", pod.Name, err)
	}
	return string(body), nil
}

// The addresses an app may never reach: loopback, the private and shared
// ranges (pods, Services and most nodes are there) and link-local, which holds
// the cloud metadata address.
var (
	appBlockedV4 = []string{"10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.168.0.0/16"}
	appBlockedV6 = []string{"::1/128", "fc00::/7", "fe80::/10"}
)

// appFence is the app's NetworkPolicy. Egress is checked after address
// translation, so the public address arrives at Traefik's or ServiceLB's pod.
func (e *Engine) appFence(ctx context.Context, ref string) (*networkingv1.NetworkPolicy, error) {
	nodes, err := e.clientset.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("engine: list the nodes for the fence of the app of %s: %w", ref, err)
	}
	var addresses []string
	for _, node := range nodes.Items {
		for _, address := range node.Status.Addresses {
			addresses = append(addresses, address.Address)
		}
		addresses = append(addresses, node.Spec.PodCIDRs...)
	}
	return AppFencePolicy(ref, e.config.ServiceAccountNamespace, addresses), nil
}

// AppFencePolicy is the fence of one app, given the namespace of the sites
// server and the nodes' addresses and pod ranges, which are blocked on top of
// the fixed ranges when they are public.
func AppFencePolicy(ref, sitesNamespace string, nodeAddresses []string) *networkingv1.NetworkPolicy {
	tcp, udp := corev1.ProtocolTCP, corev1.ProtocolUDP
	port := func(protocol *corev1.Protocol, value intstr.IntOrString) networkingv1.NetworkPolicyPort {
		return networkingv1.NetworkPolicyPort{Protocol: protocol, Port: &value}
	}
	kubeSystem := func(labels map[string]string) networkingv1.NetworkPolicyPeer {
		return networkingv1.NetworkPolicyPeer{
			NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": "kube-system"}},
			PodSelector:       &metav1.LabelSelector{MatchLabels: labels},
		}
	}

	blockedV4, blockedV6 := slices.Clone(appBlockedV4), slices.Clone(appBlockedV6)
	for _, address := range nodeAddresses {
		prefix, err := netip.ParsePrefix(address)
		if err != nil {
			ip, ipErr := netip.ParseAddr(address)
			if ipErr != nil {
				continue
			}
			prefix = netip.PrefixFrom(ip, ip.BitLen())
		}
		prefix = prefix.Masked()
		if !appimage.Public(prefix.Addr()) {
			continue
		}
		if prefix.Addr().Is4() {
			blockedV4 = append(blockedV4, prefix.String())
		} else {
			blockedV6 = append(blockedV6, prefix.String())
		}
	}
	internet := []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: "0.0.0.0/0", Except: blockedV4}}}
	// An IPv6 block is written only when a node has a public IPv6 address: a
	// cluster with none may not take one.
	if len(blockedV6) > len(appBlockedV6) {
		internet = append(internet, networkingv1.NetworkPolicyPeer{IPBlock: &networkingv1.IPBlock{CIDR: "::/0", Except: blockedV6}})
	}

	return &networkingv1.NetworkPolicy{
		TypeMeta:   metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "NetworkPolicy"},
		ObjectMeta: metav1.ObjectMeta{Name: appFencePolicy, Namespace: AppNamespace(ref)},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress},
			Ingress: []networkingv1.NetworkPolicyIngressRule{{
				From: []networkingv1.NetworkPolicyPeer{{
					NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": sitesNamespace}},
					PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"app": "sibilla-sites"}},
				}},
				Ports: []networkingv1.NetworkPolicyPort{port(&tcp, intstr.FromString("http"))},
			}},
			Egress: []networkingv1.NetworkPolicyEgressRule{
				{
					To:    []networkingv1.NetworkPolicyPeer{kubeSystem(map[string]string{"k8s-app": "kube-dns"})},
					Ports: []networkingv1.NetworkPolicyPort{port(&udp, intstr.FromInt32(53)), port(&tcp, intstr.FromInt32(53))},
				},
				{
					To:    []networkingv1.NetworkPolicyPeer{kubeSystem(map[string]string{"app.kubernetes.io/name": "traefik"})},
					Ports: []networkingv1.NetworkPolicyPort{port(&tcp, intstr.FromString("web")), port(&tcp, intstr.FromString("websecure"))},
				},
				{
					To:    []networkingv1.NetworkPolicyPeer{kubeSystem(map[string]string{"svccontroller.k3s.cattle.io/svcname": "traefik"})},
					Ports: []networkingv1.NetworkPolicyPort{port(&tcp, intstr.FromInt32(80)), port(&tcp, intstr.FromInt32(443))},
				},
				{To: internet},
			},
		},
	}
}

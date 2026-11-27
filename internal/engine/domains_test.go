package engine

import (
	"context"
	"errors"
	"strings"
	"testing"

	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
)

const domainsNamespace = "sibilla-system"

func domainsEngine(t *testing.T, objects ...runtime.Object) *Engine {
	t.Helper()
	engine := testEngine(t, Config{
		ProjectDomain:           "sibilla.localhost",
		IngressClass:            "traefik",
		TLSIssuer:               "sibilla-local-ca",
		ServiceAccountName:      "sibilla-api",
		ServiceAccountNamespace: domainsNamespace,
	})
	engine.clientset = fake.NewClientset()
	engine.dynamic = dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{
			certificateResource: "CertificateList",
			challengeResource:   "ChallengeList",
		}, objects...)
	return engine
}

func want(domains []Domain) func(context.Context) ([]Domain, error) {
	return func(context.Context) ([]Domain, error) { return domains, nil }
}

func domainIngresses(t *testing.T, e *Engine) map[string]networkingv1.Ingress {
	t.Helper()
	list, err := e.clientset.NetworkingV1().Ingresses(domainsNamespace).List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatalf("list the Ingresses: %v", err)
	}
	byHost := map[string]networkingv1.Ingress{}
	for _, ingress := range list.Items {
		byHost[ingress.Spec.Rules[0].Host] = ingress
	}
	return byHost
}

// The Ingress is the shape the admission policy lets through: its own name for
// the Secret, one host, the sites server and the issuer's annotation.
func TestDomainIngressIsTheShapeThePolicyAllows(t *testing.T) {
	e := domainsEngine(t)
	ingress := e.domainIngress(Domain{Host: "app.example.com", ProjectRef: "abcdefghijklmnopqrst"})

	if !strings.HasPrefix(ingress.Name, "sibilla-domain-") || len(ingress.Name) > 63 {
		t.Errorf("name = %q, want sibilla-domain-<digest>, a label's length at most", ingress.Name)
	}
	if ingress.Namespace != domainsNamespace {
		t.Errorf("namespace = %q", ingress.Namespace)
	}
	if ingress.Labels[DomainLabel] != "true" || ingress.Labels[DomainProjectLabel] != "abcdefghijklmnopqrst" {
		t.Errorf("labels = %v", ingress.Labels)
	}
	if got := ingress.Annotations["cert-manager.io/cluster-issuer"]; got != "sibilla-local-ca" {
		t.Errorf("issuer = %q", got)
	}
	if len(ingress.Annotations) != 2 {
		t.Errorf("annotations = %v, want the issuer and the compression only", ingress.Annotations)
	}
	if len(ingress.Spec.TLS) != 1 || ingress.Spec.TLS[0].SecretName != ingress.Name ||
		len(ingress.Spec.TLS[0].Hosts) != 1 || ingress.Spec.TLS[0].Hosts[0] != "app.example.com" {
		t.Errorf("tls = %+v", ingress.Spec.TLS)
	}
	if len(ingress.Spec.Rules) != 1 || ingress.Spec.Rules[0].Host != "app.example.com" {
		t.Fatalf("rules = %+v", ingress.Spec.Rules)
	}
	backend := ingress.Spec.Rules[0].HTTP.Paths[0].Backend.Service
	if backend.Name != "sibilla-sites" || backend.Port.Number != 80 {
		t.Errorf("backend = %+v", backend)
	}
	if DomainObjectName("app.example.com") == DomainObjectName("app2.example.com") {
		t.Error("two hosts share a name")
	}
}

func TestSyncDomainsCreatesPutsBackAndRemoves(t *testing.T) {
	ctx := context.Background()
	e := domainsEngine(t)
	const first, second = "abcdefghijklmnopqrst", "bbbbbbbbbbbbbbbbbbbb"

	if err := e.SyncDomains(ctx, want([]Domain{{"app.example.com", first}, {"www.example.org", first}})); err != nil {
		t.Fatalf("SyncDomains: %v", err)
	}
	if got := domainIngresses(t, e); len(got) != 2 {
		t.Fatalf("Ingresses after the first pass = %v, want two", got)
	}

	// Someone edits one by hand and deletes the other; a host moves project.
	edited := domainIngresses(t, e)["app.example.com"]
	edited.Spec.Rules[0].HTTP.Paths[0].Backend.Service.Name = "sibilla-api"
	if _, err := e.clientset.NetworkingV1().Ingresses(domainsNamespace).Update(ctx, &edited, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("edit the Ingress: %v", err)
	}
	if err := e.clientset.NetworkingV1().Ingresses(domainsNamespace).Delete(ctx, DomainObjectName("www.example.org"), metav1.DeleteOptions{}); err != nil {
		t.Fatalf("delete the Ingress: %v", err)
	}
	if err := e.SyncDomains(ctx, want([]Domain{{"app.example.com", second}, {"www.example.org", first}})); err != nil {
		t.Fatalf("SyncDomains again: %v", err)
	}
	got := domainIngresses(t, e)
	if len(got) != 2 {
		t.Fatalf("Ingresses after the second pass = %v, want two", got)
	}
	if name := got["app.example.com"].Spec.Rules[0].HTTP.Paths[0].Backend.Service.Name; name != "sibilla-sites" {
		t.Errorf("the edited backend = %q, want it put back", name)
	}
	if owner := got["app.example.com"].Labels[DomainProjectLabel]; owner != second {
		t.Errorf("the moved host belongs to %q, want %q", owner, second)
	}

	if err := e.SyncDomains(ctx, want([]Domain{{"www.example.org", first}})); err != nil {
		t.Fatalf("SyncDomains with one: %v", err)
	}
	got = domainIngresses(t, e)
	if _, ok := got["app.example.com"]; ok || len(got) != 1 {
		t.Errorf("Ingresses after the removal = %v, want www.example.org only", got)
	}
}

// Only the Ingresses that carry the label are SyncDomains' own: the platform's
// Ingresses in the same namespace are never touched.
func TestSyncDomainsLeavesOtherIngressesAlone(t *testing.T) {
	ctx := context.Background()
	e := domainsEngine(t)
	other := &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: "sibilla-sites", Namespace: domainsNamespace}}
	if _, err := e.clientset.NetworkingV1().Ingresses(domainsNamespace).Create(ctx, other, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create the platform's Ingress: %v", err)
	}
	if err := e.SyncDomains(ctx, want(nil)); err != nil {
		t.Fatalf("SyncDomains: %v", err)
	}
	if _, err := e.clientset.NetworkingV1().Ingresses(domainsNamespace).Get(ctx, "sibilla-sites", metav1.GetOptions{}); err != nil {
		t.Errorf("the platform's Ingress: %v, want it kept", err)
	}
}

func TestSyncDomainsNeedsAnIssuer(t *testing.T) {
	e := domainsEngine(t)
	e.config.TLSIssuer = ""
	if err := e.SyncDomains(context.Background(), want(nil)); !errors.Is(err, ErrNoIssuer) {
		t.Errorf("SyncDomains without an issuer = %v, want ErrNoIssuer", err)
	}
	if _, err := e.DomainStates(context.Background(), nil); !errors.Is(err, ErrNoIssuer) {
		t.Errorf("DomainStates without an issuer = %v, want ErrNoIssuer", err)
	}
}

func certificate(host string, conditions ...map[string]any) *unstructured.Unstructured {
	list := make([]any, 0, len(conditions))
	for _, c := range conditions {
		list = append(list, c)
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "cert-manager.io/v1",
		"kind":       "Certificate",
		"metadata":   map[string]any{"name": DomainObjectName(host), "namespace": domainsNamespace},
		"status":     map[string]any{"conditions": list},
	}}
}

func challenge(host, reason string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "acme.cert-manager.io/v1",
		"kind":       "Challenge",
		"metadata":   map[string]any{"name": "challenge-" + DomainObjectName(host), "namespace": domainsNamespace},
		"spec":       map[string]any{"dnsName": host},
		"status":     map[string]any{"reason": reason},
	}}
}

func TestDomainStatesReadCertManager(t *testing.T) {
	e := domainsEngine(t,
		certificate("ready.example.com", map[string]any{"type": "Ready", "status": "True"}),
		certificate("failed.example.com",
			map[string]any{"type": "Ready", "status": "False", "message": "Issuing certificate as Secret does not exist"},
			map[string]any{"type": "Issuing", "status": "False", "reason": "Failed", "message": "429 rateLimited"}),
		certificate("dns.example.com",
			map[string]any{"type": "Ready", "status": "False", "message": "Issuing certificate as Secret does not exist"},
			map[string]any{"type": "Issuing", "status": "True"}),
		challenge("dns.example.com", "Waiting for HTTP-01 challenge propagation: no such host"),
		certificate("issuing.example.com",
			map[string]any{"type": "Ready", "status": "False", "message": "Issuing certificate as Secret does not exist"}),
	)
	hosts := []string{"ready.example.com", "failed.example.com", "dns.example.com", "issuing.example.com", "new.example.com"}
	states, err := e.DomainStates(context.Background(), hosts)
	if err != nil {
		t.Fatalf("DomainStates: %v", err)
	}
	want := map[string]DomainState{
		"ready.example.com":   {State: DomainReady},
		"failed.example.com":  {State: DomainFailed, Reason: "429 rateLimited"},
		"dns.example.com":     {State: DomainPending, Reason: "Waiting for HTTP-01 challenge propagation: no such host"},
		"issuing.example.com": {State: DomainPending, Reason: "Issuing certificate as Secret does not exist"},
		"new.example.com":     {State: DomainPending, Reason: "waiting for the certificate to be asked for"},
	}
	for host, expected := range want {
		if states[host] != expected {
			t.Errorf("%s = %+v, want %+v", host, states[host], expected)
		}
	}
}

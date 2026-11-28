package engine

import (
	"context"
	"testing"

	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func wantRefs(refs ...string) func(context.Context) ([]Site, error) {
	sites := make([]Site, 0, len(refs))
	for _, ref := range refs {
		sites = append(sites, Site{Ref: ref})
	}
	return func(context.Context) ([]Site, error) { return sites, nil }
}

func siteIngresses(t *testing.T, e *Engine) map[string]networkingv1.Ingress {
	t.Helper()
	list, err := e.clientset.NetworkingV1().Ingresses(domainsNamespace).List(context.Background(),
		metav1.ListOptions{LabelSelector: SiteLabel + "=true"})
	if err != nil {
		t.Fatalf("list the Ingresses: %v", err)
	}
	byName := map[string]networkingv1.Ingress{}
	for _, ingress := range list.Items {
		byName[ingress.Name] = ingress
	}
	return byName
}

// The Ingress is the shape the admission policy lets through: the ref's name,
// the ref's site host alone, the sites server, and the issuer's certificate in
// a Secret of its own name.
func TestSiteIngressIsTheShapeThePolicyAllows(t *testing.T) {
	const ref = "abcdefghijklmnopqrst"
	ingress := domainsEngine(t).siteIngress(ref, false)

	if ingress.Name != "sibilla-site-"+ref || ingress.Namespace != domainsNamespace {
		t.Errorf("name = %s/%s", ingress.Namespace, ingress.Name)
	}
	if len(ingress.Labels) != 2 || ingress.Labels[SiteLabel] != "true" || ingress.Labels[SiteProjectLabel] != ref {
		t.Errorf("labels = %v", ingress.Labels)
	}
	wantAnnotations := map[string]string{
		"cert-manager.io/cluster-issuer":                   "sibilla-local-ca",
		"traefik.ingress.kubernetes.io/router.middlewares": "sibilla-system-sibilla-sites-compress@kubernetescrd",
	}
	if len(ingress.Annotations) != len(wantAnnotations) {
		t.Errorf("annotations = %v, want %v", ingress.Annotations, wantAnnotations)
	}
	for key, value := range wantAnnotations {
		if ingress.Annotations[key] != value {
			t.Errorf("annotation %s = %q, want %q", key, ingress.Annotations[key], value)
		}
	}
	host := ref + ".site.sibilla.localhost"
	if len(ingress.Spec.Rules) != 1 || ingress.Spec.Rules[0].Host != host {
		t.Fatalf("rules = %+v, want the one host %s", ingress.Spec.Rules, host)
	}
	paths := ingress.Spec.Rules[0].HTTP.Paths
	if len(paths) != 1 || paths[0].Backend.Service.Name != "sibilla-sites" || paths[0].Backend.Service.Port.Number != 80 {
		t.Errorf("paths = %+v", paths)
	}
	if len(ingress.Spec.TLS) != 1 || ingress.Spec.TLS[0].SecretName != ingress.Name ||
		len(ingress.Spec.TLS[0].Hosts) != 1 || ingress.Spec.TLS[0].Hosts[0] != host {
		t.Errorf("tls = %+v", ingress.Spec.TLS)
	}
	if *ingress.Spec.IngressClassName != "traefik" || ingress.Spec.DefaultBackend != nil {
		t.Errorf("class = %q, default backend = %v", *ingress.Spec.IngressClassName, ingress.Spec.DefaultBackend)
	}
}

// A project with no backend has its API host on the same Ingress, after the
// site host, and on the same certificate, which is the second shape the policy
// lets through.
func TestSiteIngressOfAProjectWithNoBackendTakesItsAPIHost(t *testing.T) {
	const ref = "abcdefghijklmnopqrst"
	e := domainsEngine(t)
	ingress := e.siteIngress(ref, true)

	hosts := []string{ref + ".site.sibilla.localhost", ref + ".sibilla.localhost"}
	if len(ingress.Spec.Rules) != 2 {
		t.Fatalf("rules = %+v, want %v", ingress.Spec.Rules, hosts)
	}
	for i, rule := range ingress.Spec.Rules {
		if rule.Host != hosts[i] {
			t.Errorf("rule %d host = %s, want %s", i, rule.Host, hosts[i])
		}
		paths := rule.HTTP.Paths
		if len(paths) != 1 || paths[0].Backend.Service.Name != "sibilla-sites" || paths[0].Backend.Service.Port.Number != 80 {
			t.Errorf("rule %d paths = %+v", i, paths)
		}
	}
	if len(ingress.Spec.TLS) != 1 || ingress.Spec.TLS[0].SecretName != ingress.Name ||
		len(ingress.Spec.TLS[0].Hosts) != 2 || ingress.Spec.TLS[0].Hosts[0] != hosts[0] || ingress.Spec.TLS[0].Hosts[1] != hosts[1] {
		t.Errorf("tls = %+v, want %v in the Secret %s", ingress.Spec.TLS, hosts, ingress.Name)
	}

	e.config.TLSIssuer = ""
	if bare := e.siteIngress(ref, true); len(bare.Spec.TLS) != 0 || len(bare.Spec.Rules) != 2 {
		t.Errorf("without an issuer: rules = %+v, tls = %+v, want both hosts and no tls", bare.Spec.Rules, bare.Spec.TLS)
	}
}

// A project that loses its backend gains the API host on its next sync, and one
// that gets a backend gives it back, on the same Ingress.
func TestSyncSitesFollowsTheBackend(t *testing.T) {
	ctx := context.Background()
	e := domainsEngine(t)
	const ref = "abcdefghijklmnopqrst"
	hostsOf := func() int {
		t.Helper()
		ingress, ok := siteIngresses(t, e)[SiteObjectName(ref)]
		if !ok {
			t.Fatalf("no Ingress for %s", ref)
		}
		return len(ingress.Spec.Rules)
	}
	for _, step := range []struct {
		noBackend bool
		hosts     int
	}{{true, 2}, {false, 1}, {true, 2}} {
		if err := e.SyncSites(ctx, func(context.Context) ([]Site, error) {
			return []Site{{Ref: ref, NoBackend: step.noBackend}}, nil
		}); err != nil {
			t.Fatalf("SyncSites: %v", err)
		}
		if got := hostsOf(); got != step.hosts {
			t.Errorf("with no backend %v the Ingress has %d hosts, want %d", step.noBackend, got, step.hosts)
		}
	}
}

// A backend added to a site-only project takes the API host over only once its
// own Ingress serves it with a certificate, and the site never takes it back.
func TestSyncSitesKeepsTheAPIHostUntilTheStackServesIt(t *testing.T) {
	ctx := context.Background()
	e := domainsEngine(t)
	const ref = "abcdefghijklmnopqrst"
	sync := func(site Site) int {
		t.Helper()
		if err := e.SyncSites(ctx, func(context.Context) ([]Site, error) { return []Site{site}, nil }); err != nil {
			t.Fatalf("SyncSites: %v", err)
		}
		return len(siteIngresses(t, e)[SiteObjectName(ref)].Spec.Rules)
	}
	added := Site{Ref: ref, BackendAdded: true}
	certificate := func(ready string) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "cert-manager.io/v1",
			"kind":       "Certificate",
			"metadata":   map[string]any{"name": e.IngressTLSSecretName(ref), "namespace": ref},
			"status":     map[string]any{"conditions": []any{map[string]any{"type": "Ready", "status": ready}}},
		}}
	}
	certificates := e.dynamic.Resource(certificateResource).Namespace(ref)

	if got := sync(Site{Ref: ref, NoBackend: true}); got != 2 {
		t.Fatalf("with no backend the site has %d hosts, want 2", got)
	}
	if got := sync(added); got != 2 {
		t.Errorf("before the stack has an Ingress the site has %d hosts, want 2", got)
	}
	project := &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{Name: "project", Namespace: ref},
		Spec:       networkingv1.IngressSpec{Rules: []networkingv1.IngressRule{{Host: e.Host(ref)}}},
	}
	if _, err := e.clientset.NetworkingV1().Ingresses(ref).Create(ctx, project, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create the project's Ingress: %v", err)
	}
	if got := sync(added); got != 2 {
		t.Errorf("before the stack's certificate is asked for the site has %d hosts, want 2", got)
	}
	if _, err := certificates.Create(ctx, certificate("False"), metav1.CreateOptions{}); err != nil {
		t.Fatalf("create the certificate: %v", err)
	}
	if got := sync(added); got != 2 {
		t.Errorf("before the stack's certificate is ready the site has %d hosts, want 2", got)
	}
	if _, err := certificates.Update(ctx, certificate("True"), metav1.UpdateOptions{}); err != nil {
		t.Fatalf("make the certificate ready: %v", err)
	}
	if got := sync(added); got != 1 {
		t.Errorf("with the stack's certificate ready the site has %d hosts, want 1", got)
	}
	if _, err := certificates.Update(ctx, certificate("False"), metav1.UpdateOptions{}); err != nil {
		t.Fatalf("renew the certificate: %v", err)
	}
	if got := sync(added); got != 1 {
		t.Errorf("during a renewal the site took the API host back: %d hosts", got)
	}

	// The operator's own certificate covers the API host, so the stack's
	// Ingress is enough.
	bare := domainsEngine(t)
	bare.config.TLSIssuer = ""
	if _, err := bare.clientset.NetworkingV1().Ingresses(ref).Create(ctx, project, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create the project's Ingress: %v", err)
	}
	if err := bare.SyncSites(ctx, func(context.Context) ([]Site, error) { return []Site{added}, nil }); err != nil {
		t.Fatalf("SyncSites: %v", err)
	}
	if got := len(siteIngresses(t, bare)[SiteObjectName(ref)].Spec.Rules); got != 1 {
		t.Errorf("without an issuer the site has %d hosts, want 1", got)
	}
}

// With the operator's own certificate nothing is asked of cert-manager, and the
// site is always served with a certificate that names it.
func TestSiteIngressWithoutAnIssuer(t *testing.T) {
	e := domainsEngine(t)
	e.config.TLSIssuer = ""
	ingress := e.siteIngress("abcdefghijklmnopqrst", false)
	if _, ok := ingress.Annotations["cert-manager.io/cluster-issuer"]; ok || len(ingress.Spec.TLS) != 0 {
		t.Errorf("annotations = %v, tls = %+v, want neither the issuer nor a tls entry", ingress.Annotations, ingress.Spec.TLS)
	}
	ready, reason, err := e.SiteCertificateReady(context.Background(), "abcdefghijklmnopqrst")
	if err != nil || !ready || reason != "" {
		t.Errorf("SiteCertificateReady = %v, %q, %v, want ready", ready, reason, err)
	}
}

func TestSyncSitesCreatesPutsBackAndRemoves(t *testing.T) {
	ctx := context.Background()
	e := domainsEngine(t)
	const first, second = "abcdefghijklmnopqrst", "bbbbbbbbbbbbbbbbbbbb"
	ingresses := e.clientset.NetworkingV1().Ingresses(domainsNamespace)

	if err := e.SyncSites(ctx, wantRefs(first, second)); err != nil {
		t.Fatalf("SyncSites: %v", err)
	}
	if got := siteIngresses(t, e); len(got) != 2 {
		t.Fatalf("Ingresses after the first pass = %v, want two", got)
	}

	edited := siteIngresses(t, e)[SiteObjectName(first)]
	edited.Spec.Rules[0].Host = "console.sibilla.localhost"
	if _, err := ingresses.Update(ctx, &edited, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("edit the Ingress: %v", err)
	}
	if err := ingresses.Delete(ctx, SiteObjectName(second), metav1.DeleteOptions{}); err != nil {
		t.Fatalf("delete the Ingress: %v", err)
	}
	if err := e.SyncSites(ctx, wantRefs(first, second)); err != nil {
		t.Fatalf("SyncSites again: %v", err)
	}
	got := siteIngresses(t, e)
	if len(got) != 2 {
		t.Fatalf("Ingresses after the second pass = %v, want two", got)
	}
	if host := got[SiteObjectName(first)].Spec.Rules[0].Host; host != first+".site.sibilla.localhost" {
		t.Errorf("the edited host = %q, want it put back", host)
	}

	if err := e.SyncSites(ctx, wantRefs(second)); err != nil {
		t.Fatalf("SyncSites with one: %v", err)
	}
	if got := siteIngresses(t, e); len(got) != 1 || got[SiteObjectName(second)].Name == "" {
		t.Errorf("Ingresses after the removal = %v, want the second only", got)
	}
}

// The sites and the domains are two sets in one namespace: a sync of one never
// touches the other, nor the platform's own Ingresses.
func TestSyncSitesAndSyncDomainsKeepToTheirOwn(t *testing.T) {
	ctx := context.Background()
	e := domainsEngine(t)
	ingresses := e.clientset.NetworkingV1().Ingresses(domainsNamespace)
	platform := &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: "sibilla-sites", Namespace: domainsNamespace}}
	if _, err := ingresses.Create(ctx, platform, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create the platform's Ingress: %v", err)
	}
	if err := e.SyncDomains(ctx, want([]Domain{{"app.example.com", "abcdefghijklmnopqrst"}})); err != nil {
		t.Fatalf("SyncDomains: %v", err)
	}
	if err := e.SyncSites(ctx, wantRefs()); err != nil {
		t.Fatalf("SyncSites: %v", err)
	}
	if err := e.SyncSites(ctx, wantRefs("abcdefghijklmnopqrst")); err != nil {
		t.Fatalf("SyncSites: %v", err)
	}
	if err := e.SyncDomains(ctx, want(nil)); err != nil {
		t.Fatalf("SyncDomains: %v", err)
	}
	list, err := ingresses.List(ctx, metav1.ListOptions{})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	names := map[string]bool{}
	for _, ingress := range list.Items {
		names[ingress.Name] = true
	}
	if len(names) != 2 || !names["sibilla-sites"] || !names[SiteObjectName("abcdefghijklmnopqrst")] {
		t.Errorf("Ingresses = %v, want the platform's and the site's", names)
	}
}

func TestSiteCertificateReadyReadsCertManager(t *testing.T) {
	siteCertificate := func(ref string, conditions ...map[string]any) *unstructured.Unstructured {
		list := make([]any, 0, len(conditions))
		for _, c := range conditions {
			list = append(list, c)
		}
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "cert-manager.io/v1",
			"kind":       "Certificate",
			"metadata":   map[string]any{"name": SiteObjectName(ref), "namespace": domainsNamespace},
			"status":     map[string]any{"conditions": list},
		}}
	}
	e := domainsEngine(t,
		siteCertificate("readyreadyreadyready", map[string]any{"type": "Ready", "status": "True"}),
		siteCertificate("issuingissuingissuin",
			map[string]any{"type": "Ready", "status": "False", "message": "Issuing certificate as Secret does not exist"}),
	)
	for ref, expected := range map[string]struct {
		ready  bool
		reason string
	}{
		"readyreadyreadyready": {true, ""},
		"issuingissuingissuin": {false, "Issuing certificate as Secret does not exist"},
		"absentabsentabsentab": {false, "waiting for the certificate to be asked for"},
	} {
		ready, reason, err := e.SiteCertificateReady(context.Background(), ref)
		if err != nil || ready != expected.ready || reason != expected.reason {
			t.Errorf("%s = %v, %q, %v, want %v, %q", ref, ready, reason, err, expected.ready, expected.reason)
		}
	}
}

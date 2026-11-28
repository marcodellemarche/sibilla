package engine

import (
	"context"
	"fmt"

	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Every live project's site has one Ingress in the platform's namespace, of the
// one shape the admission policy of deploy/platform.yaml lets through, so its
// certificate does not depend on the project's stack (decision 0026).

// Labels every site Ingress carries: the first is what the admission policy and
// SyncSites look for, the second says whose site it is.
const (
	SiteLabel        = "sibilla.dev/project-site"
	SiteProjectLabel = "sibilla.dev/site-project"
)

// siteNamePrefix starts the name of every site Ingress and of its certificate's
// Secret; the admission policy refuses any other name.
const siteNamePrefix = "sibilla-site-"

// SiteIngresses says whether this engine writes the sites' Ingresses: it needs
// the namespace the platform runs in.
func (e *Engine) SiteIngresses() bool {
	return e.config.ServiceAccountNamespace != ""
}

// Site is a project whose site needs its Ingress. With no backend the same
// Ingress also takes the project's API host, so a client calling the API gets
// the sites server's answer and not the platform's certificate.
type Site struct {
	Ref       string
	NoBackend bool
	// BackendAdded is a backend added to a project that had none: its site
	// keeps the API host until the stack's own Ingress serves it with a
	// certificate, so that host is never without one.
	BackendAdded bool
}

// SiteObjectName names a project's site Ingress, its Certificate and its Secret.
func SiteObjectName(ref string) string { return siteNamePrefix + ref }

// siteIngress is the one Ingress a project's site needs. Without an issuer the
// operator's own certificate covers *.site.<domain> and *.<domain>, so there is
// nothing to ask.
func (e *Engine) siteIngress(ref string, apiHost bool) *networkingv1.Ingress {
	namespace := e.config.ServiceAccountNamespace
	name := SiteObjectName(ref)
	hosts := []string{e.SiteHost(ref)}
	if apiHost {
		hosts = append(hosts, e.Host(ref))
	}
	pathType := networkingv1.PathTypePrefix
	className := e.config.IngressClass
	rules := make([]networkingv1.IngressRule, 0, len(hosts))
	for _, host := range hosts {
		rules = append(rules, networkingv1.IngressRule{
			Host: host,
			IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{
				Paths: []networkingv1.HTTPIngressPath{{
					Path:     "/",
					PathType: &pathType,
					Backend: networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{
						Name: "sibilla-sites",
						Port: networkingv1.ServiceBackendPort{Number: 80},
					}},
				}},
			}},
		})
	}
	ingress := &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			Labels: map[string]string{
				SiteLabel:        "true",
				SiteProjectLabel: ref,
			},
			Annotations: map[string]string{
				"traefik.ingress.kubernetes.io/router.middlewares": namespace + "-sibilla-sites-compress@kubernetescrd",
			},
		},
		Spec: networkingv1.IngressSpec{
			IngressClassName: &className,
			Rules:            rules,
		},
	}
	if e.config.TLSIssuer != "" {
		ingress.Annotations["cert-manager.io/cluster-issuer"] = e.config.TLSIssuer
		ingress.Spec.TLS = []networkingv1.IngressTLS{{Hosts: hosts, SecretName: name}}
	}
	return ingress
}

// SyncSites makes the site Ingresses exactly one for each site wanted answers.
// wanted is read under a lock, so two syncs never undo each other's newest
// project. It tries every site and answers the first error.
func (e *Engine) SyncSites(ctx context.Context, wanted func(context.Context) ([]Site, error)) error {
	if !e.SiteIngresses() {
		return nil
	}
	e.sitesMu.Lock()
	defer e.sitesMu.Unlock()
	sites, err := wanted(ctx)
	if err != nil {
		return err
	}
	desired := make([]*networkingv1.Ingress, 0, len(sites))
	for _, site := range sites {
		apiHost := site.NoBackend || (site.BackendAdded && e.keepsAPIHost(ctx, site.Ref))
		desired = append(desired, e.siteIngress(site.Ref, apiHost))
	}
	return e.syncIngresses(ctx, SiteLabel, desired)
}

// keepsAPIHost says whether the site of a project whose backend was added
// still answers its API host: until the stack's own Ingress serves it. A site
// that gave the host up does not take it back, and a doubt keeps it.
func (e *Engine) keepsAPIHost(ctx context.Context, ref string) bool {
	current, err := e.clientset.NetworkingV1().Ingresses(e.config.ServiceAccountNamespace).
		Get(ctx, SiteObjectName(ref), metav1.GetOptions{})
	switch {
	case err == nil && !namesHost(current, e.Host(ref)):
		return false
	case err != nil && !apierrors.IsNotFound(err):
		return true
	}
	serves, err := e.projectIngressServes(ctx, ref)
	return err != nil || !serves
}

// projectIngressServes says whether the project's own Ingress names its API
// host and, with an issuer, has its certificate. cert-manager names the
// Certificate of an Ingress after the Secret of its tls entry.
func (e *Engine) projectIngressServes(ctx context.Context, ref string) (bool, error) {
	ingresses, err := e.clientset.NetworkingV1().Ingresses(ref).List(ctx, metav1.ListOptions{})
	if err != nil {
		return false, fmt.Errorf("engine: list the Ingresses of %s: %w", ref, err)
	}
	named := false
	for i := range ingresses.Items {
		named = named || namesHost(&ingresses.Items[i], e.Host(ref))
	}
	if !named || e.config.TLSIssuer == "" {
		return named, nil
	}
	certificate, err := e.dynamic.Resource(certificateResource).Namespace(ref).
		Get(ctx, e.IngressTLSSecretName(ref), metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("engine: read the certificate of %s: %w", ref, err)
	}
	return certificateState(*certificate, "").State == DomainReady, nil
}

func namesHost(ingress *networkingv1.Ingress, host string) bool {
	for _, rule := range ingress.Spec.Rules {
		if rule.Host == host {
			return true
		}
	}
	return false
}

// SiteCertificateReady says whether a project's site is served with a
// certificate of its own Ingress, and why not when it is not. Without an issuer
// the operator's certificate serves every site, which is always ready.
func (e *Engine) SiteCertificateReady(ctx context.Context, ref string) (bool, string, error) {
	if e.config.TLSIssuer == "" || !e.SiteIngresses() {
		return true, "", nil
	}
	certificate, err := e.dynamic.Resource(certificateResource).Namespace(e.config.ServiceAccountNamespace).
		Get(ctx, SiteObjectName(ref), metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		return false, "waiting for the certificate to be asked for", nil
	case err != nil:
		return false, "", fmt.Errorf("engine: read the certificate of the site of %s: %w", ref, err)
	}
	state := certificateState(*certificate, "")
	return state.State == DomainReady, state.Reason, nil
}

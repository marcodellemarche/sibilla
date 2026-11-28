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

// SiteObjectName names a project's site Ingress, its Certificate and its Secret.
func SiteObjectName(ref string) string { return siteNamePrefix + ref }

// siteIngress is the one Ingress a project's site needs. Without an issuer the
// operator's own certificate covers *.site.<domain>, so there is nothing to ask.
func (e *Engine) siteIngress(ref string) *networkingv1.Ingress {
	namespace := e.config.ServiceAccountNamespace
	name := SiteObjectName(ref)
	host := e.SiteHost(ref)
	pathType := networkingv1.PathTypePrefix
	className := e.config.IngressClass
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
			Rules: []networkingv1.IngressRule{{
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
			}},
		},
	}
	if e.config.TLSIssuer != "" {
		ingress.Annotations["cert-manager.io/cluster-issuer"] = e.config.TLSIssuer
		ingress.Spec.TLS = []networkingv1.IngressTLS{{Hosts: []string{host}, SecretName: name}}
	}
	return ingress
}

// SyncSites makes the site Ingresses exactly one for each ref wanted answers.
// wanted is read under a lock, so two syncs never undo each other's newest
// project. It tries every site and answers the first error.
func (e *Engine) SyncSites(ctx context.Context, wanted func(context.Context) ([]string, error)) error {
	if !e.SiteIngresses() {
		return nil
	}
	e.sitesMu.Lock()
	defer e.sitesMu.Unlock()
	refs, err := wanted(ctx)
	if err != nil {
		return err
	}
	desired := make([]*networkingv1.Ingress, 0, len(refs))
	for _, ref := range refs {
		desired = append(desired, e.siteIngress(ref))
	}
	return e.syncIngresses(ctx, SiteLabel, desired)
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

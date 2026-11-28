package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// A custom domain is one Ingress in the platform's namespace, of the one shape
// the admission policy of deploy/platform.yaml lets through (decision 0023).

// Labels every domain Ingress carries: the first is what the admission policy
// and SyncDomains look for, the second says whose domain it is.
const (
	DomainLabel        = "sibilla.dev/custom-domain"
	DomainProjectLabel = "sibilla.dev/domain-project"
)

// domainNamePrefix starts the name of every domain Ingress and of its
// certificate's Secret; the admission policy refuses any other name.
const domainNamePrefix = "sibilla-domain-"

// The states of a domain, as a person reads them.
const (
	DomainWaiting = "waiting"
	DomainReady   = "ready"
	DomainFailed  = "failed"
)

// ErrNoIssuer is an install whose certificates are the operator's own: nothing
// can issue one for a host it does not know.
var ErrNoIssuer = errors.New("engine: this install has no certificate issuer")

// Domain is a host and the project whose site it serves.
type Domain struct {
	Host       string
	ProjectRef string
}

// DomainState is where a domain's certificate is, with cert-manager's own words
// when it is not ready.
type DomainState struct {
	State  string
	Reason string
}

var (
	certificateResource = schema.GroupVersionResource{Group: "cert-manager.io", Version: "v1", Resource: "certificates"}
	challengeResource   = schema.GroupVersionResource{Group: "acme.cert-manager.io", Version: "v1", Resource: "challenges"}
)

// CustomDomains says whether this install can give a site a domain of its own:
// it needs an issuer and the namespace the platform runs in.
func (e *Engine) CustomDomains() bool {
	return e.config.TLSIssuer != "" && e.config.ServiceAccountNamespace != ""
}

// DomainObjectName names a host's Ingress, its Certificate and its Secret. A
// host can be 253 characters and a label value 63, so the name is a digest.
func DomainObjectName(host string) string {
	sum := sha256.Sum256([]byte(host))
	return domainNamePrefix + hex.EncodeToString(sum[:10])
}

// domainIngress is the one Ingress a domain needs.
func (e *Engine) domainIngress(d Domain) *networkingv1.Ingress {
	namespace := e.config.ServiceAccountNamespace
	name := DomainObjectName(d.Host)
	pathType := networkingv1.PathTypePrefix
	className := e.config.IngressClass
	return &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			Labels: map[string]string{
				DomainLabel:        "true",
				DomainProjectLabel: d.ProjectRef,
			},
			Annotations: map[string]string{
				"cert-manager.io/cluster-issuer": e.config.TLSIssuer,
				// The same compression the wildcard site Ingress has.
				"traefik.ingress.kubernetes.io/router.middlewares": namespace + "-sibilla-sites-compress@kubernetescrd",
			},
		},
		Spec: networkingv1.IngressSpec{
			IngressClassName: &className,
			TLS:              []networkingv1.IngressTLS{{Hosts: []string{d.Host}, SecretName: name}},
			Rules: []networkingv1.IngressRule{{
				Host: d.Host,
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
}

// SyncDomains makes the domain Ingresses exactly the ones wanted answers: a
// missing one is created, one that differs is put back, and one nobody wants
// goes. wanted is read under a lock, so two syncs never undo each other's
// newest domain. It tries every domain and answers the first error.
func (e *Engine) SyncDomains(ctx context.Context, wanted func(context.Context) ([]Domain, error)) error {
	if !e.CustomDomains() {
		return ErrNoIssuer
	}
	e.domainsMu.Lock()
	defer e.domainsMu.Unlock()
	want, err := wanted(ctx)
	if err != nil {
		return err
	}
	desired := make([]*networkingv1.Ingress, 0, len(want))
	for _, domain := range want {
		desired = append(desired, e.domainIngress(domain))
	}
	return e.syncIngresses(ctx, DomainLabel, desired)
}

// syncIngresses makes the Ingresses carrying label=true in the platform's
// namespace exactly the desired ones. It tries every one and answers the first
// error.
func (e *Engine) syncIngresses(ctx context.Context, label string, desired []*networkingv1.Ingress) error {
	ingresses := e.clientset.NetworkingV1().Ingresses(e.config.ServiceAccountNamespace)
	existing, err := ingresses.List(ctx, metav1.ListOptions{LabelSelector: label + "=true"})
	if err != nil {
		return fmt.Errorf("engine: list the Ingresses labeled %s: %w", label, err)
	}
	have := make(map[string]networkingv1.Ingress, len(existing.Items))
	for _, ingress := range existing.Items {
		have[ingress.Name] = ingress
	}

	var first error
	keep := func(err error) {
		if err != nil && first == nil {
			first = err
		}
	}
	keepNames := make(map[string]bool, len(desired))
	for _, wanted := range desired {
		keepNames[wanted.Name] = true
		host := wanted.Spec.Rules[0].Host
		current, found := have[wanted.Name]
		switch {
		case !found:
			_, err := ingresses.Create(ctx, wanted, metav1.CreateOptions{})
			if err != nil && !apierrors.IsAlreadyExists(err) {
				keep(fmt.Errorf("engine: create the Ingress of %s: %w", host, err))
			}
		case !sameIngress(&current, wanted):
			wanted.ResourceVersion = current.ResourceVersion
			if _, err := ingresses.Update(ctx, wanted, metav1.UpdateOptions{}); err != nil {
				keep(fmt.Errorf("engine: put back the Ingress of %s: %w", host, err))
			}
		}
	}
	for name := range have {
		if keepNames[name] {
			continue
		}
		if err := ingresses.Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			keep(fmt.Errorf("engine: delete the Ingress %s: %w", name, err))
		}
	}
	return first
}

// sameIngress compares what syncIngresses writes and nothing the cluster fills
// in by itself.
func sameIngress(current, desired *networkingv1.Ingress) bool {
	return equality.Semantic.DeepEqual(current.Labels, desired.Labels) &&
		equality.Semantic.DeepEqual(current.Annotations, desired.Annotations) &&
		equality.Semantic.DeepEqual(current.Spec, desired.Spec)
}

// DomainStates reads where each host's certificate is. A host whose Certificate
// cert-manager has not made yet is pending.
func (e *Engine) DomainStates(ctx context.Context, hosts []string) (map[string]DomainState, error) {
	if !e.CustomDomains() {
		return nil, ErrNoIssuer
	}
	namespace := e.config.ServiceAccountNamespace
	certificates, err := e.dynamic.Resource(certificateResource).Namespace(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("engine: list the certificates: %w", err)
	}
	byName := make(map[string]unstructured.Unstructured, len(certificates.Items))
	for _, certificate := range certificates.Items {
		byName[certificate.GetName()] = certificate
	}
	// A challenge is what says the name does not resolve here yet; it lives only
	// while a certificate is being asked for, so none at all is normal.
	challengeReasons := map[string]string{}
	if challenges, err := e.dynamic.Resource(challengeResource).Namespace(namespace).List(ctx, metav1.ListOptions{}); err == nil {
		for _, challenge := range challenges.Items {
			host, _, _ := unstructured.NestedString(challenge.Object, "spec", "dnsName")
			reason, _, _ := unstructured.NestedString(challenge.Object, "status", "reason")
			if host != "" && reason != "" {
				challengeReasons[host] = reason
			}
		}
	}

	states := make(map[string]DomainState, len(hosts))
	for _, host := range hosts {
		certificate, found := byName[DomainObjectName(host)]
		if !found {
			states[host] = DomainState{State: DomainWaiting, Reason: "waiting for the certificate to be asked for"}
			continue
		}
		states[host] = certificateState(certificate, challengeReasons[host])
	}
	return states, nil
}

// certificateState reads a Certificate's conditions: Ready is ready, an Issuing
// that failed is failed (cert-manager retries on its own, after a backoff), and
// anything else is pending with the most precise reason there is.
func certificateState(certificate unstructured.Unstructured, challengeReason string) DomainState {
	ready := certificateCondition(certificate, "Ready")
	issuing := certificateCondition(certificate, "Issuing")
	switch {
	case ready.status == "True":
		return DomainState{State: DomainReady}
	case issuing.status == "False" && issuing.reason == "Failed":
		return DomainState{State: DomainFailed, Reason: issuing.message}
	case challengeReason != "":
		return DomainState{State: DomainWaiting, Reason: challengeReason}
	case ready.message != "":
		return DomainState{State: DomainWaiting, Reason: ready.message}
	default:
		return DomainState{State: DomainWaiting, Reason: "waiting for the certificate"}
	}
}

type condition struct{ status, reason, message string }

func certificateCondition(certificate unstructured.Unstructured, kind string) condition {
	conditions, _, _ := unstructured.NestedSlice(certificate.Object, "status", "conditions")
	for _, entry := range conditions {
		fields, ok := entry.(map[string]any)
		if !ok || fields["type"] != kind {
			continue
		}
		text := func(name string) string {
			value, _ := fields[name].(string)
			return value
		}
		return condition{status: text("status"), reason: text("reason"), message: text("message")}
	}
	return condition{}
}

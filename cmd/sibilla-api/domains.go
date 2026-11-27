package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"sibilla/internal/engine"
	"sibilla/internal/store"
)

// domainResponse is one custom domain as the routes answer it: where it is, how
// far its certificate is, and the DNS record a person sets for it.
type domainResponse struct {
	Host      string    `json:"host"`
	URL       string    `json:"url"`
	State     string    `json:"state"`
	Reason    string    `json:"reason"`
	CreatedAt string    `json:"created_at"`
	DNS       dnsRecord `json:"dns"`
}

// dnsRecord is the record that sends a host to the platform. A CNAME to the
// project's own site host works for any name but the apex of a zone, which
// takes an A record to the address that host resolves to instead.
type dnsRecord struct {
	Type  string `json:"type"`
	Name  string `json:"name"`
	Value string `json:"value"`
}

type domainsResponse struct {
	Domains []domainResponse `json:"domains"`
}

// noIssuerMessage is what a person is told on an install whose certificates are
// the operator's own.
const noIssuerMessage = "this platform has no certificate issuer (its certificate is the operator's own), so a custom domain could not get one: an install with --acme-email can add domains"

// checkDomainHost reads the host a person typed and answers it lower-cased and
// without a final dot, or says why it cannot be a domain.
func checkDomainHost(raw, platformDomain string) (string, error) {
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
	switch {
	case host == "":
		return "", errors.New("a domain is a host name, such as app.example.com")
	case strings.Contains(host, "*"):
		return "", fmt.Errorf("%s is a wildcard, and a domain is one host: add each host on its own", raw)
	case net.ParseIP(strings.Trim(host, "[]")) != nil:
		return "", fmt.Errorf("%s is an IP address, and a domain is a host name", raw)
	case strings.Contains(host, "/"):
		return "", fmt.Errorf("%s is not a host name: write the host alone, without a scheme or a path", raw)
	case strings.Contains(host, ":"):
		return "", fmt.Errorf("%s is not a host name: write the host alone, without a port", raw)
	case len(host) > 253:
		return "", fmt.Errorf("%s is longer than the 253 characters a host name may be", raw)
	}
	for _, r := range host {
		if r > 0x7f {
			return "", fmt.Errorf("%s has a letter outside ASCII: write an international name in its xn-- form", raw)
		}
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return "", fmt.Errorf("%s is a single name, and a domain has at least two, such as app.example.com", raw)
	}
	for _, label := range labels {
		if !validLabel(label) {
			return "", fmt.Errorf("%s is not a host name: each part between dots is 1 to 63 letters, digits and hyphens, and neither starts nor ends with a hyphen", raw)
		}
	}
	if allDigits(labels[len(labels)-1]) {
		return "", fmt.Errorf("%s is an IP address, and a domain is a host name", raw)
	}
	domain := strings.ToLower(platformDomain)
	if host == domain || strings.HasSuffix(host, "."+domain) {
		return "", fmt.Errorf("%s is under the platform's own domain %s, whose hosts the platform names itself", raw, domain)
	}
	return host, nil
}

func validLabel(label string) bool {
	if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
		return false
	}
	for _, r := range label {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	return true
}

func allDigits(label string) bool {
	for _, r := range label {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// syncDomains brings the cluster's domain Ingresses in line with the store. The
// routes call it after a change so a domain does not wait for the reconciler,
// which calls it on every pass so a deleted object comes back.
func syncDomains(ctx context.Context, b backend, eng engineBackend) error {
	if !eng.CustomDomains() {
		return nil
	}
	return eng.SyncDomains(ctx, func(ctx context.Context) ([]engine.Domain, error) {
		served, err := b.ServedSiteDomains(ctx)
		if err != nil {
			return nil, err
		}
		domains := make([]engine.Domain, 0, len(served))
		for _, d := range served {
			domains = append(domains, engine.Domain{Host: d.Host, ProjectRef: d.ProjectRef})
		}
		return domains, nil
	})
}

// syncDomainsNow is syncDomains after a route's change. A failure is only
// logged: the change is stored, and the reconciler's next pass tries again.
func (a *api) syncDomainsNow(ctx context.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	if err := syncDomains(ctx, a.backend, a.engine); err != nil {
		a.logger.Printf("sync the custom domains: %v", err)
	}
}

func (a *api) renderDomains(ctx context.Context, ref string, domains []store.SiteDomain) []domainResponse {
	hosts := make([]string, 0, len(domains))
	for _, d := range domains {
		hosts = append(hosts, d.Host)
	}
	var states map[string]engine.DomainState
	var stateFailure string
	switch {
	case len(hosts) == 0:
	case !a.engine.CustomDomains():
		stateFailure = noIssuerMessage
	default:
		var err error
		states, err = a.engine.DomainStates(ctx, hosts)
		if err != nil {
			a.logger.Printf("read the certificates of the domains of %s: %v", ref, err)
			states = nil
		}
	}

	rendered := make([]domainResponse, 0, len(domains))
	for _, d := range domains {
		state, found := states[d.Host]
		switch {
		case stateFailure != "":
			state = engine.DomainState{State: engine.DomainFailed, Reason: stateFailure}
		case !found:
			state = engine.DomainState{State: engine.DomainWaiting, Reason: "the state of the certificate could not be read"}
		}
		rendered = append(rendered, domainResponse{
			Host:      d.Host,
			URL:       a.engine.HostURL(d.Host),
			State:     state.State,
			Reason:    state.Reason,
			CreatedAt: d.CreatedAt.UTC().Format(time.RFC3339),
			DNS:       dnsRecord{Type: "CNAME", Name: d.Host, Value: a.engine.SiteHost(ref)},
		})
	}
	return rendered
}

func (a *api) handleDomainsList(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.siteProject(w, r, user)
	if !ok {
		return
	}
	domains, err := a.backend.SiteDomains(r.Context(), project.Ref)
	if err != nil {
		a.logger.Printf("read the domains of %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot read the project's domains")
		return
	}
	writeJSON(w, http.StatusOK, domainsResponse{Domains: a.renderDomains(r.Context(), project.Ref, domains)})
}

func (a *api) handleDomainAdd(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.siteProject(w, r, user)
	if !ok {
		return
	}
	var body struct {
		Host string `json:"host"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "the request body is not {\"host\": \"app.example.com\"}")
		return
	}
	host, err := checkDomainHost(body.Host, a.projectDomain)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !a.engine.CustomDomains() {
		writeError(w, http.StatusConflict, noIssuerMessage)
		return
	}

	domain, err := a.backend.AddSiteDomain(r.Context(), store.Actor{UserID: user.ID}, project.Ref, host)
	var refusal *store.Refusal
	switch {
	case errors.As(err, &refusal):
		writeError(w, http.StatusConflict, refusal.Message)
		return
	case errors.Is(err, store.ErrProjectNotHealthy):
		writeError(w, http.StatusConflict, "the project is not ready any more, so the domain was not added")
		return
	case err != nil:
		a.logger.Printf("add the domain %s to %s: %v", host, project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot add the domain")
		return
	}
	a.syncDomainsNow(r.Context())
	writeJSON(w, http.StatusCreated, a.renderDomains(r.Context(), project.Ref, []store.SiteDomain{domain})[0])
}

func (a *api) handleDomainRemove(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.siteProject(w, r, user)
	if !ok {
		return
	}
	host := strings.TrimSuffix(strings.ToLower(r.PathValue("host")), ".")
	err := a.backend.RemoveSiteDomain(r.Context(), store.Actor{UserID: user.ID}, project.Ref, host)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, host+" is not a domain of this project")
		return
	case err != nil:
		a.logger.Printf("remove the domain %s of %s: %v", host, project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot remove the domain")
		return
	}
	a.syncDomainsNow(r.Context())
	w.WriteHeader(http.StatusNoContent)
}

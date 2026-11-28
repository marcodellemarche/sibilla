package main

import (
	"context"
	"io"
	"log"
	"net/http"
	"strings"
	"testing"

	"sibilla/internal/engine"
)

func TestCheckDomainHost(t *testing.T) {
	accepted := map[string]string{
		"app.example.com":    "app.example.com",
		" App.Example.COM. ": "app.example.com",
		"example.com":        "example.com",
		"xn--bcher-kva.de":   "xn--bcher-kva.de",
		"app-1.localhost":    "app-1.localhost",
		"a.b.c.d.example.io": "a.b.c.d.example.io",
	}
	for raw, want := range accepted {
		got, err := checkDomainHost(raw, testProjectDomain)
		if err != nil || got != want {
			t.Errorf("checkDomainHost(%q) = %q, %v, want %q", raw, got, err, want)
		}
	}

	refused := map[string]string{
		"":                                "host name",
		"*.example.com":                   "wildcard",
		"app.*.example.com":               "wildcard",
		"192.168.1.10":                    "IP address",
		"::1":                             "IP address",
		"[2001:db8::1]":                   "IP address",
		"1.2.3":                           "IP address",
		"localhost":                       "single name",
		"https://app.example.com":         "without a scheme",
		"app.example.com/path":            "without a scheme",
		"app.example.com:8443":            "without a port",
		"app_1.example.com":               "each part",
		"-app.example.com":                "each part",
		"app-.example.com":                "each part",
		"app..example.com":                "each part",
		strings.Repeat("a", 64) + ".com":  "each part",
		strings.Repeat("a.", 127) + "com": "253",
		"bücher.de":                       "xn--",
		testProjectDomain:                 "platform's own domain",
		"x." + testProjectDomain:          "platform's own domain",
		"abc.site." + testProjectDomain:   "platform's own domain",
		"CONSOLE." + strings.ToUpper(testProjectDomain): "platform's own domain",
	}
	for raw, says := range refused {
		got, err := checkDomainHost(raw, testProjectDomain)
		if err == nil {
			t.Errorf("checkDomainHost(%q) = %q, want a refusal", raw, got)
			continue
		}
		if !strings.Contains(err.Error(), says) {
			t.Errorf("checkDomainHost(%q) = %v, want it to say %q", raw, err, says)
		}
	}
}

func domainsOf(t *testing.T, handler http.Handler, ref, token string) []domainResponse {
	t.Helper()
	rec := do(t, handler, http.MethodGet, "/platform/projects/"+ref+"/site/domains", token, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET the domains answered %d: %s", rec.Code, rec.Body.String())
	}
	return decodeJSON[domainsResponse](t, rec).Domains
}

func addDomain(t *testing.T, handler http.Handler, ref, token, host string) (int, string) {
	t.Helper()
	rec := do(t, handler, http.MethodPost, "/platform/projects/"+ref+"/site/domains", token, `{"host":"`+host+`"}`)
	return rec.Code, rec.Body.String()
}

func TestDomainRoutesAddListAndRemove(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")

	if got := domainsOf(t, handler, created.Ref, token); len(got) != 0 {
		t.Fatalf("domains before any = %+v, want none", got)
	}

	rec := do(t, handler, http.MethodPost, "/platform/projects/"+created.Ref+"/site/domains", token, `{"host":"App.Example.com"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST the domain answered %d: %s", rec.Code, rec.Body.String())
	}
	added := decodeJSON[domainResponse](t, rec)
	if added.Host != "app.example.com" || added.URL != "https://app.example.com" || added.State != engine.DomainWaiting {
		t.Errorf("added = %+v", added)
	}
	if added.DNS != (dnsRecord{Type: "CNAME", Name: "app.example.com", Value: created.Ref + ".site." + testProjectDomain}) {
		t.Errorf("dns = %+v, want a CNAME to the project's site host", added.DNS)
	}
	// The cluster has it at once, without waiting for the reconciler.
	if got := fake.syncedDomains(); got["app.example.com"] != created.Ref {
		t.Errorf("the cluster after the add = %v, want app.example.com on %s", got, created.Ref)
	}

	fake.mu.Lock()
	fake.domainStates["app.example.com"] = engine.DomainState{State: engine.DomainReady}
	fake.mu.Unlock()
	listed := domainsOf(t, handler, created.Ref, token)
	if len(listed) != 1 || listed[0].Host != "app.example.com" || listed[0].State != engine.DomainReady {
		t.Fatalf("listed = %+v, want app.example.com ready", listed)
	}

	rec = do(t, handler, http.MethodDelete, "/platform/projects/"+created.Ref+"/site/domains/app.example.com", token, "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE answered %d: %s", rec.Code, rec.Body.String())
	}
	if got := domainsOf(t, handler, created.Ref, token); len(got) != 0 {
		t.Errorf("domains after the removal = %+v, want none", got)
	}
	if got := fake.syncedDomains(); len(got) != 0 {
		t.Errorf("the cluster after the removal = %v, want nothing", got)
	}
	rec = do(t, handler, http.MethodDelete, "/platform/projects/"+created.Ref+"/site/domains/app.example.com", token, "")
	if rec.Code != http.StatusNotFound {
		t.Errorf("a second DELETE answered %d, want 404", rec.Code)
	}
}

func TestDomainRoutesRefusals(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	first := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")
	_, otherToken, otherOrg := userWithOrg(t, s, "two@example.com", "two")
	theirs := healthyProjectWithToken(t, handler, s, otherToken, otherOrg.Slug, "theirs")

	if code, body := addDomain(t, handler, first.Ref, token, "app.example.com"); code != http.StatusCreated {
		t.Fatalf("the first add answered %d: %s", code, body)
	}

	cases := []struct {
		name, ref, token, body string
		status                 int
		says                   string
	}{
		{"the same host on another organization's project", theirs.Ref, otherToken, `{"host":"app.example.com"}`, 409, "another project"},
		{"the same host again", first.Ref, token, `{"host":"APP.example.com"}`, 409, "this project already"},
		{"a wildcard", first.Ref, token, `{"host":"*.example.com"}`, 400, "wildcard"},
		{"an address", first.Ref, token, `{"host":"203.0.113.7"}`, 400, "IP address"},
		{"the platform's domain", first.Ref, token, `{"host":"x.` + testProjectDomain + `"}`, 400, "platform's own domain"},
		{"no body", first.Ref, token, ``, 400, "host"},
		{"another organization's project", theirs.Ref, token, `{"host":"new.example.com"}`, 404, ""},
		{"an unknown project", "zzzzzzzzzzzzzzzzzzzz", token, `{"host":"new.example.com"}`, 404, ""},
	}
	for _, c := range cases {
		rec := do(t, handler, http.MethodPost, "/platform/projects/"+c.ref+"/site/domains", c.token, c.body)
		if rec.Code != c.status || !strings.Contains(rec.Body.String(), c.says) {
			t.Errorf("%s answered %d %s, want %d saying %q", c.name, rec.Code, rec.Body.String(), c.status, c.says)
		}
	}

	if rec := do(t, handler, http.MethodDelete, "/platform/projects/"+theirs.Ref+"/site/domains/app.example.com", token, ""); rec.Code != http.StatusNotFound {
		t.Errorf("a DELETE through another organization's project answered %d, want 404", rec.Code)
	}
	if rec := do(t, handler, http.MethodDelete, "/platform/projects/"+theirs.Ref+"/site/domains/app.example.com", otherToken, ""); rec.Code != http.StatusNotFound {
		t.Errorf("a DELETE of a host another project has answered %d, want 404", rec.Code)
	}
	if rec := do(t, handler, http.MethodGet, "/platform/projects/"+first.Ref+"/site/domains", "", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("a GET without a token answered %d, want 401", rec.Code)
	}
}

func TestDomainRoutesStopAtTheLimit(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")
	for _, host := range []string{"a.example.com", "b.example.com", "c.example.com", "d.example.com", "e.example.com"} {
		if code, body := addDomain(t, handler, created.Ref, token, host); code != http.StatusCreated {
			t.Fatalf("add %s answered %d: %s", host, code, body)
		}
	}
	code, body := addDomain(t, handler, created.Ref, token, "f.example.com")
	if code != http.StatusConflict || !strings.Contains(body, "at most 5") {
		t.Errorf("the sixth domain answered %d %s, want 409 naming the limit", code, body)
	}
}

func TestDomainRoutesWithoutAnIssuer(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	fake.noIssuer = true
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")

	code, body := addDomain(t, handler, created.Ref, token, "app.example.com")
	if code != http.StatusConflict || !strings.Contains(body, "no certificate issuer") {
		t.Errorf("an add without an issuer answered %d %s, want 409 saying why", code, body)
	}
	if got := domainsOf(t, handler, created.Ref, token); len(got) != 0 {
		t.Errorf("domains = %+v, want none stored", got)
	}
}

func TestDomainRoutesNeedOnlyALiveProject(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := createProject(t, handler, token, org.Slug, "coming")
	if code, body := addDomain(t, handler, created.Ref, token, "app.example.com"); code != http.StatusCreated {
		t.Errorf("an add on a creating project answered %d %s, want 201", code, body)
	}
	if rec := do(t, handler, http.MethodDelete, "/v1/projects/"+created.Ref, token, ""); rec.Code != http.StatusOK {
		t.Fatalf("DELETE = %d: %s", rec.Code, rec.Body.String())
	}
	if code, body := addDomain(t, handler, created.Ref, token, "other.example.com"); code != http.StatusConflict {
		t.Errorf("an add on a deleting project answered %d %s, want 409", code, body)
	}
}

// The reconciler keeps the cluster in line with the store: an Ingress that went
// missing comes back, and a deleted project's domains leave the cluster.
func TestReconcilerKeepsTheDomainsInLineWithTheStore(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	kept := healthyProjectWithToken(t, handler, s, token, org.Slug, "kept")
	gone := healthyProjectWithToken(t, handler, s, token, org.Slug, "gone")
	for ref, host := range map[string]string{kept.Ref: "kept.example.com", gone.Ref: "gone.example.com"} {
		if code, body := addDomain(t, handler, ref, token, host); code != http.StatusCreated {
			t.Fatalf("add %s answered %d: %s", host, code, body)
		}
	}
	ctx := context.Background()
	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0))

	// Someone deletes every Ingress by hand.
	fake.mu.Lock()
	fake.domains = map[string]string{}
	fake.mu.Unlock()
	r.reconcile(ctx)
	if got := fake.syncedDomains(); len(got) != 2 {
		t.Fatalf("the cluster after a pass = %v, want both domains back", got)
	}

	if rec := do(t, handler, http.MethodDelete, "/v1/projects/"+gone.Ref, token, ""); rec.Code != http.StatusOK {
		t.Fatalf("DELETE the project answered %d: %s", rec.Code, rec.Body.String())
	}
	r.reconcile(ctx)
	got := fake.syncedDomains()
	if _, ok := got["gone.example.com"]; ok || got["kept.example.com"] != kept.Ref {
		t.Errorf("the cluster after the project's deletion = %v, want kept.example.com only", got)
	}
	if _, err := s.SiteDomainProject(ctx, "gone.example.com"); err == nil {
		t.Error("the deleted project's domain is still in the store")
	}
}

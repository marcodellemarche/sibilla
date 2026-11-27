package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestDomainsAddListAndRemove(t *testing.T) {
	h := newSiteHarness(t)

	if code := h.run("domains", "--project", testProjectRef); code != exitOK {
		t.Fatalf("list exited %d: %s", code, h.stderr())
	}
	if !strings.Contains(h.stdout(), "notes has no custom domain") {
		t.Errorf("an empty list printed %q", h.stdout())
	}
	h.out.Reset()

	if code := h.run("domains", "add", "app.example.com", "--project", "notes"); code != exitOK {
		t.Fatalf("add exited %d: %s", code, h.stderr())
	}
	output := h.stdout() + h.stderr()
	for _, want := range []string{"app.example.com is a domain of notes (" + testProjectRef + ")", "CNAME record from app.example.com to " + testProjectRef + ".site.sibilla.localhost"} {
		if !strings.Contains(output, want) {
			t.Errorf("add printed %q, want %q in it", output, want)
		}
	}
	h.out.Reset()
	h.errOut.Reset()

	if code := h.run("domains", "--project", testProjectRef); code != exitOK {
		t.Fatalf("list exited %d: %s", code, h.stderr())
	}
	for _, want := range []string{"HOST", "app.example.com", "waiting", "CNAME " + testProjectRef + ".site.sibilla.localhost", "app.example.com: waiting for the certificate"} {
		if !strings.Contains(h.stdout(), want) {
			t.Errorf("the list is %q, want %q in it", h.stdout(), want)
		}
	}
	h.out.Reset()

	if code := h.run("domains", "remove", "app.example.com", "--project", testProjectRef); code != exitOK {
		t.Fatalf("remove exited %d: %s", code, h.stderr())
	}
	if !strings.Contains(h.stdout()+h.stderr(), "app.example.com is not a domain of notes") {
		t.Errorf("remove printed %q", h.stdout()+h.stderr())
	}
	h.errOut.Reset()
	if code := h.run("domains", "remove", "app.example.com", "--project", testProjectRef); code != exitFailure {
		t.Fatalf("a second remove exited %d, want 1", code)
	}
	if !strings.Contains(h.stderr(), "is not a domain of this project") {
		t.Errorf("the refusal is not shown: %s", h.stderr())
	}
}

func TestDomainsUnderJSON(t *testing.T) {
	h := newSiteHarness(t)
	if code := h.run("domains", "add", "app.example.com", "--project", testProjectRef, "--json"); code != exitOK {
		t.Fatalf("add exited %d: %s", code, h.stderr())
	}
	var added struct {
		Project struct{ Name, Ref string }   `json:"project"`
		Host    string                       `json:"host"`
		State   string                       `json:"state"`
		DNS     struct{ Type, Value string } `json:"dns"`
	}
	if err := json.Unmarshal([]byte(h.stdout()), &added); err != nil {
		t.Fatalf("add printed %q, not one document: %v", h.stdout(), err)
	}
	if added.Host != "app.example.com" || added.Project.Ref != testProjectRef || added.State != "waiting" || added.DNS.Type != "CNAME" {
		t.Errorf("added = %+v", added)
	}
	h.out.Reset()

	if code := h.run("domains", "--project", testProjectRef, "--json"); code != exitOK {
		t.Fatalf("list exited %d: %s", code, h.stderr())
	}
	var listed struct {
		Domains []struct{ Host string } `json:"domains"`
	}
	if err := json.Unmarshal([]byte(h.stdout()), &listed); err != nil || len(listed.Domains) != 1 {
		t.Errorf("the list printed %q (%v), want one domain", h.stdout(), err)
	}
}

func TestDomainsWrongUsage(t *testing.T) {
	h := newSiteHarness(t)
	for _, args := range [][]string{
		{"domains", "add"},
		{"domains", "remove"},
		{"domains", "app.example.com"},
		{"domains", "delete", "app.example.com"},
		{"domains", "add", "a.example.com", "b.example.com"},
		{"domains", "--force"},
	} {
		if code := h.run(args...); code != exitUsage {
			t.Errorf("%v exited %d, want 2", args, code)
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, request := range h.requests {
		if strings.Contains(request.path, "/domains") {
			t.Errorf("wrong usage sent %s %s", request.method, request.path)
		}
	}
}

func TestDomainsShowsThePlatformsRefusal(t *testing.T) {
	h := newSiteHarness(t)
	h.refusals["POST /platform/projects/"+testProjectRef+"/site/domains"] =
		siteRefusal{status: http.StatusConflict, message: "this platform has no certificate issuer"}
	if code := h.run("domains", "add", "app.example.com", "--project", testProjectRef); code != exitFailure {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(h.stderr(), "no certificate issuer") {
		t.Errorf("the refusal is not shown: %s", h.stderr())
	}
}

func TestDomainsHelpIsOurs(t *testing.T) {
	h := newSiteHarness(t)
	if code := h.run("domains", "--help"); code != exitOK {
		t.Fatalf("exit = %d", code)
	}
	if !strings.Contains(h.stdout(), "sibilla domains add <host>") {
		t.Errorf("the help is %q", h.stdout())
	}
}

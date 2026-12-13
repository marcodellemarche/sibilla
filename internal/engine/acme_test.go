package engine

import (
	"os"
	"strconv"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// The redirect on port 80 beats every Ingress, a stack's lifted one too, and
// loses only to the ACME solver, so a CDN never sees the challenge on HTTPS.
func TestOnlyTheACMESolverBeatsThePort80Redirect(t *testing.T) {
	redirect := redirectPriority(t)
	solver := solverPriority(t)

	// Helm prints a number of a million or more as 1e+06, and Traefik refuses it.
	if redirect <= 0 || redirect >= 1_000_000 {
		t.Errorf("the redirect's priority is %d, want between 1 and 999999", redirect)
	}
	for _, stack := range []string{fencedPriority, liftedPriority} {
		value, err := strconv.Atoi(stack)
		if err != nil {
			t.Fatal(err)
		}
		if value >= redirect {
			t.Errorf("a stack's Ingress at priority %d beats the redirect at %d", value, redirect)
		}
	}
	if solver <= redirect {
		t.Errorf("the solver's priority %d does not beat the redirect's %d", solver, redirect)
	}
}

func redirectPriority(t *testing.T) int {
	t.Helper()
	body, err := os.ReadFile("../../deploy/https.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, document := range strings.Split(string(body), "\n---\n") {
		var config struct {
			Kind string `json:"kind"`
			Spec struct {
				ValuesContent string `json:"valuesContent"`
			} `json:"spec"`
		}
		if err := yaml.Unmarshal([]byte(document), &config); err != nil {
			t.Fatalf("parse https.yaml: %v", err)
		}
		if config.Kind != "HelmChartConfig" {
			continue
		}
		var values struct {
			Ports struct {
				Web struct {
					HTTP struct {
						Redirections struct {
							EntryPoint struct {
								To       string `json:"to"`
								Priority int    `json:"priority"`
							} `json:"entryPoint"`
						} `json:"redirections"`
					} `json:"http"`
				} `json:"web"`
			} `json:"ports"`
		}
		if err := yaml.Unmarshal([]byte(config.Spec.ValuesContent), &values); err != nil {
			t.Fatalf("parse Traefik's values in https.yaml: %v", err)
		}
		redirect := values.Ports.Web.HTTP.Redirections.EntryPoint
		if redirect.To != "websecure" {
			t.Fatalf("port 80 redirects to %q, want websecure", redirect.To)
		}
		return redirect.Priority
	}
	t.Fatal("https.yaml has no HelmChartConfig")
	return 0
}

func solverPriority(t *testing.T) int {
	t.Helper()
	body, err := os.ReadFile("../../deploy/letsencrypt.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var issuer struct {
		Spec struct {
			ACME struct {
				Solvers []struct {
					HTTP01 struct {
						Ingress struct {
							IngressTemplate struct {
								Metadata struct {
									Annotations map[string]string `json:"annotations"`
								} `json:"metadata"`
							} `json:"ingressTemplate"`
						} `json:"ingress"`
					} `json:"http01"`
				} `json:"solvers"`
			} `json:"acme"`
		} `json:"spec"`
	}
	if err := yaml.Unmarshal(body, &issuer); err != nil {
		t.Fatalf("parse letsencrypt.yaml: %v", err)
	}
	if len(issuer.Spec.ACME.Solvers) != 1 {
		t.Fatalf("letsencrypt.yaml has %d solvers, want 1", len(issuer.Spec.ACME.Solvers))
	}
	annotation := issuer.Spec.ACME.Solvers[0].HTTP01.Ingress.IngressTemplate.Metadata.Annotations[ingressPriority]
	value, err := strconv.Atoi(annotation)
	if err != nil {
		t.Fatalf("the solver's Ingress priority is %q: %v", annotation, err)
	}
	return value
}

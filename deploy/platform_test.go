package deploy_test

// The strategy of the platform's Deployments, which is what an upgrade leans on:
// the API is replaced and never rolled, and a project's sites never go dark.

import (
	"os"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

type manifest struct {
	Kind     string `json:"kind"`
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Spec struct {
		Replicas int `json:"replicas"`
		Strategy struct {
			Type          string `json:"type"`
			RollingUpdate *struct {
				MaxUnavailable any `json:"maxUnavailable"`
				MaxSurge       any `json:"maxSurge"`
			} `json:"rollingUpdate"`
		} `json:"strategy"`
	} `json:"spec"`
}

// deployments reads deploy/platform.yaml, which is what both a fresh install and
// an upgrade apply.
func deployments(t *testing.T) map[string]manifest {
	t.Helper()
	body, err := os.ReadFile("platform.yaml")
	if err != nil {
		t.Fatalf("read platform.yaml: %v", err)
	}
	found := map[string]manifest{}
	for _, document := range strings.Split(string(body), "\n---\n") {
		var parsed manifest
		if err := yaml.Unmarshal([]byte(document), &parsed); err != nil {
			t.Fatalf("parse a document of platform.yaml: %v\n%s", err, document)
		}
		if parsed.Kind == "Deployment" {
			found[parsed.Metadata.Name] = parsed
		}
	}
	return found
}

// Two APIs at once are two reconcilers, and both would run Helm on the same
// project: the API is Recreate. The rollingUpdate: null is what lets the change
// land on a Deployment the API server has already defaulted it onto.
func TestTheAPIReplacesItselfAndNeverRolls(t *testing.T) {
	api, ok := deployments(t)["sibilla-api"]
	if !ok {
		t.Fatal("platform.yaml has no sibilla-api Deployment")
	}
	if api.Spec.Strategy.Type != "Recreate" {
		t.Errorf("sibilla-api is %q, want Recreate", api.Spec.Strategy.Type)
	}
	if api.Spec.Strategy.RollingUpdate != nil {
		t.Errorf("sibilla-api still carries a rollingUpdate, which a live Deployment cannot drop: %+v",
			api.Spec.Strategy.RollingUpdate)
	}
}

// A site must answer all through an upgrade, and an upgrade changes the sites
// server's image: the pod that goes is replaced before it is taken away.
func TestTheSitesServerIsSurgedNotReplaced(t *testing.T) {
	sites, ok := deployments(t)["sibilla-sites"]
	if !ok {
		t.Fatal("platform.yaml has no sibilla-sites Deployment")
	}
	if sites.Spec.Strategy.Type != "RollingUpdate" {
		t.Fatalf("sibilla-sites is %q, want RollingUpdate", sites.Spec.Strategy.Type)
	}
	if sites.Spec.Strategy.RollingUpdate == nil {
		t.Fatal("sibilla-sites has no rollingUpdate, so a pod would be taken away before another is up")
	}
	if got := sites.Spec.Strategy.RollingUpdate.MaxUnavailable; got != float64(0) {
		t.Errorf("sibilla-sites may take %v pods away at once, want none", got)
	}
	if got := sites.Spec.Strategy.RollingUpdate.MaxSurge; got != float64(1) {
		t.Errorf("sibilla-sites surges %v pods, want one", got)
	}
}

// The image is distroless: no shell and no sleep, so a preStop that ran one
// would fail at once and the pod would go before the ingress dropped it. The
// kubelet waits instead, which needs nothing from the image.
func TestTheSitesPauseIsTheKubeletsOwn(t *testing.T) {
	body, err := os.ReadFile("platform.yaml")
	if err != nil {
		t.Fatalf("read platform.yaml: %v", err)
	}
	start := strings.Index(string(body), "        - name: sites\n")
	if start < 0 {
		t.Fatal("platform.yaml has no sites container")
	}
	block := string(body)[start:]
	if end := strings.Index(block, "          ports:"); end > 0 {
		block = block[:end]
	}
	for _, want := range []string{"preStop:", "sleep:", "seconds: 5"} {
		if !strings.Contains(block, want) {
			t.Errorf("the sites container has no %s:\n%s", want, block)
		}
	}
	if strings.Contains(block, "exec:") {
		t.Errorf("the sites container runs a command at preStop, and the image has none to run:\n%s", block)
	}
}

// The app role writes the app's own objects and makes no pod itself: the
// Deployment controller does, under Pod Security, so a pod spec the policy has
// not seen never gets in.
func TestTheAppRoleMakesNoPod(t *testing.T) {
	body, err := os.ReadFile("platform.yaml")
	if err != nil {
		t.Fatalf("read platform.yaml: %v", err)
	}
	type rule struct {
		Resources []string `json:"resources"`
		Verbs     []string `json:"verbs"`
	}
	var role struct {
		Kind     string `json:"kind"`
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
		Rules []rule `json:"rules"`
	}
	found := false
	for _, document := range strings.Split(string(body), "\n---\n") {
		if err := yaml.Unmarshal([]byte(document), &role); err != nil {
			t.Fatalf("parse a document of platform.yaml: %v", err)
		}
		if role.Kind != "ClusterRole" || role.Metadata.Name != "sibilla-app" {
			continue
		}
		found = true
		for _, rule := range role.Rules {
			for _, resource := range rule.Resources {
				for _, verb := range rule.Verbs {
					if verb == "*" || resource == "*" || (resource == "pods" && verb != "get" && verb != "list" && verb != "watch") {
						t.Errorf("sibilla-app may %s %s", verb, resource)
					}
				}
			}
		}
	}
	if !found {
		t.Fatal("platform.yaml has no sibilla-app ClusterRole")
	}
}

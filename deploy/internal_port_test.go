package deploy_test

import (
	"os"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// The API's internal port serves a project's mail templates with no
// credentials, so no Ingress may lead to it.
func TestNoIngressReachesTheInternalPort(t *testing.T) {
	body, err := os.ReadFile("platform.yaml")
	if err != nil {
		t.Fatalf("read platform.yaml: %v", err)
	}
	var ingresses int
	for _, document := range strings.Split(string(body), "\n---\n") {
		var parsed struct {
			Kind string `json:"kind"`
			Spec struct {
				Rules []struct {
					HTTP struct {
						Paths []struct {
							Backend struct {
								Service struct {
									Port struct {
										Number int    `json:"number"`
										Name   string `json:"name"`
									} `json:"port"`
								} `json:"service"`
							} `json:"backend"`
						} `json:"paths"`
					} `json:"http"`
				} `json:"rules"`
			} `json:"spec"`
		}
		if err := yaml.Unmarshal([]byte(document), &parsed); err != nil {
			t.Fatalf("parse a document of platform.yaml: %v", err)
		}
		if parsed.Kind != "Ingress" {
			continue
		}
		ingresses++
		for _, rule := range parsed.Spec.Rules {
			for _, path := range rule.HTTP.Paths {
				port := path.Backend.Service.Port
				if port.Number == 8081 || port.Name == "internal" {
					t.Errorf("an Ingress leads to the internal port: %+v", port)
				}
			}
		}
	}
	if ingresses == 0 {
		t.Fatal("platform.yaml has no Ingress: the test reads nothing")
	}
	if !strings.Contains(string(body), "containerPort: 8081") {
		t.Error("the API does not name the internal port 8081")
	}
}

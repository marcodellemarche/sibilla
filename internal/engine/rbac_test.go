package engine

import (
	"testing"

	rbacv1 "k8s.io/api/rbac/v1"
)

func TestProjectNamespace(t *testing.T) {
	ref := "abcdefghijklmnopqrst"
	namespace := ProjectNamespace(ref)

	if namespace.Name != ref {
		t.Errorf("the namespace is %q, want %q", namespace.Name, ref)
	}
	if got := namespace.Labels[ProjectNamespaceLabel]; got != "true" {
		t.Errorf("label %s = %q, want true", ProjectNamespaceLabel, got)
	}
}

func TestProjectRoleBinding(t *testing.T) {
	config := Config{
		ProjectDomain:           "sibilla.localhost",
		PublicURLScheme:         "http",
		IngressClass:            "traefik",
		ServiceAccountName:      "sibilla-api",
		ServiceAccountNamespace: "sibilla-system",
	}
	ref := "abcdefghijklmnopqrst"
	binding := ProjectRoleBinding(config, ref)

	if binding.Namespace != ref || binding.Name != ref+"-engine" {
		t.Fatalf("the binding is %s/%s, want %s/%s-engine", binding.Namespace, binding.Name, ref, ref)
	}
	if binding.RoleRef.Kind != "ClusterRole" || binding.RoleRef.Name != "sibilla-project" {
		t.Errorf("roleRef = %s %s, want ClusterRole sibilla-project", binding.RoleRef.Kind, binding.RoleRef.Name)
	}
	if len(binding.Subjects) != 1 {
		t.Fatalf("subjects = %v, want exactly one", binding.Subjects)
	}
	subject := binding.Subjects[0]
	if subject.Kind != rbacv1.ServiceAccountKind || subject.Name != "sibilla-api" || subject.Namespace != "sibilla-system" {
		t.Errorf("subject = %s %s/%s, want ServiceAccount sibilla-api/sibilla-system", subject.Kind, subject.Namespace, subject.Name)
	}
}

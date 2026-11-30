package deploy_test

import (
	"os"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"

	"sibilla/internal/backup"
	"sibilla/internal/engine"
)

type statefulSet struct {
	Kind     string `json:"kind"`
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Spec struct {
		Template struct {
			Spec corev1.PodSpec `json:"spec"`
		} `json:"template"`
	} `json:"spec"`
}

// platformDatabase reads the sibilla-db StatefulSet, with the backups' lines
// or without them, as scripts/manifests.sh renders it.
func platformDatabase(t *testing.T, backups bool) corev1.PodSpec {
	t.Helper()
	body, err := os.ReadFile("platform.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	inside := false
	for _, line := range strings.Split(string(body), "\n") {
		switch strings.TrimSpace(line) {
		case "# backups:begin":
			inside = true
			continue
		case "# backups:end":
			inside = false
			continue
		}
		if !inside || backups {
			kept = append(kept, line)
		}
	}
	for _, document := range strings.Split(strings.Join(kept, "\n"), "\n---\n") {
		var parsed statefulSet
		if err := yaml.Unmarshal([]byte(document), &parsed); err != nil {
			t.Fatalf("parse a document of platform.yaml: %v\n%s", err, document)
		}
		if parsed.Kind == "StatefulSet" && parsed.Metadata.Name == "sibilla-db" {
			return parsed.Spec.Template.Spec
		}
	}
	t.Fatal("platform.yaml has no sibilla-db StatefulSet")
	return corev1.PodSpec{}
}

// The platform database archives the way a project's does, and its sidecar
// runs as the stock image's postgres, the user the restore and the spool use.
func TestThePlatformDatabaseArchivesLikeAProject(t *testing.T) {
	pod := platformDatabase(t, true)
	if len(pod.Containers) != 2 || pod.Containers[0].Name != "postgres" || pod.Containers[1].Name != "backup" {
		t.Fatalf("containers %+v", pod.Containers)
	}
	args := strings.Join(pod.Containers[0].Args, " ")
	for _, want := range []string{"archive_mode=on", "archive_timeout=60s", engine.ArchiveCommand} {
		if !strings.Contains(args, want) {
			t.Errorf("postgres runs with %q, without %q", args, want)
		}
	}
	sidecar := pod.Containers[1]
	if sidecar.SecurityContext == nil || *sidecar.SecurityContext.RunAsUser != backup.PlatformUID || *sidecar.SecurityContext.RunAsGroup != backup.PlatformGID {
		t.Errorf("the sidecar runs as %+v", sidecar.SecurityContext)
	}
	if len(sidecar.Args) != 1 || sidecar.Args[0] != "platform-sidecar" {
		t.Errorf("the sidecar runs %v", sidecar.Args)
	}
	if len(pod.InitContainers) != 1 || pod.InitContainers[0].Args[0] != "platform-prepare" {
		t.Errorf("init containers %+v", pod.InitContainers)
	}
}

func TestWithoutBackupsThePlatformDatabaseIsTheStockOne(t *testing.T) {
	pod := platformDatabase(t, false)
	if len(pod.Containers) != 1 || len(pod.InitContainers) != 0 || len(pod.Volumes) != 0 {
		t.Fatalf("without backups: %+v", pod)
	}
	if len(pod.Containers[0].Args) != 0 || len(pod.Containers[0].VolumeMounts) != 1 {
		t.Fatalf("without backups postgres runs %v with %+v", pod.Containers[0].Args, pod.Containers[0].VolumeMounts)
	}
}

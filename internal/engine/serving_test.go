package engine

import (
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestNotServing(t *testing.T) {
	database := componentState{name: "singledatabases/db", generation: 3, observed: 3, ready: true, hasReady: true}
	postgres := workloadState{name: "statefulset/postgres", generation: 2, observedGeneration: 2,
		replicas: 1, updated: 1, ready: 1, total: 1, revision: "postgres-b", updateRevision: "postgres-b"}
	rest := workloadState{name: "deployment/rest", generation: 4, observedGeneration: 4, replicas: 1, updated: 1, ready: 1, total: 1}

	tests := []struct {
		name       string
		components []componentState
		workloads  []workloadState
		want       string
	}{
		{"everything rolled out and ready", []componentState{database}, []workloadState{postgres, rest}, ""},
		{"the operator has not acted on Helm's change yet",
			[]componentState{with(database, func(c *componentState) { c.generation = 4 })}, []workloadState{postgres, rest},
			"has not acted"},
		{"a resource whose Ready condition is not there yet",
			[]componentState{with(database, func(c *componentState) { c.hasReady = false })}, nil, "no Ready condition"},
		{"a resource that is not Ready",
			[]componentState{with(database, func(c *componentState) { c.ready = false })}, nil, "is not Ready"},
		{"a StatefulSet that has not seen its new template",
			nil, []workloadState{with(postgres, func(w *workloadState) { w.generation = 3 })}, "has not seen"},
		{"a StatefulSet whose pod is still the old revision",
			nil, []workloadState{with(postgres, func(w *workloadState) { w.revision = "postgres-a" })}, "rolling out"},
		{"a Deployment that still runs an old pod next to the new one",
			nil, []workloadState{with(rest, func(w *workloadState) { w.total = 2 })}, "rolling out"},
		{"a pod that is not ready",
			nil, []workloadState{with(postgres, func(w *workloadState) { w.ready = 0 })}, "is not ready"},
	}
	for _, test := range tests {
		got := notServing(test.components, test.workloads)
		if test.want == "" && got != "" {
			t.Errorf("%s: not serving, %q", test.name, got)
		}
		if test.want != "" && !strings.Contains(got, test.want) {
			t.Errorf("%s: %q, want a reason with %q", test.name, got, test.want)
		}
	}
}

func with[T any](value T, change func(*T)) T {
	change(&value)
	return value
}

// The operator writes the generation it acted on into the Ready condition,
// which is what tells a change it has not seen yet from one it rolled out.
func TestComponentOfReadsTheObservedGeneration(t *testing.T) {
	item := unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "db", "generation": int64(5)},
		"status": map[string]any{"conditions": []any{
			map[string]any{"type": "Progressing", "status": "False"},
			map[string]any{"type": "Ready", "status": "True", "observedGeneration": int64(4)},
		}},
	}}
	got := componentOf("singledatabases", item)
	want := componentState{name: "singledatabases/db", generation: 5, observed: 4, ready: true, hasReady: true}
	if got != want {
		t.Errorf("componentOf = %+v, want %+v", got, want)
	}
}

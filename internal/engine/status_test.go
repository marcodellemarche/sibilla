package engine

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
)

func TestEvaluate(t *testing.T) {
	readyPod := podState{name: "rest", phase: corev1.PodRunning, ready: true}
	startingPod := podState{name: "auth", phase: corev1.PodRunning}
	doneJob := podState{name: "sync-jwt", phase: corev1.PodSucceeded}
	brokenPod := podState{name: "postgres-0", phase: corev1.PodFailed}

	tests := []struct {
		name string
		obs  observation
		want State
	}{
		{
			name: "no release is not found, whatever else the cluster says",
			obs:  observation{hasRelease: false, pods: []podState{readyPod}},
			want: StateNotFound,
		},
		{
			name: "the condition is not there yet",
			obs:  observation{hasRelease: true, pods: []podState{readyPod}},
			want: StateCreating,
		},
		{
			name: "the condition says no",
			obs:  observation{hasRelease: true, conditionOk: true, conditionWhy: "DatabaseNotReady", pods: []podState{readyPod}},
			want: StateCreating,
		},
		{
			name: "the condition says no for a reason that failed",
			obs:  observation{hasRelease: true, conditionOk: true, conditionWhy: "DatabaseResolutionFailed", pods: []podState{readyPod}},
			want: StateFailed,
		},
		{
			name: "ready condition but no pods",
			obs:  observation{hasRelease: true, condition: true, conditionOk: true, conditionWhy: "ReconcileSucceeded"},
			want: StateCreating,
		},
		{
			name: "ready condition, one pod still starting",
			obs:  observation{hasRelease: true, condition: true, conditionOk: true, conditionWhy: "ReconcileSucceeded", pods: []podState{readyPod, startingPod}},
			want: StateCreating,
		},
		{
			name: "ready condition and every pod ready, the job pod counted out",
			obs:  observation{hasRelease: true, condition: true, conditionOk: true, conditionWhy: "ReconcileSucceeded", pods: []podState{readyPod, doneJob}},
			want: StateReady,
		},
		{
			name: "a failed pod is a failure even before the condition says so",
			obs:  observation{hasRelease: true, pods: []podState{readyPod, brokenPod}},
			want: StateFailed,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := evaluate(test.obs)
			if got.State != test.want {
				t.Errorf("evaluate = %s (%s), want %s", got.State, got.Reason, test.want)
			}
			if got.Reason == "" {
				t.Error("evaluate returned an empty reason")
			}
		})
	}
}

func TestReadyCondition(t *testing.T) {
	object := map[string]any{
		"status": map[string]any{
			"conditions": []any{
				map[string]any{"type": "Reconciling", "status": "False"},
				map[string]any{"type": "Ready", "status": "True", "reason": "ReconcileSucceeded"},
			},
		},
	}

	ready, ok, reason := readyCondition(object)
	if !ready || !ok || reason != "ReconcileSucceeded" {
		t.Errorf("readyCondition = %v, %v, %q", ready, ok, reason)
	}

	empty := map[string]any{"status": map[string]any{}}
	if _, ok, _ := readyCondition(empty); ok {
		t.Error("readyCondition found a condition where there is none")
	}
}

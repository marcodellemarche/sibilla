package engine

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
)

func TestEvaluate(t *testing.T) {
	readyPod := podState{name: "rest", phase: corev1.PodRunning, ready: true}
	startingPod := podState{name: "auth", phase: corev1.PodRunning}
	doneJobPod := podState{name: "sync-jwt-abc", phase: corev1.PodSucceeded, ownedByJob: true}
	// A Job pod that failed before a successful retry stays Failed, which says
	// nothing about the project.
	retriedJobPod := podState{name: "sync-jwt-def", phase: corev1.PodFailed, ownedByJob: true}
	brokenPod := podState{name: "postgres-0", phase: corev1.PodFailed}
	brokenJob := jobState{name: "sync-jwt", failed: true}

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
			obs:  observation{hasRelease: true, condition: true, conditionOk: true, conditionWhy: "ReconcileSucceeded", pods: []podState{readyPod, doneJobPod}},
			want: StateReady,
		},
		{
			name: "a job pod that failed before a retry does not fail the project",
			obs:  observation{hasRelease: true, condition: true, conditionOk: true, conditionWhy: "ReconcileSucceeded", pods: []podState{readyPod, retriedJobPod}, jobs: []jobState{{name: "sync-jwt"}}},
			want: StateReady,
		},
		{
			name: "a job pod that failed before a retry does not fail a project still coming up",
			obs:  observation{hasRelease: true, pods: []podState{readyPod, retriedJobPod}},
			want: StateCreating,
		},
		{
			name: "a failed pod of the project's own is a failure even before the condition says so",
			obs:  observation{hasRelease: true, pods: []podState{readyPod, brokenPod}},
			want: StateFailed,
		},
		{
			name: "a job that gave up fails the project",
			obs:  observation{hasRelease: true, pods: []podState{readyPod, retriedJobPod}, jobs: []jobState{brokenJob}},
			want: StateFailed,
		},
		{
			name: "a job that gave up fails the project even under a Ready condition",
			obs:  observation{hasRelease: true, condition: true, conditionOk: true, conditionWhy: "ReconcileSucceeded", pods: []podState{readyPod}, jobs: []jobState{brokenJob}},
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

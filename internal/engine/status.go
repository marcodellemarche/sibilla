package engine

import (
	"context"
	"fmt"
	"strings"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// State is where a project is.
type State string

const (
	// StateNotFound is a project without a release: it was never created or it
	// is gone.
	StateNotFound State = "NotFound"
	// StateCreating is a project the operator has not brought up yet.
	StateCreating State = "Creating"
	// StateReady is a project whose condition is Ready and whose pods are all
	// Ready.
	StateReady State = "Ready"
	// StateFailed is a project that will not become ready without help: a
	// failed Job, a failed pod of its own, or an operator condition whose
	// reason says it failed.
	StateFailed State = "Failed"
)

// Status is a project's state with a short reason that says how it got there.
type Status struct {
	State  State
	Reason string
}

// podState is one pod as the readiness rule sees it. A pod a Job owns says
// nothing on its own: the operator's Jobs retry, and a pod that failed before
// a successful retry stays Failed until the Job is cleaned up.
type podState struct {
	name       string
	phase      corev1.PodPhase
	ready      bool
	ownedByJob bool
}

// jobState is one Job as the readiness rule sees it.
type jobState struct {
	name   string
	failed bool
}

// observation is what the readiness rule decides from: the release, the
// Project resource's Ready condition, and the project's pods and Jobs.
type observation struct {
	hasRelease bool
	// condition is the Ready condition of the Project resource. ok is false
	// when the resource or its condition is not there yet.
	condition    bool
	conditionOk  bool
	conditionWhy string
	pods         []podState
	jobs         []jobState
}

// evaluate is the readiness rule, kept apart from the cluster so it can be
// tested on its own.
func evaluate(obs observation) Status {
	if !obs.hasRelease {
		return Status{State: StateNotFound, Reason: "no release"}
	}

	if failed := firstFailedJob(obs.jobs); failed != nil {
		return Status{State: StateFailed, Reason: fmt.Sprintf("job %s failed", failed.name)}
	}
	if failed := firstFailedPod(obs.pods); failed != nil {
		return Status{State: StateFailed, Reason: fmt.Sprintf("pod %s %s", failed.name, failed.phase)}
	}

	// The operator's only signal to tell a failed condition from a waiting one
	// is the reason: the failures end in Failed.
	if obs.conditionOk && !obs.condition && strings.HasSuffix(obs.conditionWhy, "Failed") {
		return Status{State: StateFailed, Reason: obs.conditionWhy}
	}

	if !obs.conditionOk {
		return Status{State: StateCreating, Reason: "waiting for the operator's Project condition"}
	}
	if !obs.condition {
		reason := obs.conditionWhy
		if reason == "" {
			reason = "the operator's Project condition is not Ready"
		}
		return Status{State: StateCreating, Reason: reason}
	}

	if len(obs.pods) == 0 {
		return Status{State: StateCreating, Reason: "no pods yet"}
	}
	for _, pod := range obs.pods {
		if pod.phase == corev1.PodSucceeded || pod.ownedByJob {
			continue
		}
		if !pod.ready {
			return Status{State: StateCreating, Reason: fmt.Sprintf("pod %s is not ready", pod.name)}
		}
	}
	return Status{State: StateReady, Reason: "ready"}
}

// firstFailedJob returns the first Job that has given up.
func firstFailedJob(jobs []jobState) *jobState {
	for i := range jobs {
		if jobs[i].failed {
			return &jobs[i]
		}
	}
	return nil
}

// firstFailedPod returns the first pod that will not recover on its own. Pods
// a Job owns are left to the Job.
func firstFailedPod(pods []podState) *podState {
	for i := range pods {
		if pods[i].phase == corev1.PodFailed && !pods[i].ownedByJob {
			return &pods[i]
		}
	}
	return nil
}

// Status reads the project's state from the cluster.
func (e *Engine) Status(ctx context.Context, ref string) (Status, error) {
	if err := ValidateRef(ref); err != nil {
		return Status{}, err
	}

	last, err := e.lastReleaseStatus(ctx, ref)
	if err != nil {
		return Status{}, err
	}
	hasRelease := last != ""
	obs := observation{hasRelease: hasRelease}
	if !hasRelease {
		return evaluate(obs), nil
	}

	project, err := e.dynamic.Resource(projectResource).Namespace(ref).Get(ctx, e.projectName(ref), metav1.GetOptions{})
	switch {
	case err == nil:
		obs.condition, obs.conditionOk, obs.conditionWhy = readyCondition(project.Object)
	case apierrors.IsNotFound(err):
	default:
		return Status{}, fmt.Errorf("engine: read the Project resource of %s: %w", ref, err)
	}

	jobs, err := e.clientset.BatchV1().Jobs(ref).List(ctx, metav1.ListOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return Status{}, fmt.Errorf("engine: list the jobs of %s: %w", ref, err)
	}
	if err == nil {
		for _, job := range jobs.Items {
			obs.jobs = append(obs.jobs, jobState{name: job.Name, failed: jobFailed(job)})
		}
	}

	pods, err := e.clientset.CoreV1().Pods(ref).List(ctx, metav1.ListOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return Status{}, fmt.Errorf("engine: list the pods of %s: %w", ref, err)
	}
	if err == nil {
		for _, pod := range pods.Items {
			obs.pods = append(obs.pods, podState{
				name:       pod.Name,
				phase:      pod.Status.Phase,
				ready:      podReady(pod),
				ownedByJob: ownedByJob(pod),
			})
		}
	}

	return evaluate(obs), nil
}

// readyCondition pulls status.conditions[type=Ready] out of an unstructured
// custom resource.
func readyCondition(object map[string]any) (ready bool, ok bool, reason string) {
	status, _ := object["status"].(map[string]any)
	conditions, _ := status["conditions"].([]any)
	for _, entry := range conditions {
		condition, _ := entry.(map[string]any)
		if condition["type"] != "Ready" {
			continue
		}
		reason, _ = condition["reason"].(string)
		return condition["status"] == "True", true, reason
	}
	return false, false, ""
}

// jobFailed is the Job Failed condition, which Kubernetes sets once the Job
// has used up its backoffLimit. The operator's Jobs set it to 3, so one failed
// pod is a retry, not a failed project.
func jobFailed(job batchv1.Job) bool {
	for _, condition := range job.Status.Conditions {
		if condition.Type == batchv1.JobFailed {
			return condition.Status == corev1.ConditionTrue
		}
	}
	return false
}

// ownedByJob tells whether a Job runs this pod.
func ownedByJob(pod corev1.Pod) bool {
	for _, owner := range pod.OwnerReferences {
		if owner.Kind == "Job" {
			return true
		}
	}
	return false
}

// podReady is the Pod Ready condition, which is what the env scripts read too.
func podReady(pod corev1.Pod) bool {
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady {
			return condition.Status == corev1.ConditionTrue
		}
	}
	return false
}

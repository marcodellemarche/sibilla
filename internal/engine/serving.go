package engine

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// componentResources are the operator's resources a project's chart renders.
// Helm is done with a move once it has written them; the operator rolls the pods
// after that.
var componentResources = func() []schema.GroupVersionResource {
	names := []string{"projects", "singledatabases", "analytics", "auths", "edgeruntimes", "envoys", "metas",
		"realtimes", "rests", "storages", "studios", "supavisors", "vectors"}
	resources := make([]schema.GroupVersionResource, 0, len(names))
	for _, name := range names {
		resources = append(resources, schema.GroupVersionResource{Group: "core.supabase.io", Version: "v1alpha1", Resource: name})
	}
	return resources
}()

// componentState is one operator resource as the serving rule sees it.
type componentState struct {
	name       string
	generation int64
	// observed is the generation the Ready condition was set for, zero when the
	// condition carries none.
	observed int64
	ready    bool
	hasReady bool
}

// workloadState is one Deployment or StatefulSet as the serving rule sees it.
type workloadState struct {
	name               string
	generation         int64
	observedGeneration int64
	replicas           int32
	updated            int32
	ready              int32
	// total counts the old pods too, which a Deployment keeps while it rolls.
	total int32
	// revision and updateRevision are a StatefulSet's; a Deployment leaves them
	// empty.
	revision       string
	updateRevision string
}

// notServing is the first reason a project is not serving yet, or "" once the
// operator has acted on the last change and every workload has rolled it out.
func notServing(components []componentState, workloads []workloadState) string {
	for _, c := range components {
		if !c.hasReady {
			return fmt.Sprintf("%s has no Ready condition yet", c.name)
		}
		if c.observed != 0 && c.observed < c.generation {
			return fmt.Sprintf("the operator has not acted on the change to %s yet", c.name)
		}
		if !c.ready {
			return fmt.Sprintf("%s is not Ready", c.name)
		}
	}
	for _, w := range workloads {
		switch {
		case w.observedGeneration < w.generation:
			return fmt.Sprintf("%s has not seen its change yet", w.name)
		case w.updated < w.replicas || w.total > w.updated:
			return fmt.Sprintf("%s is rolling out", w.name)
		case w.updateRevision != "" && w.revision != w.updateRevision:
			return fmt.Sprintf("%s is rolling out", w.name)
		case w.ready < w.replicas:
			return fmt.Sprintf("%s is not ready", w.name)
		}
	}
	return ""
}

// Serving says whether a project serves after a change: its workloads rolled it
// out, its pods are ready and its REST API answers through Envoy, so Postgres is up.
func (e *Engine) Serving(ctx context.Context, ref string) (bool, string, error) {
	if err := ValidateRef(ref); err != nil {
		return false, "", err
	}
	components, err := e.components(ctx, ref)
	if err != nil {
		return false, "", err
	}
	workloads, err := e.workloads(ctx, ref)
	if err != nil {
		return false, "", err
	}
	if reason := notServing(components, workloads); reason != "" {
		return false, reason, nil
	}
	status, err := e.Status(ctx, ref)
	if err != nil {
		return false, "", err
	}
	if status.State != StateReady {
		return false, status.Reason, nil
	}
	if reason := e.restAnswers(ctx, ref); reason != "" {
		return false, reason, nil
	}
	return true, "serving", nil
}

func (e *Engine) components(ctx context.Context, ref string) ([]componentState, error) {
	var components []componentState
	for _, resource := range componentResources {
		list, err := e.dynamic.Resource(resource).Namespace(ref).List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, fmt.Errorf("engine: list the %s of %s: %w", resource.Resource, ref, err)
		}
		for _, item := range list.Items {
			components = append(components, componentOf(resource.Resource, item))
		}
	}
	return components, nil
}

func componentOf(resource string, item unstructured.Unstructured) componentState {
	state := componentState{name: resource + "/" + item.GetName(), generation: item.GetGeneration()}
	conditions, _, _ := unstructured.NestedSlice(item.Object, "status", "conditions")
	for _, entry := range conditions {
		condition, _ := entry.(map[string]any)
		if condition["type"] != "Ready" {
			continue
		}
		state.hasReady = true
		state.ready = condition["status"] == "True"
		if observed, ok := condition["observedGeneration"].(int64); ok {
			state.observed = observed
		}
	}
	return state
}

func (e *Engine) workloads(ctx context.Context, ref string) ([]workloadState, error) {
	deployments, err := e.clientset.AppsV1().Deployments(ref).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("engine: list the deployments of %s: %w", ref, err)
	}
	statefulSets, err := e.clientset.AppsV1().StatefulSets(ref).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("engine: list the statefulsets of %s: %w", ref, err)
	}
	var workloads []workloadState
	for _, d := range deployments.Items {
		workloads = append(workloads, workloadState{
			name: "deployment/" + d.Name, generation: d.Generation, observedGeneration: d.Status.ObservedGeneration,
			replicas: wanted(d.Spec.Replicas), updated: d.Status.UpdatedReplicas, ready: d.Status.ReadyReplicas,
			total: d.Status.Replicas,
		})
	}
	for _, s := range statefulSets.Items {
		workloads = append(workloads, statefulSetState(s))
	}
	return workloads, nil
}

func statefulSetState(s appsv1.StatefulSet) workloadState {
	return workloadState{
		name: "statefulset/" + s.Name, generation: s.Generation, observedGeneration: s.Status.ObservedGeneration,
		replicas: wanted(s.Spec.Replicas), updated: s.Status.UpdatedReplicas, ready: s.Status.ReadyReplicas,
		total: s.Status.Replicas, revision: s.Status.CurrentRevision, updateRevision: s.Status.UpdateRevision,
	}
}

// wanted is the replicas a workload asks for: one when it does not say.
func wanted(replicas *int32) int32 {
	if replicas == nil {
		return 1
	}
	return *replicas
}

// restAnswers asks the project's REST API for its root through Envoy, the way
// a client does, and answers why it did not, or "". PostgREST answers 503 while
// it cannot reach Postgres, and so does Envoy while PostgREST is gone.
func (e *Engine) restAnswers(ctx context.Context, ref string) string {
	keys, err := e.Keys(ctx, ref)
	if err != nil {
		return fmt.Sprintf("the keys cannot be read: %v", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, e.EnvoyURL(ref)+"/rest/v1/", nil)
	if err != nil {
		return err.Error()
	}
	request.Header.Set("apikey", keys.PublishableKey)
	request.Header.Set("Authorization", "Bearer "+keys.PublishableKey)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return fmt.Sprintf("REST does not answer: %v", err)
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1<<20))
	if response.StatusCode >= 500 {
		return fmt.Sprintf("REST answers %d", response.StatusCode)
	}
	return ""
}

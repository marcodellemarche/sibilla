package engine

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	k8stesting "k8s.io/client-go/testing"

	"sibilla/internal/backup"
)

const restoreRef = "abcdefghijklmnopqrst"

func restoreRequest() RestoreRequest {
	return RestoreRequest{SourcePath: "install/projects/zyxwvutsrqponmlkjihg", FetchTimeout: time.Second, WALTimeout: time.Minute}
}

// A plan without files makes nothing: the operator makes Storage's volume.
func TestARestoreWithoutFilesMakesNoStorageVolume(t *testing.T) {
	e := domainsEngine(t)
	restored, err := e.RestoreFiles(context.Background(), restoreRef, backup.Plan{}, restoreRequest())
	if err != nil || restored != "" {
		t.Fatalf("restore = %q, %v", restored, err)
	}
	claims, _ := e.clientset.CoreV1().PersistentVolumeClaims(restoreRef).List(context.Background(), metav1.ListOptions{})
	if len(claims.Items) != 0 {
		t.Fatalf("claims %v", claims.Items)
	}
}

// The files go onto the volume the operator's Storage mounts, as root, renamed
// to the new project; a pod that does not say it restored them is a failure.
func TestARestoreWritesTheFilesOntoStoragesVolume(t *testing.T) {
	e := domainsEngine(t)
	e.config.BackupImage = "sibilla-backup:test"
	var pods []*corev1.Pod
	client := e.clientset.(interface {
		PrependReactor(verb, resource string, reaction k8stesting.ReactionFunc)
	})
	client.PrependReactor("create", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		pod := action.(k8stesting.CreateAction).GetObject().(*corev1.Pod)
		pod.Status.Phase = corev1.PodSucceeded
		pods = append(pods, pod.DeepCopy())
		return false, nil, nil
	})
	plan := backup.Plan{Files: &backup.FilesPlan{Manifest: "20261130T100000Z-0123456789ab.json"}}
	_, err := e.RestoreFiles(context.Background(), restoreRef, plan, restoreRequest())
	var failure *RestoreFailure
	if !errors.As(err, &failure) {
		t.Fatalf("a pod that printed no restored line: %v", err)
	}
	claim, err := e.clientset.CoreV1().PersistentVolumeClaims(restoreRef).Get(context.Background(), restoreRef+"-supabase-project-storage-data", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if size := claim.Spec.Resources.Requests[corev1.ResourceStorage]; size.String() != "5Gi" {
		t.Errorf("the Storage volume asks for %s", size.String())
	}
	if len(pods) != 1 {
		t.Fatalf("pods %d", len(pods))
	}
	container := pods[0].Spec.Containers[0]
	want := []string{"restore-files", "--storage", "install/projects/zyxwvutsrqponmlkjihg", "--manifest", plan.Files.Manifest,
		"--root", "/pvc/storage-data", "--tenant", restoreRef + "-supabase-project", "--timeout", "1m0s"}
	if !slices.Equal(container.Args, want) {
		t.Errorf("args %v", container.Args)
	}
	if container.Image != "sibilla-backup:test" || *container.SecurityContext.RunAsUser != 0 {
		t.Errorf("the pod runs %s as %d", container.Image, *container.SecurityContext.RunAsUser)
	}
}

// Storage's volume goes to the Storage resource with the annotation the
// operator checks; a restore that made none adopts nothing.
func TestTheOperatorIsHandedStoragesVolume(t *testing.T) {
	owner := func(kind, uid string) runtime.Object {
		object := &unstructured.Unstructured{}
		object.SetAPIVersion("core.supabase.io/v1alpha1")
		object.SetKind(kind)
		object.SetNamespace(restoreRef)
		object.SetName(restoreRef + "-supabase-project")
		object.SetUID(types.UID(uid))
		return object
	}
	e := domainsEngine(t,
		owner("SingleDatabase", "uid-database"),
		owner("Project", "uid-project"),
		owner("Storage", "uid-storage"))
	ctx := context.Background()
	for _, name := range []string{e.dataClaimName(restoreRef), e.storageClaimName(restoreRef)} {
		if _, err := e.clientset.CoreV1().PersistentVolumeClaims(restoreRef).Create(ctx, &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: restoreRef},
		}, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.adoptRestored(ctx, restoreRef); err != nil {
		t.Fatal(err)
	}
	claim, _ := e.clientset.CoreV1().PersistentVolumeClaims(restoreRef).Get(ctx, e.storageClaimName(restoreRef), metav1.GetOptions{})
	if claim.Annotations["core.supabase.io/owner-uid"] != "uid-storage" || len(claim.OwnerReferences) != 1 ||
		claim.OwnerReferences[0].Kind != "Storage" || !*claim.OwnerReferences[0].Controller {
		t.Fatalf("the Storage volume: annotations %v, owners %v", claim.Annotations, claim.OwnerReferences)
	}

	if err := e.clientset.CoreV1().PersistentVolumeClaims(restoreRef).Delete(ctx, e.storageClaimName(restoreRef), metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := e.adoptRestored(ctx, restoreRef); err != nil {
		t.Fatalf("a restore without files: %v", err)
	}
}

// The status names the pod whose sidecar is missing, the Storage one apart.
func TestTheBackupStatusAsksTheStoragePodToo(t *testing.T) {
	e := domainsEngine(t)
	e.config.BackupSettings = map[string][]byte{"endpoint": []byte("http://s3.local")}
	status, err := e.BackupStatus(context.Background(), restoreRef)
	if err != nil {
		t.Fatal(err)
	}
	if status.Problem != "the database pod is not running" || status.Files == nil || status.Files.Problem != "the Storage pod is not running" {
		t.Fatalf("status %+v, files %+v", status, status.Files)
	}
}

// A restore into a project's own ref needs its namespace gone: that is where
// all of its stack lives.
func TestStackPresentReadsTheNamespace(t *testing.T) {
	e := domainsEngine(t)
	ctx := context.Background()
	if present, err := e.StackPresent(ctx, restoreRef); err != nil || present {
		t.Fatalf("before the namespace = %v, %v, want absent", present, err)
	}
	if _, err := e.clientset.CoreV1().Namespaces().Create(ctx, ProjectNamespace(restoreRef), metav1.CreateOptions{}); err != nil {
		t.Fatalf("create the namespace: %v", err)
	}
	if present, err := e.StackPresent(ctx, restoreRef); err != nil || !present {
		t.Fatalf("with the namespace = %v, %v, want present", present, err)
	}
	if _, err := e.StackPresent(ctx, "NotARef"); !errors.Is(err, ErrInvalidRef) {
		t.Fatalf("an invalid ref = %v, want ErrInvalidRef", err)
	}
}

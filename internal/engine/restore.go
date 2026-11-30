package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	"sibilla/internal/backup"
)

// A restore (decision 0024) fills a new project's namespace before its chart is
// installed: the operator's Secrets with the old keys, and its data volume with
// the recovered cluster. Its own pods run under the restore-pods policy.
const (
	restoreSecretName = "sibilla-restore"
	restorePlanPod    = "sibilla-restore-plan"
	restoreDataPod    = "sibilla-restore"
	restoreFilesPod   = "sibilla-restore-files"
)

// RestoreRequest is one restore of a project's backups into a new ref.
type RestoreRequest struct {
	// SourcePath is the source project's path in the bucket.
	SourcePath string
	Target     backup.Target
	PrivateKey []byte
	// FetchTimeout bounds the base backup's fetch, WALTimeout each segment's.
	FetchTimeout time.Duration
	WALTimeout   time.Duration
}

// RestoreFailure is a restore pod that did not finish, with what it logged.
type RestoreFailure struct {
	Step string
	Log  string
}

func (f *RestoreFailure) Error() string { return f.Step + " failed:\n" + f.Log }

// PrepareRestore makes the new project's namespace and the Secret its restore
// pods read the S3 settings and the private key from.
func (e *Engine) PrepareRestore(ctx context.Context, ref string, request RestoreRequest) error {
	if err := ValidateRef(ref); err != nil {
		return err
	}
	if !e.BackupsOn() {
		return errors.New("engine: this install has no backup settings")
	}
	if err := e.ensureNamespace(ctx, ref); err != nil {
		return err
	}
	data := map[string][]byte{backup.FilePrivateKey: request.PrivateKey}
	for name, value := range e.config.BackupSettings {
		if name != backup.FilePublicKey {
			data[name] = value
		}
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: restoreSecretName, Namespace: ref, Labels: map[string]string{ProjectNamespaceLabel: "true"}},
		Data:       data,
	}
	err := whileForbidden(ctx, func() error {
		_, err := e.clientset.CoreV1().Secrets(ref).Create(ctx, secret, metav1.CreateOptions{})
		return err
	})
	if err != nil {
		return fmt.Errorf("engine: write the restore's settings in %s: %w", ref, err)
	}
	return nil
}

// rbacSettleTimeout bounds how long a request right after a new RoleBinding is
// retried while the API server's authorizer has not seen the binding yet.
const rbacSettleTimeout = 10 * time.Second

// whileForbidden runs request until it is not refused as forbidden, for at
// most rbacSettleTimeout. The authorizer reads RoleBindings from a cache, so
// the first request in a namespace made a moment ago can be refused.
func whileForbidden(ctx context.Context, request func() error) error {
	deadline := time.Now().Add(rbacSettleTimeout)
	for {
		err := request()
		if !apierrors.IsForbidden(err) || time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// AbandonRestore removes everything a restore made: the namespace, and with it
// the private key's Secret.
func (e *Engine) AbandonRestore(ctx context.Context, ref string) error {
	return e.Delete(ctx, ref)
}

// RestorePlan runs the plan in a pod of the new namespace and reads its answer.
func (e *Engine) RestorePlan(ctx context.Context, ref string, request RestoreRequest) (backup.Plan, error) {
	pod := e.restorePod(ref, restorePlanPod)
	pod.Spec.Containers = []corev1.Container{{
		Name:         "plan",
		Image:        e.config.BackupImage,
		Args:         []string{"plan", "--storage", request.SourcePath, "--target", request.Target.String()},
		VolumeMounts: []corev1.VolumeMount{settingsMount()},
	}}
	output, err := e.runPod(ctx, pod, 15*time.Minute)
	if err != nil {
		return backup.Plan{}, err
	}
	return readPlan(output["plan"])
}

// WriteRestoredSecrets puts the old project's keys where the operator looks
// for them, before it makes its own: it keeps a key that is already there.
func (e *Engine) WriteRestoredSecrets(ctx context.Context, ref string, bundle backup.Bundle) error {
	names := map[string]string{
		backup.BundleJWT:       e.keySecretName(ref),
		backup.BundleKeys:      e.fullname(ref) + "-keys",
		backup.BundleDatabase:  e.authSecretName(ref),
		backup.BundleFunctions: SecretsName,
	}
	for from, name := range names {
		data := bundle.Secrets[from]
		if len(data) == 0 {
			continue
		}
		secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ref}, Type: corev1.SecretTypeOpaque, Data: data}
		if _, err := e.clientset.CoreV1().Secrets(ref).Create(ctx, secret, metav1.CreateOptions{}); err != nil {
			return fmt.Errorf("engine: write the restored %s of %s: %w", from, ref, err)
		}
	}
	return nil
}

// RestoreData makes the data volume and recovers the cluster onto it, then
// removes the pod and the private key. It answers the time of the last commit
// the recovery replayed.
func (e *Engine) RestoreData(ctx context.Context, ref string, plan backup.Plan, request RestoreRequest) (string, error) {
	claim := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: e.dataClaimName(ref), Namespace: ref},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			// The chart's default size, which the operator compares with.
			Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("20Gi")}},
		},
	}
	if _, err := e.clientset.CoreV1().PersistentVolumeClaims(ref).Create(ctx, claim, metav1.CreateOptions{}); err != nil {
		return "", fmt.Errorf("engine: create the data volume of %s: %w", ref, err)
	}

	pod := e.restorePod(ref, restoreDataPod)
	pod.Spec.ShareProcessNamespace = ptr.To(true)
	pod.Spec.Volumes = append(pod.Spec.Volumes,
		corev1.Volume{Name: "data", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim.Name}}},
		corev1.Volume{Name: "bin", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
	)
	subPath := func(dir, at string, readOnly bool) corev1.VolumeMount {
		return corev1.VolumeMount{Name: "data", MountPath: at, SubPath: dir, ReadOnly: readOnly}
	}
	pod.Spec.InitContainers = []corev1.Container{
		{
			Name:            "prepare",
			Image:           e.config.BackupImage,
			Args:            []string{"prepare", "--root", "/pvc", "--restore", "--copy-self", "/sibilla-bin/sibilla-backup"},
			SecurityContext: &corev1.SecurityContext{RunAsUser: ptr.To(int64(0)), RunAsGroup: ptr.To(int64(0))},
			VolumeMounts:    []corev1.VolumeMount{{Name: "data", MountPath: "/pvc"}, {Name: "bin", MountPath: "/sibilla-bin"}},
		},
		{
			Name:  "fetch",
			Image: e.config.BackupImage,
			Args: []string{"restore-fetch", "--storage", request.SourcePath, "--backup", plan.Backup,
				"--bundle", plan.Bundle, "--root", "/pvc", "--timeout", request.FetchTimeout.String()},
			VolumeMounts: []corev1.VolumeMount{{Name: "data", MountPath: "/pvc"}, settingsMount()},
		},
	}
	recovery := []string{
		"-c", "config_file=/etc/postgresql/postgresql.conf",
		"-c", "restore_command=/sibilla-bin/sibilla-backup wal-fetch %f %p",
		"-c", "recovery_target_action=promote",
		"-c", "archive_mode=on",
		"-c", ArchiveCommand,
	}
	if !request.Target.Latest {
		recovery = append(recovery, "-c", "recovery_target_time="+request.Target.PostgresTime())
	}
	pod.Spec.Containers = []corev1.Container{
		{
			Name:  "postgres",
			Image: "supabase/postgres:" + e.versions.ProjectPostgresVersion,
			Args:  recovery,
			VolumeMounts: []corev1.VolumeMount{
				subPath(backup.DataDir, "/var/lib/postgresql/data", false),
				subPath(backup.CustomDir, "/etc/postgresql-custom", false),
				subPath(backup.SpoolDir, "/var/lib/postgresql/wal-spool", false),
				{Name: "bin", MountPath: "/sibilla-bin", ReadOnly: true},
			},
		},
		{
			Name:  "serve",
			Image: e.config.BackupImage,
			Args:  []string{"restore-serve", "--storage", request.SourcePath, "--fetch-timeout", request.WALTimeout.String()},
			VolumeMounts: []corev1.VolumeMount{
				subPath(backup.DataDir, "/var/lib/postgresql/data", true),
				settingsMount(),
			},
		},
	}
	output, err := e.runPod(ctx, pod, request.FetchTimeout+6*time.Hour)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(output["serve"], "\n") {
		if _, at, ok := strings.Cut(line, backup.RecoveredLine); ok {
			if err := e.clientset.CoreV1().Secrets(ref).Delete(ctx, restoreSecretName, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
				return "", fmt.Errorf("engine: remove the private key from %s: %w", ref, err)
			}
			return strings.TrimSpace(at), nil
		}
	}
	return "", &RestoreFailure{Step: "the recovery", Log: output["serve"]}
}

func (e *Engine) dataClaimName(ref string) string { return e.fullname(ref) + "-postgres-data" }

// storageClaimName is the volume the operator gives Storage.
func (e *Engine) storageClaimName(ref string) string { return e.fullname(ref) + "-storage-data" }

// RestoreFiles makes Storage's volume and writes the plan's files onto it,
// where the new project's Storage looks for them. It answers what it wrote, or
// nothing when the plan has no files: the operator then makes the volume.
func (e *Engine) RestoreFiles(ctx context.Context, ref string, plan backup.Plan, request RestoreRequest) (string, error) {
	if plan.Files == nil {
		return "", nil
	}
	claim := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: e.storageClaimName(ref), Namespace: ref},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			// The chart's default size, which the operator compares with.
			Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("5Gi")}},
		},
	}
	if _, err := e.clientset.CoreV1().PersistentVolumeClaims(ref).Create(ctx, claim, metav1.CreateOptions{}); err != nil {
		return "", fmt.Errorf("engine: create the Storage volume of %s: %w", ref, err)
	}
	pod := e.restorePod(ref, restoreFilesPod)
	pod.Spec.Volumes = append(pod.Spec.Volumes, corev1.Volume{Name: "storage", VolumeSource: corev1.VolumeSource{
		PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim.Name},
	}})
	// Storage runs as root, so its files are root's.
	pod.Spec.Containers = []corev1.Container{{
		Name:  "files",
		Image: e.config.BackupImage,
		Args: []string{"restore-files", "--storage", request.SourcePath, "--manifest", plan.Files.Manifest,
			"--root", "/pvc/storage-data", "--tenant", e.fullname(ref), "--timeout", request.WALTimeout.String()},
		SecurityContext: &corev1.SecurityContext{RunAsUser: ptr.To(int64(0)), RunAsGroup: ptr.To(int64(0))},
		VolumeMounts:    []corev1.VolumeMount{{Name: "storage", MountPath: "/pvc"}, settingsMount()},
	}}
	output, err := e.runPod(ctx, pod, request.FetchTimeout)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(output["files"], "\n") {
		if _, restored, ok := strings.Cut(line, backup.FilesRestoredLine); ok {
			return strings.TrimSpace(restored), nil
		}
	}
	return "", &RestoreFailure{Step: "the files' restore", Log: output["files"]}
}

func settingsMount() corev1.VolumeMount {
	return corev1.VolumeMount{Name: "settings", MountPath: "/etc/sibilla-backup", ReadOnly: true}
}

// restorePod is the shape both restore pods share: no account token, the
// restore's Secret, and no restarts, so a failure stays a failure.
func (e *Engine) restorePod(ref, name string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ref, Labels: map[string]string{"app.kubernetes.io/name": name}},
		Spec: corev1.PodSpec{
			RestartPolicy:                 corev1.RestartPolicyNever,
			AutomountServiceAccountToken:  ptr.To(false),
			TerminationGracePeriodSeconds: ptr.To(int64(30)),
			Volumes: []corev1.Volume{{Name: "settings", VolumeSource: corev1.VolumeSource{
				Secret: &corev1.SecretVolumeSource{SecretName: restoreSecretName, DefaultMode: ptr.To(int32(0o444))},
			}}},
			// The empty volume's root gets the project pod's group now, so that
			// pod finds it matching and never walks the restored files.
			SecurityContext: &corev1.PodSecurityContext{
				FSGroup:             ptr.To(int64(backup.PostgresGID)),
				FSGroupChangePolicy: ptr.To(corev1.FSGroupChangeOnRootMismatch),
			},
		},
	}
}

// runPod creates a pod, waits for it to end, collects every container's log and
// removes it. A pod that failed is a RestoreFailure carrying those logs.
func (e *Engine) runPod(ctx context.Context, pod *corev1.Pod, timeout time.Duration) (map[string]string, error) {
	pods := e.clientset.CoreV1().Pods(pod.Namespace)
	if _, err := pods.Create(ctx, pod, metav1.CreateOptions{}); err != nil {
		return nil, fmt.Errorf("engine: start %s: %w", pod.Name, err)
	}
	defer func() {
		// The pod goes even when the caller's context is done.
		cleanup, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_ = pods.Delete(cleanup, pod.Name, metav1.DeleteOptions{GracePeriodSeconds: ptr.To(int64(0))})
	}()

	deadline := time.Now().Add(timeout)
	var phase corev1.PodPhase
	for {
		current, err := pods.Get(ctx, pod.Name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("engine: read %s: %w", pod.Name, err)
		}
		phase = current.Status.Phase
		if phase == corev1.PodSucceeded || phase == corev1.PodFailed {
			break
		}
		if time.Now().After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}

	logs := map[string]string{}
	var all bytes.Buffer
	for _, container := range append(append([]corev1.Container{}, pod.Spec.InitContainers...), pod.Spec.Containers...) {
		raw, err := pods.GetLogs(pod.Name, &corev1.PodLogOptions{Container: container.Name}).DoRaw(ctx)
		if err != nil {
			continue
		}
		logs[container.Name] = string(raw)
		if text := strings.TrimSpace(string(raw)); text != "" {
			fmt.Fprintf(&all, "--- %s\n%s\n", container.Name, lastLines(text, 25))
		}
	}
	switch phase {
	case corev1.PodSucceeded:
		return logs, nil
	case corev1.PodFailed:
		return nil, &RestoreFailure{Step: pod.Name, Log: all.String()}
	default:
		return nil, &RestoreFailure{Step: pod.Name, Log: fmt.Sprintf("still %s after %s\n%s", phase, timeout, all.String())}
	}
}

func lastLines(text string, n int) string {
	lines := strings.Split(text, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// adoptRestored hands the operator the volume and the Secrets a restore made,
// once its resources exist: it refuses an object it does not control, and
// keeps the keys an object it controls already holds.
func (e *Engine) adoptRestored(ctx context.Context, ref string) error {
	type owned struct {
		resource schema.GroupVersionResource
		kind     string
		objects  []func(owner metav1.OwnerReference) error
	}
	patch := func(owner metav1.OwnerReference) []byte {
		data, _ := json.Marshal(map[string]any{"metadata": map[string]any{"ownerReferences": []metav1.OwnerReference{owner}}})
		return data
	}
	secret := func(name string) func(metav1.OwnerReference) error {
		return func(owner metav1.OwnerReference) error {
			_, err := e.clientset.CoreV1().Secrets(ref).Patch(ctx, name, types.MergePatchType, patch(owner), metav1.PatchOptions{})
			if apierrors.IsNotFound(err) {
				return nil
			}
			return err
		}
	}
	claim := func(owner metav1.OwnerReference) error {
		_, err := e.clientset.CoreV1().PersistentVolumeClaims(ref).Patch(ctx, e.dataClaimName(ref), types.MergePatchType, patch(owner), metav1.PatchOptions{})
		return err
	}
	// The operator takes Storage's volume only with its owner's UID in this
	// annotation as well. A restore without files made none.
	storageClaim := func(owner metav1.OwnerReference) error {
		data, _ := json.Marshal(map[string]any{"metadata": map[string]any{
			"ownerReferences": []metav1.OwnerReference{owner},
			"annotations":     map[string]string{"core.supabase.io/owner-uid": string(owner.UID)},
		}})
		_, err := e.clientset.CoreV1().PersistentVolumeClaims(ref).Patch(ctx, e.storageClaimName(ref), types.MergePatchType, data, metav1.PatchOptions{})
		if apierrors.IsNotFound(err) {
			return nil
		}
		return err
	}
	owners := []owned{
		{schema.GroupVersionResource{Group: "core.supabase.io", Version: "v1alpha1", Resource: "singledatabases"}, "SingleDatabase",
			[]func(metav1.OwnerReference) error{claim, secret(e.authSecretName(ref))}},
		{projectResource, "Project", []func(metav1.OwnerReference) error{secret(e.keySecretName(ref)), secret(e.fullname(ref) + "-keys")}},
		{schema.GroupVersionResource{Group: "core.supabase.io", Version: "v1alpha1", Resource: "storages"}, "Storage",
			[]func(metav1.OwnerReference) error{storageClaim}},
	}
	for _, owner := range owners {
		for {
			object, err := e.dynamic.Resource(owner.resource).Namespace(ref).Get(ctx, e.fullname(ref), metav1.GetOptions{})
			if err == nil {
				reference := metav1.OwnerReference{
					APIVersion: "core.supabase.io/v1alpha1", Kind: owner.kind, Name: object.GetName(), UID: object.GetUID(), Controller: ptr.To(true),
				}
				for _, adopt := range owner.objects {
					if err := adopt(reference); err != nil {
						return fmt.Errorf("engine: hand the restored %s's objects to the operator: %w", owner.kind, err)
					}
				}
				break
			}
			if !apierrors.IsNotFound(err) {
				return err
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(500 * time.Millisecond):
			}
		}
	}
	return nil
}

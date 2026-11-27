package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"sibilla/internal/backup"
)

// BackupSecretName is the Secret with the S3 settings and the public key, in
// sibilla-system and in every project namespace, mounted by the sidecar alone.
const BackupSecretName = "sibilla-backup"

// ArchiveCommand copies a finished segment into the spool; the rename makes a
// half-copied file invisible to the sidecar.
const ArchiveCommand = "archive_command=cp %p /var/lib/postgresql/wal-spool/%f.tmp && mv /var/lib/postgresql/wal-spool/%f.tmp /var/lib/postgresql/wal-spool/%f"

// BackupsOn says whether the install backs its projects up.
func (e *Engine) BackupsOn() bool { return len(e.config.BackupSettings) > 0 }

// ensureBackupSecret writes the install's backup settings into the project's
// namespace, or removes them when backups are off.
func (e *Engine) ensureBackupSecret(ctx context.Context, ref string) error {
	secrets := e.clientset.CoreV1().Secrets(ref)
	current, err := secrets.Get(ctx, BackupSecretName, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err) && !e.BackupsOn():
		return nil
	case apierrors.IsNotFound(err):
		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: BackupSecretName, Namespace: ref, Labels: map[string]string{ProjectNamespaceLabel: "true"}},
			Data:       e.config.BackupSettings,
		}
		if _, err := secrets.Create(ctx, secret, metav1.CreateOptions{}); err != nil {
			return fmt.Errorf("engine: create the backup settings of %s: %w", ref, err)
		}
		return nil
	case err != nil:
		return fmt.Errorf("engine: read the backup settings of %s: %w", ref, err)
	case !e.BackupsOn():
		if err := secrets.Delete(ctx, BackupSecretName, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("engine: remove the backup settings of %s: %w", ref, err)
		}
		return nil
	case sameSecretData(current.Data, e.config.BackupSettings):
		return nil
	}
	current.Data = e.config.BackupSettings
	if _, err := secrets.Update(ctx, current, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("engine: write the backup settings of %s: %w", ref, err)
	}
	return nil
}

// BackupStatus is what the API answers about a project's backups.
type BackupStatus struct {
	Enabled bool `json:"enabled"`
	// Reachable is false when the sidecar did not answer: its pod is down, or
	// restarting, which is itself a failure once it lasts.
	Reachable bool           `json:"reachable"`
	Problem   string         `json:"problem,omitempty"`
	Status    *backup.Status `json:"status,omitempty"`
}

// BackupStatus asks the project's backup sidecar how it is doing.
func (e *Engine) BackupStatus(ctx context.Context, ref string) (BackupStatus, error) {
	if err := ValidateRef(ref); err != nil {
		return BackupStatus{}, err
	}
	if !e.BackupsOn() {
		return BackupStatus{}, nil
	}
	answer := BackupStatus{Enabled: true}
	pod, err := e.clientset.CoreV1().Pods(ref).Get(ctx, e.fullname(ref)+"-postgres-0", metav1.GetOptions{})
	if err != nil || pod.Status.PodIP == "" {
		answer.Problem = "the database pod is not running"
		return answer, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://%s:%d/status", pod.Status.PodIP, backup.StatusPort), nil)
	if err != nil {
		return BackupStatus{}, err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		answer.Problem = "the backup sidecar does not answer"
		return answer, nil
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil || response.StatusCode != http.StatusOK {
		answer.Problem = "the backup sidecar does not answer"
		return answer, nil
	}
	var status backup.Status
	if err := json.Unmarshal(body, &status); err != nil {
		answer.Problem = "the backup sidecar answered something unreadable"
		return answer, nil
	}
	answer.Reachable, answer.Status = true, &status
	return answer, nil
}

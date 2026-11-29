package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"

	"sibilla/internal/backup"
)

// closeCheckPod plans a restore of a backend's archive before its stack goes.
const closeCheckPod = "sibilla-close-check"

// The waits of a close: the last segment reaching S3, and the plan's pod.
var (
	closePushTimeout = 5 * time.Minute
	closePushPoll    = 3 * time.Second
	closeCheckTime   = 15 * time.Minute
)

// ClosedArchive is a backend's archive once its last segment is on S3 and a
// restore of it to the end was planned and found whole.
type ClosedArchive struct {
	// Path is the archive's place in the bucket, Segment the last one the
	// database closed, BaseBackup the one a restore to the end starts from.
	Path       string
	Segment    string
	BaseBackup string
	ArchiveTo  time.Time
}

// ArchivePath is where one backend of a project keeps its backups.
func (e *Engine) ArchivePath(ref string, generation int) string {
	return backup.ArchivePath(strings.TrimSpace(string(e.config.BackupSettings[backup.FilePrefix])), ref, generation)
}

// CloseArchive takes the final copy of a backend that is about to go: it
// closes the WAL segment being written, waits for the sidecar to push it, and
// plans a restore to the end of the archive in a pod, the same plan admin
// restore makes. The copy holds every commit up to the switch; one made after
// it, before the stack is deleted, is not in it.
func (e *Engine) CloseArchive(ctx context.Context, ref string, generation int) (ClosedArchive, error) {
	if err := ValidateRef(ref); err != nil {
		return ClosedArchive{}, err
	}
	if !e.BackupsOn() {
		return ClosedArchive{}, errors.New("engine: this install has no backup settings")
	}
	closed, err := e.switchWAL(ctx, ref)
	if err != nil {
		return ClosedArchive{}, err
	}
	if err := e.waitPushed(ctx, ref, closed); err != nil {
		return ClosedArchive{}, err
	}

	path := e.ArchivePath(ref, generation)
	plan, err := e.planArchive(ctx, ref, path)
	if err != nil {
		return ClosedArchive{}, err
	}
	if plan.Refused() {
		return ClosedArchive{}, fmt.Errorf("engine: the archive %s cannot be restored: %s", path, plan.Refusal)
	}
	through, ok := backup.ParseSegment(plan.Through)
	if !ok || !through.Reaches(closed) {
		return ClosedArchive{}, fmt.Errorf("engine: the archive %s ends at %s, before %s", path, plan.Through, closed.Name())
	}
	return ClosedArchive{Path: path, Segment: closed.Name(), BaseBackup: plan.Backup, ArchiveTo: plan.ArchiveTo}, nil
}

// switchWAL closes the segment Postgres is writing and answers it. On a
// database with nothing written since the last switch, nothing is closed and
// the answer is the segment closed before, which is already archived.
func (e *Engine) switchWAL(ctx context.Context, ref string) (backup.Segment, error) {
	password, err := e.databasePassword(ctx, ref)
	if err != nil {
		return backup.Segment{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, e.databaseURL(ref, password))
	if err != nil {
		return backup.Segment{}, fmt.Errorf("engine: connect to the database of %s: %w", ref, describeSecretError(err))
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	var name string
	if err := conn.QueryRow(ctx, "select pg_walfile_name(pg_switch_wal())").Scan(&name); err != nil {
		return backup.Segment{}, fmt.Errorf("engine: switch the WAL of %s: %w", ref, err)
	}
	segment, ok := backup.ParseSegment(name)
	if !ok {
		return backup.Segment{}, fmt.Errorf("engine: %s closed %q, which is not a segment", ref, name)
	}
	return segment, nil
}

// waitPushed waits for the backup sidecar to report segment on S3.
func (e *Engine) waitPushed(ctx context.Context, ref string, segment backup.Segment) error {
	deadline := time.Now().Add(closePushTimeout)
	reason := "the sidecar was not asked yet"
	for {
		status, err := e.BackupStatus(ctx, ref)
		switch {
		case err != nil:
			reason = err.Error()
		case status.Status == nil:
			reason = status.Problem
		default:
			pushed, ok := backup.ParseSegment(status.Status.WAL.LastPushed)
			if ok && pushed.Reaches(segment) {
				return nil
			}
			reason = "the newest segment on S3 is " + status.Status.WAL.LastPushed
			if status.Status.WAL.LastError != "" {
				reason += ", the last push failed: " + status.Status.WAL.LastError
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("engine: %s is not on S3 after %s: %s", segment.Name(), closePushTimeout, reason)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(closePushPoll):
		}
	}
}

// planArchive runs the restore's plan on a backend's archive, in a pod of its
// own namespace that reads the namespace's backup settings.
func (e *Engine) planArchive(ctx context.Context, ref, path string) (backup.Plan, error) {
	pod := e.restorePod(ref, closeCheckPod)
	pod.Spec.Volumes = []corev1.Volume{{Name: "settings", VolumeSource: corev1.VolumeSource{
		Secret: &corev1.SecretVolumeSource{SecretName: BackupSecretName, DefaultMode: ptr.To(int32(0o444))},
	}}}
	pod.Spec.Containers = []corev1.Container{{
		Name:         "plan",
		Image:        e.config.BackupImage,
		Args:         []string{"plan", "--storage", path, "--target", "latest"},
		VolumeMounts: []corev1.VolumeMount{settingsMount()},
	}}
	output, err := e.runPod(ctx, pod, closeCheckTime)
	if err != nil {
		return backup.Plan{}, err
	}
	return readPlan(output["plan"])
}

// readPlan reads the plan a pod printed as its last line.
func readPlan(output string) (backup.Plan, error) {
	lines := strings.Split(strings.TrimSpace(output), "\n")
	var plan backup.Plan
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &plan); err != nil {
		return backup.Plan{}, &RestoreFailure{Step: "the plan", Log: output}
	}
	return plan, nil
}

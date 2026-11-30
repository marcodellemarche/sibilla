package backup

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Target is the point a restore goes to: a time, or the end of the archive.
type Target struct {
	Latest bool
	Time   time.Time
}

// ParseTarget reads "latest" or an RFC 3339 time.
func ParseTarget(value string) (Target, error) {
	if strings.EqualFold(strings.TrimSpace(value), "latest") {
		return Target{Latest: true}, nil
	}
	at, err := time.Parse(time.RFC3339, strings.TrimSpace(value))
	if err != nil {
		return Target{}, fmt.Errorf("a restore goes to \"latest\" or to an RFC 3339 time such as 2026-11-27T10:00:05Z, not %q", value)
	}
	return Target{Time: at.UTC()}, nil
}

// PostgresTime is the target as recovery_target_time takes it.
func (t Target) PostgresTime() string { return t.Time.UTC().Format("2006-01-02 15:04:05.999999-07") }

func (t Target) String() string {
	if t.Latest {
		return "latest"
	}
	return t.Time.Format(time.RFC3339Nano)
}

// Plan is what a restore will do, or why it will not.
type Plan struct {
	Refusal string `json:"refusal,omitempty"`
	// Backup is the base backup the restore starts from.
	Backup           string    `json:"backup,omitempty"`
	BackupFinishedAt time.Time `json:"backup_finished_at"`
	// BackupKey is the fingerprint of the key the base backup is encrypted
	// with, empty when it was made before the sidecar recorded it.
	BackupKey string `json:"backup_key,omitempty"`
	// Through is the last segment the restore needs, checked continuous from
	// the backup with wal-verify.
	Through   string    `json:"through,omitempty"`
	ArchiveTo time.Time `json:"archive_to"`
	// Bundle is the copy of the project's keys the restore takes, and its
	// encrypted bytes: only the private key can read them.
	Bundle      string `json:"bundle,omitempty"`
	BundleBytes string `json:"bundle_bytes,omitempty"`
	// Files is where the Storage files come from, nil when the archive has
	// none: the project restores without them.
	Files *FilesPlan `json:"files,omitempty"`
}

// Refused says whether the restore must not go ahead.
func (p Plan) Refused() bool { return p.Refusal != "" }

// choose picks the base backup and the last segment a restore to target needs,
// or says why there is none. backups is oldest first.
func choose(backups []BaseBackup, segments map[Segment]Object, target Target) (BaseBackup, Segment, string) {
	if len(backups) == 0 {
		return BaseBackup{}, Segment{}, "there is no base backup of this project"
	}
	backup := backups[len(backups)-1]
	if !target.Latest {
		found := false
		for i := len(backups) - 1; i >= 0; i-- {
			if !backups[i].FinishTime.After(target.Time) {
				backup, found = backups[i], true
				break
			}
		}
		if !found {
			return BaseBackup{}, Segment{}, fmt.Sprintf("the oldest base backup finished at %s, after %s: nothing reaches that far back",
				backups[0].FinishTime.UTC().Format(time.RFC3339), target)
		}
	}
	start, ok := ParseSegment(backup.WALFileName)
	if !ok {
		return BaseBackup{}, Segment{}, fmt.Sprintf("the base backup %s names no WAL segment", backup.Name)
	}

	var after []Segment
	for segment := range segments {
		if segment.Timeline == start.Timeline && segment.Number >= start.Number {
			after = append(after, segment)
		}
	}
	sort.Slice(after, func(i, j int) bool { return after[i].Number < after[j].Number })
	if len(after) == 0 {
		return BaseBackup{}, Segment{}, fmt.Sprintf("no WAL segment from %s on is in the archive", start.Name())
	}
	last := after[len(after)-1]
	if target.Latest {
		return backup, last, ""
	}
	// A segment uploaded after the target was closed after it, so it holds the
	// target or comes later: the check goes that far.
	for _, segment := range after {
		if !segments[segment].Modified.Before(target.Time) {
			return backup, segment, ""
		}
	}
	return BaseBackup{}, Segment{}, fmt.Sprintf("the archive ends at %s, uploaded at %s, before %s",
		last.Name(), segments[last].Modified.UTC().Format(time.RFC3339), target)
}

// verifyReport is wal-g wal-verify integrity --json.
type verifyReport struct {
	Integrity struct {
		Status  string `json:"status"`
		Details []struct {
			Start  string `json:"start_segment"`
			End    string `json:"end_segment"`
			Count  int    `json:"segments_count"`
			Status string `json:"status"`
		} `json:"details"`
	} `json:"integrity"`
}

// readVerify turns wal-verify's report into nothing when it says OK, and into
// the segments that are not there otherwise.
func readVerify(output []byte) string {
	var report verifyReport
	if err := json.Unmarshal(output, &report); err != nil {
		return fmt.Sprintf("wal-verify printed no report: %s", strings.TrimSpace(string(output)))
	}
	if report.Integrity.Status == "OK" {
		return ""
	}
	var missing []string
	for _, row := range report.Integrity.Details {
		if row.Status == "FOUND" {
			continue
		}
		if row.Start == row.End {
			missing = append(missing, fmt.Sprintf("%s (%s)", row.Start, row.Status))
		} else {
			missing = append(missing, fmt.Sprintf("%s to %s, %d segments (%s)", row.Start, row.End, row.Count, row.Status))
		}
	}
	if len(missing) == 0 {
		return "wal-verify says " + report.Integrity.Status
	}
	return "missing from the archive: " + strings.Join(missing, ", ")
}

// MakePlan reads the archive under the WALG's path and decides a restore to
// target. Every way it can fall short is a refusal, never a guess.
func MakePlan(ctx context.Context, walg WALG, target Target) (Plan, error) {
	plan, err := planArchive(ctx, walg, target)
	if err != nil || plan.Refused() {
		return plan, err
	}
	bundles, err := walg.ListObjects(ctx, BundleFolder)
	if err != nil {
		return Plan{}, err
	}
	bundle, ok := chooseByTime(bundles, target)
	if !ok {
		plan.Refusal = "there is no copy of the project's keys in the archive (" + BundleFolder + ")"
		return plan, nil
	}
	raw, err := walg.Run(ctx, 5*time.Minute, nil, nil, "st", "cat", BundleFolder+bundle)
	if err != nil {
		return Plan{}, err
	}
	plan.Bundle = bundle
	plan.BundleBytes = base64.StdEncoding.EncodeToString(raw.Stdout)
	plan.Files, err = planFiles(ctx, walg, target)
	if err != nil {
		return Plan{}, err
	}
	return plan, nil
}

// planArchive picks the base backup and checks the WAL from it to the target,
// which is all a database without keys of ours needs, the platform's.
func planArchive(ctx context.Context, walg WALG, target Target) (Plan, error) {
	backups, err := walg.ListBackups(ctx)
	if err != nil {
		return Plan{}, err
	}
	objects, err := walg.ListObjects(ctx, "wal_005/")
	if err != nil {
		return Plan{}, err
	}
	segments := WALSegments(objects)
	backup, through, refusal := choose(backups, segments, target)
	if refusal != "" {
		return Plan{Refusal: refusal}, nil
	}
	plan := Plan{
		Backup:           backup.Name,
		BackupFinishedAt: backup.FinishTime.UTC(),
		BackupKey:        backup.Key(),
		Through:          through.Name(),
		ArchiveTo:        segments[through].Modified,
	}

	result, err := walg.Run(ctx, 10*time.Minute, nil, nil, "wal-verify", "integrity", "--json",
		"--timeline", fmt.Sprint(through.Timeline), "--lsn", through.VerifyLSN(), "--backup-name", backup.Name)
	if err != nil {
		return Plan{}, err
	}
	if problem := readVerify(result.Stdout); problem != "" {
		plan.Refusal = fmt.Sprintf("the WAL is not continuous from %s to %s: %s", backup.Name, through.Name(), problem)
	}
	return plan, nil
}

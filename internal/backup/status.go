package backup

import (
	"fmt"
	"time"
)

// The schedule, sized for a handful of small apps: a base backup a day keeps a
// restore's replay to one day of WAL, and two weeks of window costs little.
const (
	BackupInterval = 24 * time.Hour
	Retention      = 14 * 24 * time.Hour
	// A push failing this long, or a segment waiting in the spool this long,
	// is a failure: archive_timeout closes a segment a minute.
	pushGrace  = 2 * time.Minute
	spoolGrace = 5 * time.Minute
	// A base backup later than this past its due time is a failure.
	backupGrace = 6 * time.Hour
	// The sidecar takes its first base backup within this of starting.
	firstBackupGrace = 30 * time.Minute
)

// Status is what the sidecar reports and the console shows.
type Status struct {
	State    string   `json:"state"`
	Problems []string `json:"problems"`
	// Window is the span a restore can reach: from the oldest base backup to
	// the newest segment on S3.
	WindowFrom *time.Time `json:"window_from"`
	WindowTo   *time.Time `json:"window_to"`

	WAL         WALStatus    `json:"wal"`
	BaseBackups BackupStatus `json:"base_backups"`
	Integrity   CheckStatus  `json:"integrity"`
	Bundle      BundleStatus `json:"bundle"`
	// WithoutKeys is a sidecar that uploads no keys: the platform's.
	WithoutKeys bool      `json:"without_keys,omitempty"`
	StartedAt   time.Time `json:"started_at"`
	// Key is the fingerprint of the public key the sidecar encrypts with now,
	// and KeySince when it first saw that key.
	Key      string     `json:"key,omitempty"`
	KeySince *time.Time `json:"key_since"`
}

// The states a Status is in.
const (
	StateOK       = "ok"
	StateStarting = "starting"
	StateFailing  = "failing"
)

// WALStatus is the push side.
type WALStatus struct {
	// LastPushed is the newest segment on S3, and ClosedAt when Postgres closed
	// it: the newest second a restore can reach.
	LastPushed   string     `json:"last_pushed,omitempty"`
	LastPushedAt *time.Time `json:"last_pushed_at"`
	ClosedAt     *time.Time `json:"closed_at"`
	Spooled      int        `json:"spooled"`
	OldestSpool  *time.Time `json:"oldest_spooled_at"`
	LastError    string     `json:"last_error,omitempty"`
	FailingSince *time.Time `json:"failing_since"`
}

// BackupStatus is the base backup side.
type BackupStatus struct {
	Count    int        `json:"count"`
	Newest   string     `json:"newest,omitempty"`
	NewestAt *time.Time `json:"newest_at"`
	// NewestKey is the fingerprint of the key the newest base backup is
	// encrypted with, empty for one made before the sidecar recorded it.
	NewestKey string     `json:"newest_key,omitempty"`
	OldestAt  *time.Time `json:"oldest_at"`
	NextAt    *time.Time `json:"next_at"`
	LastError string     `json:"last_error,omitempty"`
	Running   bool       `json:"running"`
}

// CheckStatus is the last run of a periodic check.
type CheckStatus struct {
	CheckedAt *time.Time `json:"checked_at"`
	Problem   string     `json:"problem,omitempty"`
}

// BundleStatus is the copy of the project's keys: the last check, and the name
// and the key of the last upload.
type BundleStatus struct {
	CheckedAt *time.Time `json:"checked_at"`
	Problem   string     `json:"problem,omitempty"`
	Uploaded  string     `json:"uploaded,omitempty"`
	Key       string     `json:"key,omitempty"`
}

// Evaluate fills State, Problems and the window from the facts, as of now.
func (s Status) Evaluate(now time.Time) Status {
	s.Problems = nil
	stamp := func(t *time.Time) string { return t.UTC().Format(time.RFC3339) }

	if s.WAL.FailingSince != nil && now.Sub(*s.WAL.FailingSince) >= pushGrace {
		s.Problems = append(s.Problems, fmt.Sprintf("pushing WAL to S3 fails since %s: %s", stamp(s.WAL.FailingSince), s.WAL.LastError))
	}
	if s.WAL.OldestSpool != nil && now.Sub(*s.WAL.OldestSpool) >= spoolGrace {
		s.Problems = append(s.Problems, fmt.Sprintf("%d WAL segments wait in the spool, the oldest since %s", s.WAL.Spooled, stamp(s.WAL.OldestSpool)))
	}
	switch {
	case s.BaseBackups.NewestAt == nil && now.Sub(s.StartedAt) >= firstBackupGrace:
		problem := "there is no base backup yet"
		if s.BaseBackups.LastError != "" {
			problem += ": " + s.BaseBackups.LastError
		}
		s.Problems = append(s.Problems, problem)
	case s.BaseBackups.NewestAt != nil && now.Sub(*s.BaseBackups.NewestAt) >= BackupInterval+backupGrace:
		problem := "the newest base backup is from " + stamp(s.BaseBackups.NewestAt)
		if s.BaseBackups.LastError != "" {
			problem += ": " + s.BaseBackups.LastError
		}
		s.Problems = append(s.Problems, problem)
	}
	if s.Integrity.Problem != "" {
		s.Problems = append(s.Problems, "the archive has a hole: "+s.Integrity.Problem)
	}
	if s.Key != "" && s.BaseBackups.NewestAt != nil && s.BaseBackups.NewestKey != s.Key &&
		s.KeySince != nil && now.Sub(*s.KeySince) >= firstBackupGrace {
		s.Problems = append(s.Problems, fmt.Sprintf("the newest base backup is not encrypted with the key %s, which the backups use since %s",
			ShortKey(s.Key), stamp(s.KeySince)))
	}
	if s.Bundle.Problem != "" && now.Sub(s.StartedAt) >= firstBackupGrace {
		s.Problems = append(s.Problems, "the project's keys are not backed up: "+s.Bundle.Problem)
	}

	s.WindowFrom, s.WindowTo = nil, nil
	// A base backup ends only once its WAL is archived, so with the spool empty
	// its finish is on S3 too: an idle database closes no segment for hours.
	to := s.WAL.ClosedAt
	if s.WAL.Spooled == 0 && s.BaseBackups.NewestAt != nil && (to == nil || s.BaseBackups.NewestAt.After(*to)) {
		to = s.BaseBackups.NewestAt
	}
	if s.BaseBackups.OldestAt != nil && to != nil && !to.Before(*s.BaseBackups.OldestAt) {
		s.WindowFrom, s.WindowTo = s.BaseBackups.OldestAt, to
	}

	switch {
	case len(s.Problems) > 0:
		s.State = StateFailing
	case s.WindowFrom == nil || (s.Bundle.CheckedAt == nil && !s.WithoutKeys):
		s.State = StateStarting
	default:
		s.State = StateOK
	}
	return s
}

// FilesStatus is what the Storage sidecar reports: its last scan, its last
// manifest and why it fails, if it does.
type FilesStatus struct {
	State     string     `json:"state"`
	Problems  []string   `json:"problems"`
	StartedAt time.Time  `json:"started_at"`
	CheckedAt *time.Time `json:"checked_at"`
	// Manifest is the newest manifest this sidecar wrote, and ManifestAt the
	// moment of the tree it holds.
	Manifest   string     `json:"manifest,omitempty"`
	ManifestAt *time.Time `json:"manifest_at"`
	Files      int        `json:"files"`
	Bytes      int64      `json:"bytes"`
	// Pending is the files still being written, left for a later scan.
	Pending      int        `json:"pending"`
	Key          string     `json:"key,omitempty"`
	LastError    string     `json:"last_error,omitempty"`
	FailingSince *time.Time `json:"failing_since"`
}

// Evaluate fills State and Problems from the facts, as of now.
func (s FilesStatus) Evaluate(now time.Time) FilesStatus {
	s.Problems = nil
	if s.FailingSince != nil && now.Sub(*s.FailingSince) >= pushGrace {
		s.Problems = append(s.Problems, fmt.Sprintf("backing up the Storage files fails since %s: %s",
			s.FailingSince.UTC().Format(time.RFC3339), s.LastError))
	}
	if s.ManifestAt == nil && now.Sub(s.StartedAt) >= firstBackupGrace {
		problem := "there is no manifest of the Storage files yet"
		if s.LastError != "" {
			problem += ": " + s.LastError
		}
		s.Problems = append(s.Problems, problem)
	}
	switch {
	case len(s.Problems) > 0:
		s.State = StateFailing
	case s.ManifestAt == nil:
		s.State = StateStarting
	default:
		s.State = StateOK
	}
	return s
}

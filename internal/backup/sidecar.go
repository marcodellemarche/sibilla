package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// StatusPort is where a sidecar answers GET /status inside its pod.
const StatusPort = 9187

// Sidecar runs next to a Postgres, a project's or the platform's: it pushes the
// spool, takes the base backups, keeps the retention, uploads a project's keys
// and checks the archive.
type Sidecar struct {
	WALG      WALG
	Ref       string
	Spool     string
	PGData    string
	CustomDir string
	// KeyFile is the mounted public key WAL-G encrypts with.
	KeyFile string
	// SecretDirs are the project's keys to upload; none means a database whose
	// keys are not ours to keep, the platform's.
	SecretDirs map[string]string
	// DSN reaches Postgres on loopback, a project's by default.
	DSN    string
	Logger *log.Logger

	now      func() time.Time
	mu       sync.Mutex
	status   Status
	verified chan struct{}
}

func (s *Sidecar) update(change func(*Status)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(&s.status)
}

// Status is the sidecar's current status, evaluated now.
func (s *Sidecar) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status.Evaluate(s.now())
}

// Run runs every loop until ctx ends.
func (s *Sidecar) Run(ctx context.Context) error {
	if s.now == nil {
		s.now = time.Now
	}
	if s.DSN == "" {
		s.DSN = postgresDSN
	}
	s.verified = make(chan struct{}, 1)
	withoutKeys := s.SecretDirs == nil
	s.update(func(st *Status) { st.StartedAt, st.WithoutKeys = s.now().UTC(), withoutKeys })
	s.seedFromArchive(ctx)

	serveStatus(ctx, s.Logger, func() any { return s.Status() })

	loops := []func(context.Context){s.pushLoop, s.backupLoop, s.verifyLoop}
	if !withoutKeys {
		loops = append(loops, s.bundleLoop)
	}
	var wg sync.WaitGroup
	for _, loop := range loops {
		wg.Add(1)
		go func() {
			defer wg.Done()
			loop(ctx)
		}()
	}
	wg.Wait()
	return nil
}

// seedFromArchive learns the newest segment already on S3, so a restarted
// sidecar reports a window before it pushes anything.
func (s *Sidecar) seedFromArchive(ctx context.Context) {
	objects, err := s.WALG.ListObjects(ctx, "wal_005/")
	if err != nil {
		s.Logger.Printf("list the archive: %v", err)
		return
	}
	var newest Segment
	var found bool
	for segment := range WALSegments(objects) {
		if !found || segment.Timeline > newest.Timeline || (segment.Timeline == newest.Timeline && segment.Number > newest.Number) {
			newest, found = segment, true
		}
	}
	if !found {
		return
	}
	modified := WALSegments(objects)[newest].Modified
	s.update(func(st *Status) {
		st.WAL.LastPushed, st.WAL.LastPushedAt, st.WAL.ClosedAt = newest.Name(), &modified, &modified
	})
}

// pushLoop pushes the spool oldest first, and deletes each file once WAL-G has
// it. A failed push is retried with a growing pause; nothing is skipped.
func (s *Sidecar) pushLoop(ctx context.Context) {
	pause := time.Second
	for ctx.Err() == nil {
		failed := s.pushSpool(ctx)
		if failed {
			pause = min(pause*2, 30*time.Second)
		} else {
			pause = time.Second
		}
		sleep(ctx, pause)
	}
}

type spooled struct {
	name     string
	modified time.Time
}

func (s *Sidecar) readSpool() ([]spooled, error) {
	entries, err := os.ReadDir(s.Spool)
	if err != nil {
		return nil, err
	}
	var files []spooled
	for _, entry := range entries {
		if entry.IsDir() || strings.HasSuffix(entry.Name(), ".tmp") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		files = append(files, spooled{entry.Name(), info.ModTime().UTC()})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].name < files[j].name })
	return files, nil
}

// pushSpool makes one pass over the spool and says whether a push failed.
func (s *Sidecar) pushSpool(ctx context.Context) bool {
	files, err := s.readSpool()
	if err != nil {
		s.pushFailed(fmt.Sprintf("read the spool: %v", err))
		return true
	}
	s.recordSpool(files)
	for i, file := range files {
		// One upload at a time: WAL-G's parallel mode looks for an
		// archive_status folder the spool does not have. This loop retries, so
		// WAL-G's own fifteen retries would only hide that S3 is away.
		_, err := s.WALG.Run(ctx, 2*time.Minute, nil, []string{"WALG_UPLOAD_CONCURRENCY=1", "S3_MAX_RETRIES=2"}, "wal-push", filepath.Join(s.Spool, file.name))
		if err != nil {
			s.pushFailed(err.Error())
			s.recordSpool(files[i:])
			return true
		}
		if err := os.Remove(filepath.Join(s.Spool, file.name)); err != nil {
			s.pushFailed(fmt.Sprintf("remove %s from the spool: %v", file.name, err))
			return true
		}
		pushedAt := s.now().UTC()
		modified := file.modified
		segment, isSegment := ParseSegment(file.name)
		s.update(func(st *Status) {
			st.WAL.LastError, st.WAL.FailingSince = "", nil
			if isSegment {
				st.WAL.LastPushed, st.WAL.LastPushedAt, st.WAL.ClosedAt = segment.Name(), &pushedAt, &modified
			}
		})
		s.recordSpool(files[i+1:])
	}
	return false
}

func (s *Sidecar) recordSpool(files []spooled) {
	s.update(func(st *Status) {
		st.WAL.Spooled, st.WAL.OldestSpool = len(files), nil
		for _, file := range files {
			if st.WAL.OldestSpool == nil || file.modified.Before(*st.WAL.OldestSpool) {
				modified := file.modified
				st.WAL.OldestSpool = &modified
			}
		}
	})
}

func (s *Sidecar) pushFailed(message string) {
	now := s.now().UTC()
	s.update(func(st *Status) {
		if st.WAL.FailingSince == nil {
			st.WAL.FailingSince = &now
			s.Logger.Printf("push failed: %s", message)
		}
		st.WAL.LastError = message
	})
}

// backupLoop takes a base backup when one is due, then applies the retention.
// A new key is a full base backup at once, so a restore with the new private
// key never needs an object encrypted with the old one, and so is a new
// timeline, so a restored database starts its window at the restore.
func (s *Sidecar) backupLoop(ctx context.Context) {
	if !s.waitForPostgres(ctx) {
		return
	}
	for ctx.Err() == nil {
		backups, err := s.WALG.ListBackups(ctx)
		if err != nil {
			s.backupFailed(err)
			sleep(ctx, 10*time.Minute)
			continue
		}
		s.recordBackups(backups)
		key, err := s.currentKey()
		if err != nil {
			s.backupFailed(err)
			sleep(ctx, keyCheck)
			continue
		}
		next, full := NextBackup(backups, key, s.now())
		if timeline, err := s.timeline(ctx); err != nil {
			s.Logger.Printf("read the timeline: %v", err)
		} else if !OnTimeline(backups, timeline) {
			next, full = s.now().UTC(), true
		}
		s.update(func(st *Status) { st.BaseBackups.NextAt = &next })
		if wait := next.Sub(s.now()); wait > 0 {
			s.sleepUntilKeyChanges(ctx, min(wait, 10*time.Minute), key)
			continue
		}

		args := []string{"backup-push", "--add-user-data", UserData(key)}
		if full {
			args = append(args, "--full")
		}
		if err := s.switchWAL(ctx); err != nil {
			s.Logger.Printf("switch the WAL segment before the base backup: %v", err)
		}
		s.update(func(st *Status) { st.BaseBackups.Running = true })
		_, err = s.WALG.Run(ctx, 6*time.Hour, nil, nil, append(args, s.PGData)...)
		s.update(func(st *Status) { st.BaseBackups.Running = false })
		if err != nil {
			s.backupFailed(err)
			sleep(ctx, 10*time.Minute)
			continue
		}
		s.update(func(st *Status) { st.BaseBackups.LastError = "" })
		s.Logger.Printf("base backup done with the key %s", ShortKey(key))
		s.applyRetention(ctx)
		select {
		case s.verified <- struct{}{}:
		default:
		}
	}
}

// keyCheck is how often the sidecar looks at the mounted public key: the
// kubelet updates the file in place when the Secret changes.
const keyCheck = time.Minute

// currentKey is the fingerprint of the mounted public key, recorded in the
// status with the moment it first appeared.
func (s *Sidecar) currentKey() (string, error) {
	key, err := FileFingerprint(s.KeyFile)
	if err != nil {
		return "", fmt.Errorf("read the public key: %w", err)
	}
	now := s.now().UTC()
	s.update(func(st *Status) {
		if st.Key != key {
			st.Key, st.KeySince = key, &now
		}
	})
	return key, nil
}

// sleepUntilKeyChanges sleeps for d, or less when the mounted key stops being key.
func (s *Sidecar) sleepUntilKeyChanges(ctx context.Context, d time.Duration, key string) {
	deadline := s.now().Add(d)
	for ctx.Err() == nil {
		left := deadline.Sub(s.now())
		if left <= 0 {
			return
		}
		sleep(ctx, min(left, keyCheck))
		if current, err := s.currentKey(); err == nil && current != key {
			return
		}
	}
}

// switchWAL closes the current segment. WAL-G names a base backup after the
// segment it starts in, so on an idle database a second backup in the same
// segment is refused as already existing.
func (s *Sidecar) switchWAL(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, s.DSN)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	_, err = conn.Exec(ctx, "select pg_switch_wal()")
	return err
}

// timeline is the timeline Postgres writes on now.
func (s *Sidecar) timeline(ctx context.Context) (uint32, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, s.DSN)
	if err != nil {
		return 0, err
	}
	defer conn.Close(ctx)
	var timeline uint32
	err = conn.QueryRow(ctx, "select timeline_id from pg_control_checkpoint()").Scan(&timeline)
	return timeline, err
}

// OnTimeline says whether the newest base backup is on timeline. None is, when
// there is none; a backup whose name says no timeline is taken as on it.
func OnTimeline(backups []BaseBackup, timeline uint32) bool {
	if len(backups) == 0 {
		return false
	}
	segment, ok := ParseSegment(backups[len(backups)-1].WALFileName)
	return !ok || segment.Timeline == timeline
}

const postgresDSN = "host=127.0.0.1 port=5432 user=supabase_admin dbname=postgres sslmode=disable"

func (s *Sidecar) waitForPostgres(ctx context.Context) bool {
	for ctx.Err() == nil {
		pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		conn, err := pgx.Connect(pingCtx, s.DSN)
		if err == nil {
			_ = conn.Close(pingCtx)
			cancel()
			return true
		}
		cancel()
		sleep(ctx, 5*time.Second)
	}
	return false
}

func (s *Sidecar) backupFailed(err error) {
	s.Logger.Printf("base backup: %v", err)
	s.update(func(st *Status) { st.BaseBackups.LastError = err.Error() })
}

func (s *Sidecar) recordBackups(backups []BaseBackup) {
	s.update(func(st *Status) {
		st.BaseBackups.Count = len(backups)
		st.BaseBackups.Newest, st.BaseBackups.NewestAt, st.BaseBackups.OldestAt = "", nil, nil
		st.BaseBackups.NewestKey = ""
		if len(backups) == 0 {
			return
		}
		oldest, newest := backups[0].FinishTime.UTC(), backups[len(backups)-1].FinishTime.UTC()
		st.BaseBackups.Newest = backups[len(backups)-1].Name
		st.BaseBackups.NewestKey = backups[len(backups)-1].Key()
		st.BaseBackups.NewestAt, st.BaseBackups.OldestAt = &newest, &oldest
	})
}

// NextBackup is when the next base backup is due and whether it must be full:
// now and full when there is none or the newest is not encrypted with key (one
// made before the key was recorded counts as another key), a day after the
// newest otherwise.
func NextBackup(backups []BaseBackup, key string, now time.Time) (time.Time, bool) {
	if len(backups) == 0 || backups[len(backups)-1].Key() != key {
		return now.UTC(), true
	}
	return backups[len(backups)-1].FinishTime.Add(BackupInterval).UTC(), false
}

// RetentionCutoff is the oldest second a restore must still reach.
func RetentionCutoff(now time.Time) time.Time { return now.Add(-Retention).UTC() }

// RetentionTarget is the start of the backup a restore to the cutoff starts from,
// for wal-g delete before, which keeps it and all newer ones. False: none is that old.
func RetentionTarget(backups []BaseBackup, cutoff time.Time) (time.Time, bool) {
	for i := len(backups) - 1; i >= 0; i-- {
		if backups[i].FinishTime.After(cutoff) {
			continue
		}
		start := backups[i].StartTime
		if start.IsZero() {
			start = backups[i].FinishTime
		}
		return start.UTC().Truncate(time.Second), true
	}
	return time.Time{}, false
}

// applyRetention deletes what no restore inside the window needs: everything
// before the base backup a restore to the cutoff starts from, and before the
// full backup that one is a delta of.
func (s *Sidecar) applyRetention(ctx context.Context) {
	cutoff := RetentionCutoff(s.now())
	backups, err := s.WALG.ListBackups(ctx)
	if err != nil {
		s.Logger.Printf("retention: %v", err)
	} else if before, ok := RetentionTarget(backups, cutoff); ok {
		if _, err := s.WALG.Run(ctx, 30*time.Minute, nil, nil, "delete", "before", "FIND_FULL", before.Format(time.RFC3339), "--confirm"); err != nil {
			s.Logger.Printf("retention: %v", err)
		}
	}
	bundles, err := s.WALG.ListObjects(ctx, BundleFolder)
	if err != nil {
		s.Logger.Printf("retention of the bundles: %v", err)
		return
	}
	for _, name := range expiredBefore(bundles, cutoff) {
		if _, err := s.WALG.Run(ctx, 5*time.Minute, nil, nil, "st", "rm", BundleFolder+name); err != nil {
			s.Logger.Printf("retention of %s: %v", name, err)
		}
	}
}

// bundleLoop uploads the keys whenever they or the public key change, checking
// once a minute.
func (s *Sidecar) bundleLoop(ctx context.Context) {
	var uploaded uploadedBundle
	for ctx.Err() == nil {
		current, err := s.uploadBundle(ctx, uploaded)
		now := s.now().UTC()
		s.update(func(st *Status) {
			if err != nil {
				st.Bundle.Problem = err.Error()
				return
			}
			st.Bundle.Problem, st.Bundle.CheckedAt = "", &now
			st.Bundle.Uploaded, st.Bundle.Key = current.name, current.key
		})
		if err == nil {
			uploaded = current
		}
		sleep(ctx, time.Minute)
	}
}

// uploadedBundle is the last copy of the keys the sidecar uploaded.
type uploadedBundle struct {
	name, digest, key string
}

func (s *Sidecar) uploadBundle(ctx context.Context, uploaded uploadedBundle) (uploadedBundle, error) {
	key, err := s.currentKey()
	if err != nil {
		return uploadedBundle{}, err
	}
	bundle, err := CollectBundle(s.Ref, s.SecretDirs, s.CustomDir)
	if err != nil {
		return uploadedBundle{}, err
	}
	data, digest, err := bundle.Encode()
	if err != nil {
		return uploadedBundle{}, err
	}
	if digest == uploaded.digest && key == uploaded.key {
		return uploaded, nil
	}
	name := BundleName(s.now(), digest)
	if _, err := s.WALG.Run(ctx, 5*time.Minute, bytes.NewReader(data), nil, "st", "put", "--no-compress", "--read-stdin", BundleFolder+name); err != nil {
		return uploadedBundle{}, err
	}
	s.Logger.Printf("keys uploaded as %s with the key %s", name, ShortKey(key))
	return uploadedBundle{name: name, digest: digest, key: key}, nil
}

// verifyLoop checks once an hour, and after every base backup, that the archive
// has no hole between the oldest base backup and the newest pushed segment.
func (s *Sidecar) verifyLoop(ctx context.Context) {
	sleep(ctx, 2*time.Minute)
	for ctx.Err() == nil {
		s.verify(ctx)
		select {
		case <-ctx.Done():
		case <-s.verified:
		case <-time.After(time.Hour):
		}
	}
}

func (s *Sidecar) verify(ctx context.Context) {
	s.mu.Lock()
	last, haveBackup := s.status.WAL.LastPushed, s.status.BaseBackups.Count > 0
	s.mu.Unlock()
	segment, ok := ParseSegment(last)
	if !ok || !haveBackup {
		return
	}
	result, err := s.WALG.Run(ctx, 10*time.Minute, nil, nil, "wal-verify", "integrity", "--json",
		"--timeline", fmt.Sprint(segment.Timeline), "--lsn", segment.VerifyLSN())
	now := s.now().UTC()
	if err != nil {
		s.Logger.Printf("wal-verify: %v", err)
		return
	}
	problem := readVerify(result.Stdout)
	if problem != "" {
		s.Logger.Printf("the archive has a hole: %s", problem)
	}
	s.update(func(st *Status) { st.Integrity.CheckedAt, st.Integrity.Problem = &now, problem })
}

// serveStatus answers GET /status on StatusPort with what status gives, until
// ctx ends.
func serveStatus(ctx context.Context, logger *log.Logger, status func() any) {
	server := &http.Server{
		Addr:              fmt.Sprintf(":%d", StatusPort),
		ReadHeaderTimeout: 5 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/status" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(status())
		}),
	}
	go func() {
		<-ctx.Done()
		_ = server.Close()
	}()
	go func() {
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Printf("status server: %v", err)
		}
	}()
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

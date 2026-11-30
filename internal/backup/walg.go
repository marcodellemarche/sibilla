package backup

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
)

// WALG runs the wal-g binary with one install's settings for one path in the
// bucket.
type WALG struct {
	Binary string
	Env    []string
	// Reload, when set, rereads the environment before every run, so new
	// credentials in the mounted Secret need no restart.
	Reload func() ([]string, error)
}

// NewWALG is wal-g for the objects under path.
func NewWALG(settings Settings, path string) WALG {
	return WALG{Binary: "wal-g", Env: settings.Env(path)}
}

// Result is what one wal-g run printed.
type Result struct {
	Stdout []byte
	Stderr []byte
}

// LastError is the last line wal-g logged as an error, or its last line.
func (r Result) LastError() string {
	lines := strings.Split(strings.TrimSpace(string(r.Stderr)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.HasPrefix(lines[i], "ERROR:") {
			return strings.TrimSpace(lines[i])
		}
	}
	return strings.TrimSpace(lines[len(lines)-1])
}

// ErrTimeout is a wal-g run cut short: WAL-G retries a corrupted object
// forever, so every run has a deadline of ours.
var ErrTimeout = errors.New("backup: wal-g did not finish in time")

// Run runs wal-g with args, stdin and extra environment, and stops it after
// timeout. A non-zero exit is an error carrying wal-g's last error line.
func (w WALG) Run(ctx context.Context, timeout time.Duration, stdin io.Reader, extraEnv []string, args ...string) (Result, error) {
	var stdout bytes.Buffer
	result, err := w.run(ctx, timeout, stdin, &stdout, extraEnv, args)
	result.Stdout = stdout.Bytes()
	return result, err
}

// Stream runs wal-g like Run, writing what it prints to stdout as it comes.
func (w WALG) Stream(ctx context.Context, timeout time.Duration, stdout io.Writer, args ...string) error {
	_, err := w.run(ctx, timeout, nil, stdout, nil, args)
	return err
}

func (w WALG) run(ctx context.Context, timeout time.Duration, stdin io.Reader, stdout io.Writer, extraEnv []string, args []string) (Result, error) {
	env := w.Env
	if w.Reload != nil {
		reloaded, err := w.Reload()
		if err != nil {
			return Result{}, err
		}
		env = reloaded
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, w.Binary, args...)
	cmd.Env = append(append(os.Environ(), env...), extraEnv...)
	cmd.Stdin = stdin
	var stderr bytes.Buffer
	cmd.Stdout = stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = 5 * time.Second
	err := cmd.Run()
	result := Result{Stderr: stderr.Bytes()}
	if ctx.Err() == context.DeadlineExceeded {
		return result, fmt.Errorf("%w: wal-g %s after %s: %s", ErrTimeout, args[0], timeout, result.LastError())
	}
	if err != nil {
		return result, fmt.Errorf("wal-g %s: %s", strings.Join(args, " "), result.LastError())
	}
	return result, nil
}

// BaseBackup is one entry of wal-g backup-list --detail --json.
type BaseBackup struct {
	Name        string    `json:"backup_name"`
	WALFileName string    `json:"wal_file_name"`
	StartTime   time.Time `json:"start_time"`
	FinishTime  time.Time `json:"finish_time"`
	StartLSN    uint64    `json:"start_lsn"`
	FinishLSN   uint64    `json:"finish_lsn"`
	Compressed  int64     `json:"compressed_size"`
	// UserData is what backup-push --add-user-data wrote; see Key.
	UserData json.RawMessage `json:"user_data,omitempty"`
}

// Delta says whether the backup is a delta of another one.
func (b BaseBackup) Delta() bool { return strings.Contains(b.Name, "_D_") }

// ListBackups is the base backups, oldest first. None is not an error.
func (w WALG) ListBackups(ctx context.Context) ([]BaseBackup, error) {
	result, err := w.Run(ctx, 2*time.Minute, nil, nil, "backup-list", "--detail", "--json")
	if err != nil {
		if strings.Contains(string(result.Stderr), "No backups found") {
			return nil, nil
		}
		return nil, err
	}
	out := bytes.TrimSpace(result.Stdout)
	if len(out) == 0 {
		return nil, nil
	}
	var backups []BaseBackup
	if err := json.Unmarshal(out, &backups); err != nil {
		return nil, fmt.Errorf("backup: read the backup list: %w", err)
	}
	sort.Slice(backups, func(i, j int) bool { return backups[i].FinishTime.Before(backups[j].FinishTime) })
	return backups, nil
}

// Object is one object of a wal-g st ls listing.
type Object struct {
	Name     string
	Size     int64
	Modified time.Time
}

// ListObjects lists the objects in a folder of the bucket.
func (w WALG) ListObjects(ctx context.Context, folder string) ([]Object, error) {
	result, err := w.Run(ctx, 5*time.Minute, nil, nil, "st", "ls", folder)
	if err != nil {
		return nil, err
	}
	return ParseListing(result.Stdout)
}

// ParseListing reads the table wal-g st ls prints: a header, then one line per
// entry with its type, size, a four-field time and its name.
func ParseListing(text []byte) ([]Object, error) {
	var objects []Object
	scanner := bufio.NewScanner(bytes.NewReader(text))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 7 || fields[0] != "obj" {
			continue
		}
		size, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("backup: a listing line with size %q", fields[1])
		}
		modified, err := time.Parse("2006-01-02 15:04:05.999999999 -0700", strings.Join(fields[2:5], " "))
		if err != nil {
			return nil, fmt.Errorf("backup: a listing line with time %q: %w", strings.Join(fields[2:6], " "), err)
		}
		objects = append(objects, Object{Name: fields[len(fields)-1], Size: size, Modified: modified.UTC()})
	}
	return objects, scanner.Err()
}

// WALSegments picks the WAL segments out of a wal_005 listing, keyed by their
// file name without the compression extension.
func WALSegments(objects []Object) map[Segment]Object {
	segments := map[Segment]Object{}
	for _, object := range objects {
		if segment, ok := ParseSegment(trimCompression(object.Name)); ok {
			segments[segment] = object
		}
	}
	return segments
}

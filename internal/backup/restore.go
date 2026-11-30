package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
)

// The stock image's postgres user and group, which own everything on the volume.
const (
	PostgresUID = 100
	PostgresGID = 101
)

// The folders of a project's volume, as the operator lays it out, plus our spool.
const (
	DataDir   = "postgres-data"
	CustomDir = "postgres-custom"
	SpoolDir  = "wal-spool"
)

// ServePort is where the restore pod's WAL server listens, on loopback only.
const ServePort = 9188

// Prepare makes the spool, and for a restore the data and custom folders, on
// the volume mounted at root, owned by postgres. It runs as root.
func Prepare(root string, dirs ...string) error {
	return prepareOwned(root, PostgresUID, PostgresGID, dirs...)
}

func prepareOwned(root string, uid, gid int, dirs ...string) error {
	for _, dir := range dirs {
		path := filepath.Join(root, dir)
		mode := os.FileMode(0o700)
		if dir == CustomDir {
			mode = 0o755
		}
		if err := os.MkdirAll(path, mode); err != nil {
			return err
		}
		if err := os.Chown(path, uid, gid); err != nil {
			return err
		}
		if err := os.Chmod(path, mode); err != nil {
			return err
		}
	}
	return nil
}

// CopySelf puts this binary where the Postgres container can run it as its
// restore_command.
func CopySelf(destination string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	data, err := os.ReadFile(self)
	if err != nil {
		return err
	}
	return os.WriteFile(destination, data, 0o755)
}

// FetchBase writes the base backup and the custom folder a restore starts from
// onto the volume at root, and the recovery.signal that makes Postgres replay.
// A volume that already holds a cluster is refused: a restore never overwrites.
func FetchBase(ctx context.Context, walg WALG, root, backupName, bundleName string, timeout time.Duration) error {
	data := filepath.Join(root, DataDir)
	if err := fetchData(ctx, walg, data, backupName, timeout); err != nil {
		return err
	}
	raw, err := walg.Run(ctx, 5*time.Minute, nil, nil, "st", "cat", "--decrypt", BundleFolder+bundleName)
	if err != nil {
		return fmt.Errorf("fetching the keys %s: %w", BundleFolder+bundleName, err)
	}
	var bundle Bundle
	if err := json.Unmarshal(raw.Stdout, &bundle); err != nil {
		return fmt.Errorf("reading the keys %s: %w", bundleName, err)
	}
	if err := bundle.WriteCustom(filepath.Join(root, CustomDir), PostgresUID, PostgresGID); err != nil {
		return fmt.Errorf("writing /etc/postgresql-custom: %w", err)
	}
	return markRecovery(data)
}

// FetchData writes the base backup into data, an empty folder, and the
// recovery.signal: all a database without keys of ours needs, the platform's.
func FetchData(ctx context.Context, walg WALG, data, backupName string, timeout time.Duration) error {
	if err := fetchData(ctx, walg, data, backupName, timeout); err != nil {
		return err
	}
	return markRecovery(data)
}

func fetchData(ctx context.Context, walg WALG, data, backupName string, timeout time.Duration) error {
	if _, err := os.Stat(filepath.Join(data, "PG_VERSION")); err == nil {
		return fmt.Errorf("%s already holds a cluster", data)
	}
	if _, err := walg.Run(ctx, timeout, nil, nil, "backup-fetch", data, backupName); err != nil {
		return fmt.Errorf("fetching the base backup %s: %w", backupName, err)
	}
	return nil
}

func markRecovery(data string) error {
	if err := os.WriteFile(filepath.Join(data, "recovery.signal"), nil, 0o600); err != nil {
		return err
	}
	return os.Chmod(data, 0o700)
}

// WALServer serves the archive to the restore_command over loopback, one
// segment at a time with a deadline, and knows which names the archive has, so
// "not there" is a fast answer and a failed fetch is never mistaken for one.
type WALServer struct {
	WALG         WALG
	FetchTimeout time.Duration
	Logger       *log.Logger
	names        map[string]bool
	dir          string
}

// Load lists the archive once, before Postgres asks for anything.
func (w *WALServer) Load(ctx context.Context, dir string) error {
	objects, err := w.WALG.ListObjects(ctx, "wal_005/")
	if err != nil {
		return err
	}
	w.names = map[string]bool{}
	for _, object := range objects {
		w.names[trimCompression(object.Name)] = true
	}
	w.dir = dir
	return nil
}

// trimCompression drops the extension WAL-G adds, from history and backup
// files too.
func trimCompression(name string) string {
	for _, ext := range []string{".zst", ".lz4", ".br", ".lzma", ".gz"} {
		if strings.HasSuffix(name, ext) {
			return strings.TrimSuffix(name, ext)
		}
	}
	return name
}

func (w *WALServer) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/wal/")
	if name == r.URL.Path || strings.Contains(name, "/") || !w.names[name] {
		http.NotFound(rw, r)
		return
	}
	path := filepath.Join(w.dir, name)
	defer os.Remove(path)
	if _, err := w.WALG.Run(r.Context(), w.FetchTimeout, nil, nil, "wal-fetch", name, path); err != nil {
		w.Logger.Printf("FAILED fetching wal_005/%s: %v", name, err)
		http.Error(rw, err.Error(), http.StatusBadGateway)
		return
	}
	file, err := os.Open(path)
	if err != nil {
		http.Error(rw, err.Error(), http.StatusInternalServerError)
		return
	}
	defer file.Close()
	w.Logger.Printf("served %s", name)
	_, _ = io.Copy(rw, file)
}

// FetchWAL is the restore_command. Exit 1 means "not in the archive"; any other
// failure exits above 125, so Postgres aborts the recovery instead of ending it.
func FetchWAL(name, destination string) int {
	client := &http.Client{Timeout: 30 * time.Minute}
	url := fmt.Sprintf("http://127.0.0.1:%d/wal/%s", ServePort, name)
	response, err := client.Get(url)
	// The server starts next to Postgres, not before it: give it two minutes.
	for wait := 0; err != nil && wait < 120; wait++ {
		time.Sleep(time.Second)
		response, err = client.Get(url)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "wal-fetch %s: %v\n", name, err)
		return 255
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return 1
	}
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		fmt.Fprintf(os.Stderr, "wal-fetch %s: %s %s\n", name, response.Status, strings.TrimSpace(string(body)))
		return 255
	}
	partial := destination + ".partial"
	file, err := os.Create(partial)
	if err != nil {
		fmt.Fprintf(os.Stderr, "wal-fetch %s: %v\n", name, err)
		return 255
	}
	if _, err := io.Copy(file, response.Body); err != nil {
		file.Close()
		fmt.Fprintf(os.Stderr, "wal-fetch %s: %v\n", name, err)
		return 255
	}
	if err := file.Close(); err != nil {
		return 255
	}
	if err := os.Rename(partial, destination); err != nil {
		fmt.Fprintf(os.Stderr, "wal-fetch %s: %v\n", name, err)
		return 255
	}
	return 0
}

// RecoveredLine starts the line the restore pod prints once Postgres promoted;
// the admin command reads the time after it.
const RecoveredLine = "RECOVERED last replayed commit at "

// RestoreDSN reaches a project's Postgres in its restore pod.
const RestoreDSN = postgresDSN

// WaitForPromotion waits for Postgres to leave recovery, then stops it cleanly.
// The pod shares its process namespace, so the postmaster is ours to signal.
func WaitForPromotion(ctx context.Context, pgdata, dsn string, logger *log.Logger) error {
	seenRunning := false
	for ctx.Err() == nil {
		_, pidErr := os.Stat(filepath.Join(pgdata, "postmaster.pid"))
		if pidErr == nil {
			seenRunning = true
		} else if seenRunning {
			return errors.New("postgres stopped before the recovery finished: see the postgres container's log")
		}
		done, replayed, err := promoted(ctx, dsn)
		if err == nil && done {
			logger.Printf("%s%s", RecoveredLine, replayed)
			return stopPostgres(ctx, pgdata)
		}
		sleep(ctx, 2*time.Second)
	}
	return ctx.Err()
}

func promoted(ctx context.Context, dsn string) (bool, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return false, "", err
	}
	defer conn.Close(ctx)
	var recovering bool
	var replayed *time.Time
	if err := conn.QueryRow(ctx, "select pg_is_in_recovery(), pg_last_xact_replay_timestamp()").Scan(&recovering, &replayed); err != nil {
		return false, "", err
	}
	if recovering {
		return false, "", nil
	}
	if _, err := conn.Exec(ctx, "checkpoint"); err != nil {
		return false, "", err
	}
	if replayed == nil {
		return true, "none", nil
	}
	return true, replayed.UTC().Format(time.RFC3339Nano), nil
}

func stopPostgres(ctx context.Context, pgdata string) error {
	data, err := os.ReadFile(filepath.Join(pgdata, "postmaster.pid"))
	if err != nil {
		return fmt.Errorf("read the postmaster's pid: %w", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(strings.SplitN(string(data), "\n", 2)[0]))
	if err != nil {
		return fmt.Errorf("read the postmaster's pid: %w", err)
	}
	// SIGINT is a fast shutdown: a checkpoint, then the volume is clean.
	if err := syscall.Kill(pid, syscall.SIGINT); err != nil {
		return fmt.Errorf("stop Postgres: %w", err)
	}
	for ctx.Err() == nil {
		if _, err := os.Stat(filepath.Join(pgdata, "postmaster.pid")); errors.Is(err, os.ErrNotExist) {
			return nil
		}
		sleep(ctx, time.Second)
	}
	return ctx.Err()
}

package backup

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// The platform database runs the stock Postgres image, whose postgres user and
// group are 999. Its superuser is sibilla, trusted on loopback.
const (
	PlatformUID  = 999
	PlatformGID  = 999
	PlatformUser = "sibilla"
	PlatformDSN  = "host=127.0.0.1 port=5432 user=" + PlatformUser + " dbname=postgres sslmode=disable"
)

// PlatformArchiveFolder holds one archive per database, by system identifier: a
// new install's database would otherwise overwrite the segments of the one before.
const PlatformArchiveFolder = "archive/"

// PlatformArchivePath is the archive of the platform database whose system
// identifier is id.
func PlatformArchivePath(prefix, id string) string {
	return PlatformPath(prefix) + "/" + PlatformArchiveFolder + id
}

// PlatformEnv is the environment WAL-G runs with for the platform database's
// objects under path. The last value of a variable is the one a process gets.
func (s Settings) PlatformEnv(path string) []string {
	return append(s.Env(path), "PGUSER="+PlatformUser)
}

// DatabaseID waits for Postgres to answer on dsn and reads its system
// identifier.
func DatabaseID(ctx context.Context, dsn string) (string, error) {
	for {
		id, err := readDatabaseID(ctx, dsn)
		if err == nil {
			return id, nil
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("read the system identifier: %w", err)
		case <-time.After(5 * time.Second):
		}
	}
}

func readDatabaseID(ctx context.Context, dsn string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return "", err
	}
	defer conn.Close(ctx)
	var id string
	err = conn.QueryRow(ctx, "select system_identifier::text from pg_control_system()").Scan(&id)
	return id, err
}

// ParseFolders reads the folders out of a wal-g st ls listing, without the
// trailing slash.
func ParseFolders(text []byte) []string {
	var folders []string
	scanner := bufio.NewScanner(bytes.NewReader(text))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 || fields[0] != "dir" {
			continue
		}
		if name := strings.Trim(fields[len(fields)-1], "/"); name != "" {
			folders = append(folders, name)
		}
	}
	sort.Strings(folders)
	return folders
}

// ListPlatformArchives lists the system identifiers that have an archive under
// the platform path the WALG points at.
func ListPlatformArchives(ctx context.Context, walg WALG) ([]string, error) {
	result, err := walg.Run(ctx, 5*time.Minute, nil, nil, "st", "ls", PlatformArchiveFolder)
	if err != nil {
		return nil, err
	}
	return ParseFolders(result.Stdout), nil
}

// ChooseArchive picks the archive a restore of the platform database reads:
// the one named by from, or the only one there is. With several and no from it
// refuses and names them, current being the database running now.
func ChooseArchive(archives []string, from, current string) (string, string) {
	if from != "" {
		for _, archive := range archives {
			if archive == from {
				return archive, ""
			}
		}
		return "", fmt.Sprintf("there is no archive of the database %s; the bucket has %s", from, describeArchives(archives, current))
	}
	switch len(archives) {
	case 0:
		return "", "there is no archive of the platform database in the bucket"
	case 1:
		return archives[0], ""
	}
	return "", fmt.Sprintf("the bucket has %s: name the one to restore with --restore-from", describeArchives(archives, current))
}

func describeArchives(archives []string, current string) string {
	if len(archives) == 0 {
		return "none"
	}
	described := make([]string, len(archives))
	for i, archive := range archives {
		described[i] = archive
		if archive == current {
			described[i] += " (the database running now)"
		}
	}
	return "the archives of " + strings.Join(described, ", ")
}

// MakePlatformPlan decides a restore of the platform database to target from
// the archive under the WALG's path.
func MakePlatformPlan(ctx context.Context, walg WALG, target Target) (Plan, error) {
	return planArchive(ctx, walg, target)
}

// The folders of the platform database's volume: its data and spool, the ones
// a restore recovers into, and where the ones a restore replaced are kept.
const (
	PlatformDataDir   = "data"
	RestoringDataDir  = "restoring-data"
	RestoringSpoolDir = "restoring-wal-spool"
	ReplacedSuffix    = ".before-restore"
	RestoredMarker    = "restored"
)

// PreparePlatform runs as root before the platform database starts: it puts a
// finished restore in place of the database (SwapRestored) and makes the spool.
func PreparePlatform(root string) (bool, error) {
	swapped, err := SwapRestored(root)
	if err != nil {
		return false, err
	}
	return swapped, prepareOwned(root, PlatformUID, PlatformGID, SpoolDir)
}

// PreparePlatformRestore runs as root before a restore of the platform
// database: it clears what an earlier restore that did not finish left, and
// makes the empty folders this one recovers into.
func PreparePlatformRestore(root string) error {
	for _, name := range []string{RestoredMarker, RestoringDataDir, RestoringSpoolDir} {
		if err := os.RemoveAll(filepath.Join(root, name)); err != nil {
			return err
		}
	}
	return prepareOwned(root, PlatformUID, PlatformGID, RestoringDataDir, RestoringSpoolDir)
}

// MarkRestored says the recovery in root's restoring folders finished and
// Postgres stopped cleanly, which is what SwapRestored waits for.
func MarkRestored(root string) error {
	return os.WriteFile(filepath.Join(root, RestoredMarker), nil, 0o600)
}

// SwapRestored puts a finished restore's data and spool in place of the volume's,
// which move aside; the old spool belongs to the replaced database's archive.
func SwapRestored(root string) (bool, error) {
	marker := filepath.Join(root, RestoredMarker)
	if _, err := os.Stat(marker); errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	// Each step checks first, so a start cut half way finishes the swap.
	for _, pair := range []struct{ current, restored string }{
		{PlatformDataDir, RestoringDataDir},
		{SpoolDir, RestoringSpoolDir},
	} {
		restored := filepath.Join(root, pair.restored)
		if _, err := os.Stat(restored); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return false, err
		}
		current, aside := filepath.Join(root, pair.current), filepath.Join(root, pair.current+ReplacedSuffix)
		if _, err := os.Stat(current); err == nil {
			if err := os.RemoveAll(aside); err != nil {
				return false, err
			}
			if err := os.Rename(current, aside); err != nil {
				return false, err
			}
		}
		if err := os.Rename(restored, current); err != nil {
			return false, err
		}
	}
	return true, os.Remove(marker)
}

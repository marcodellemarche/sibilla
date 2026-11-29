// Package backup is what Sibilla adds around WAL-G (decision 0024): the
// sidecar, its status, the restore plan and the restore's own pieces.
package backup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The files of the backup Secret. The engine copies the platform's one into
// every project namespace, where only the backup sidecar mounts it.
const (
	FileEndpoint        = "endpoint"
	FileBucket          = "bucket"
	FileRegion          = "region"
	FilePrefix          = "prefix"
	FileAccessKeyID     = "access-key-id"
	FileSecretAccessKey = "secret-access-key"
	FilePublicKey       = "public-key.asc"
	// FilePrivateKey is only in the Secret a restore makes, while it runs.
	FilePrivateKey = "private-key.asc"
)

// Settings is where the backups of one install go.
type Settings struct {
	Endpoint        string
	Bucket          string
	Region          string
	Prefix          string
	AccessKeyID     string
	SecretAccessKey string
	// KeyPath is the armored OpenPGP key: the public one on a running install,
	// the private one during a restore.
	KeyPath string
}

// ErrNotConfigured is a directory without backup settings: backups are off.
var ErrNotConfigured = errors.New("backup: no backup settings")

// ReadSettings reads the Secret's files from dir. An empty keyFile reads no
// key, which is enough to list and verify but not to push or fetch.
func ReadSettings(dir, keyFile string) (Settings, error) {
	read := func(name string) (string, error) {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(data)), nil
	}
	endpoint, err := read(FileEndpoint)
	if errors.Is(err, os.ErrNotExist) {
		return Settings{}, ErrNotConfigured
	}
	if err != nil {
		return Settings{}, fmt.Errorf("backup: read %s: %w", FileEndpoint, err)
	}
	settings := Settings{Endpoint: endpoint}
	for name, target := range map[string]*string{
		FileBucket:          &settings.Bucket,
		FileRegion:          &settings.Region,
		FilePrefix:          &settings.Prefix,
		FileAccessKeyID:     &settings.AccessKeyID,
		FileSecretAccessKey: &settings.SecretAccessKey,
	} {
		value, err := read(name)
		if err != nil {
			return Settings{}, fmt.Errorf("backup: read %s: %w", name, err)
		}
		*target = value
	}
	if keyFile != "" {
		settings.KeyPath = filepath.Join(dir, keyFile)
		if _, err := os.Stat(settings.KeyPath); err != nil {
			return Settings{}, fmt.Errorf("backup: the key %s: %w", keyFile, err)
		}
	}
	return settings, settings.validate()
}

func (s Settings) validate() error {
	var missing []string
	for name, value := range map[string]string{
		FileEndpoint: s.Endpoint, FileBucket: s.Bucket, FileRegion: s.Region,
		FilePrefix: s.Prefix, FileAccessKeyID: s.AccessKeyID, FileSecretAccessKey: s.SecretAccessKey,
	} {
		if value == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("backup: empty settings: %s", strings.Join(missing, ", "))
	}
	return nil
}

// ProjectPath is one project's place in the bucket: the install's prefix lets
// two installs share a bucket, the ref keeps two WAL histories apart.
func ProjectPath(prefix, ref string) string {
	return strings.Trim(prefix, "/") + "/projects/" + ref
}

// ArchivePath is the archive of one backend of a project. The first backend's
// is the project's path and a later one's adds its generation: a new backend
// starts at timeline 1 again, so its segments would take the old one's names.
func ArchivePath(prefix, ref string, generation int) string {
	if generation <= 1 {
		return ProjectPath(prefix, ref)
	}
	return fmt.Sprintf("%s-%d", ProjectPath(prefix, ref), generation)
}

// GenerationEnv names the sidecar's variable with its backend's generation. A
// pod without it is the first backend's.
const GenerationEnv = "SIBILLA_BACKEND_GENERATION"

// ParseGeneration reads GenerationEnv's value.
func ParseGeneration(value string) (int, error) {
	if strings.TrimSpace(value) == "" {
		return 1, nil
	}
	generation, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || generation < 1 {
		return 0, fmt.Errorf("backup: %s is %q, not a generation", GenerationEnv, value)
	}
	return generation, nil
}

// PlatformPath is where the platform database's dumps live.
func PlatformPath(prefix string) string { return strings.Trim(prefix, "/") + "/platform" }

// Env is the environment WAL-G runs with for the objects under path.
func (s Settings) Env(path string) []string {
	env := []string{
		"WALG_S3_PREFIX=s3://" + s.Bucket + "/" + strings.Trim(path, "/"),
		"AWS_ENDPOINT=" + s.Endpoint,
		"AWS_REGION=" + s.Region,
		"AWS_ACCESS_KEY_ID=" + s.AccessKeyID,
		"AWS_SECRET_ACCESS_KEY=" + s.SecretAccessKey,
		// Garage and other S3-compatible stores take path-style addresses, and a bucket name
		// with a dot breaks a virtual-hosted one under TLS.
		"AWS_S3_FORCE_PATH_STYLE=true",
		"WALG_COMPRESSION_METHOD=zstd",
		// Six deltas, then a full: with a base backup a day, a full a week.
		"WALG_DELTA_MAX_STEPS=6",
		"PGHOST=127.0.0.1",
		"PGPORT=5432",
		"PGUSER=supabase_admin",
		"PGDATABASE=postgres",
		"HOME=/tmp",
	}
	if s.KeyPath != "" {
		env = append(env, "WALG_PGP_KEY_PATH="+s.KeyPath)
	}
	return env
}

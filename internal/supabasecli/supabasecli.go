// Package supabasecli finds the official Supabase CLI this build is pinned to:
// the one SIBILLA_SUPABASE_CLI names, the copy in the cache, or a download of
// the pinned release, checked by checksum before anything is unpacked.
package supabasecli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// maxBinary bounds what comes out of the archive: the pinned binary is about
// 140 MB, and anything far bigger is not it.
const maxBinary = 512 << 20

// maxArchive bounds the download itself.
const maxArchive = 512 << 20

// Env is the environment variable that points at a binary of the person's own.
const Env = "SIBILLA_SUPABASE_CLI"

// Pins are the versions and checksums of deploy/versions.env.
type Pins struct {
	Version   string
	Checksums map[string]string
}

// ReleaseURL is where the archive of one platform is published.
func ReleaseURL(version, goos, goarch string) string {
	return fmt.Sprintf("https://github.com/supabase/cli/releases/download/v%s/supabase_%s_%s_%s.tar.gz",
		version, version, goos, goarch)
}

// CacheDir is where a downloaded copy lives:
// $XDG_CACHE_HOME/sibilla/supabase-cli/<version>-<os>-<arch>, else the same
// under ~/.cache.
func CacheDir(version, goos, goarch string) (string, error) {
	base := strings.TrimSpace(os.Getenv("XDG_CACHE_HOME"))
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("cannot find the home directory for the cache: %w", err)
		}
		base = filepath.Join(home, ".cache")
	}
	return filepath.Join(base, "sibilla", "supabase-cli", fmt.Sprintf("%s-%s-%s", version, goos, goarch)), nil
}

// Finder resolves the binary once and then remembers it.
type Finder struct {
	Pins Pins
	GOOS string
	// Arch is the architecture in the release's own names.
	Arch string
	// Step is the download's step, which the CLI prints on stderr. It is a
	// function so this package knows nothing of the terminal.
	Step func(message string) Stepper
	// Getenv reads the environment, so a test can set SIBILLA_SUPABASE_CLI.
	Getenv func(string) string
	// Client fetches the archive; nil means the default one.
	Client *http.Client
}

// Stepper is one step of the CLI: it ends with the message of what happened.
type Stepper interface {
	Done(message string)
	Failed(message string)
}

// New is the finder of this build, for the platform it runs on.
func New(pins Pins, step func(string) Stepper) *Finder {
	return &Finder{
		Pins:   pins,
		GOOS:   runtime.GOOS,
		Arch:   runtime.GOARCH,
		Step:   step,
		Getenv: os.Getenv,
	}
}

// ErrNoPin is a platform this build has no archive for.
type ErrNoPin struct {
	GOOS, GOARCH string
}

func (e ErrNoPin) Error() string {
	return fmt.Sprintf("no pinned official CLI for %s/%s", e.GOOS, e.GOARCH)
}

// ErrVersion is a binary whose own --version is not the pin.
type ErrVersion struct {
	Path string
	Want string
	Got  string
}

func (e ErrVersion) Error() string {
	if e.Got == "" {
		return fmt.Sprintf("%s is not the official Supabase CLI %s: it printed no version", e.Path, e.Want)
	}
	return fmt.Sprintf("%s is the official Supabase CLI %s, this sibilla runs %s", e.Path, e.Got, e.Want)
}

// ErrChecksum is an archive that is not the pinned one.
type ErrChecksum struct {
	URL  string
	Want string
	Got  string
}

func (e ErrChecksum) Error() string {
	return fmt.Sprintf("the archive downloaded from %s has sha256 %s, the pin is %s", e.URL, e.Got, e.Want)
}

// ErrDownload is a download that did not finish.
type ErrDownload struct {
	URL string
	Err error
}

func (e ErrDownload) Error() string {
	return fmt.Sprintf("cannot download %s: %v", e.URL, e.Err)
}

func (e ErrDownload) Unwrap() error { return e.Err }

// ErrExtract is an archive without the one binary it should hold.
type ErrExtract struct {
	URL string
	Err error
}

func (e ErrExtract) Error() string {
	return fmt.Sprintf("the archive from %s does not hold the supabase binary: %v", e.URL, e.Err)
}

func (e ErrExtract) Unwrap() error { return e.Err }

// Path is the binary to run: SIBILLA_SUPABASE_CLI when it is set, the copy in
// the cache, or a fresh download of the pinned release. The variable comes
// first, because it is the way out of every other failure here, a platform with
// no pin included.
func (f *Finder) Path() (string, error) {
	if chosen := strings.TrimSpace(f.Getenv(Env)); chosen != "" {
		absolute, err := filepath.Abs(chosen)
		if err != nil {
			return "", fmt.Errorf("cannot make %s=%s absolute: %w", Env, chosen, err)
		}
		if err := f.checkVersion(absolute); err != nil {
			return "", err
		}
		return absolute, nil
	}

	if _, pinned := f.Pins.Checksums[f.GOOS+"/"+f.Arch]; !pinned || f.Pins.Version == "" {
		return "", ErrNoPin{GOOS: f.GOOS, GOARCH: f.Arch}
	}
	checksum := f.Pins.Checksums[f.GOOS+"/"+f.Arch]

	dir, err := CacheDir(f.Pins.Version, f.GOOS, f.Arch)
	if err != nil {
		return "", err
	}
	binary := filepath.Join(dir, "supabase")
	if info, err := os.Stat(binary); err == nil && info.Mode().IsRegular() {
		return binary, nil
	}

	url := ReleaseURL(f.Pins.Version, f.GOOS, f.Arch)
	step := Stepper(noStep{})
	if f.Step != nil {
		step = f.Step("downloading the official Supabase CLI " + f.Pins.Version)
	}
	if err := f.download(url, checksum, dir, binary); err != nil {
		step.Failed("cannot download the official Supabase CLI " + f.Pins.Version)
		return "", err
	}
	step.Done("the official Supabase CLI " + f.Pins.Version + " is in " + binary)
	return binary, nil
}

// noStep is the step of a finder with nothing to print to.
type noStep struct{}

func (noStep) Done(string)   {}
func (noStep) Failed(string) {}

// checkVersion runs the binary's own --version, which is the only thing that
// says a copy at a path is the one this build is pinned to.
func (f *Finder) checkVersion(path string) error {
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("cannot run %s=%s: %w", Env, path, err)
	}
	command := exec.Command(path, "--version")
	command.Env = append(os.Environ(),
		"SUPABASE_NO_UPDATE_NOTIFIER=1",
		"SUPABASE_TELEMETRY_DISABLED=1",
		"DO_NOT_TRACK=1",
	)
	var out bytes.Buffer
	command.Stdout = &out
	command.Stderr = io.Discard
	if err := command.Run(); err != nil {
		return fmt.Errorf("cannot run %s=%s: %w", Env, path, err)
	}
	line, _, _ := strings.Cut(strings.TrimSpace(out.String()), "\n")
	if got := strings.TrimSpace(line); got != f.Pins.Version {
		return ErrVersion{Path: path, Want: f.Pins.Version, Got: got}
	}
	return nil
}

// download fetches the archive, checks it, takes the one binary out and renames
// it into place. The temporary file each run writes keeps a download that dies
// halfway from ever being run, and two first runs at once from colliding.
func (f *Finder) download(url, checksum, dir, binary string) error {
	client := f.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Minute}
	}
	response, err := client.Get(url)
	if err != nil {
		return ErrDownload{URL: url, Err: err}
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return ErrDownload{URL: url, Err: fmt.Errorf("the server answered %s", response.Status)}
	}

	archive, err := io.ReadAll(io.LimitReader(response.Body, maxArchive+1))
	if err != nil {
		return ErrDownload{URL: url, Err: err}
	}
	if len(archive) > maxArchive {
		return ErrDownload{URL: url, Err: errors.New("the archive is over the size limit")}
	}
	sum := sha256.Sum256(archive)
	if got := hex.EncodeToString(sum[:]); got != checksum {
		return ErrChecksum{URL: url, Want: checksum, Got: got}
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("cannot create %s: %w", dir, err)
	}
	contents, err := extract(archive)
	if err != nil {
		return ErrExtract{URL: url, Err: err}
	}

	temporary, err := os.CreateTemp(dir, ".supabase.*")
	if err != nil {
		return fmt.Errorf("cannot write the binary in %s: %w", dir, err)
	}
	name := temporary.Name()
	defer os.Remove(name)
	if _, err := temporary.Write(contents); err != nil {
		temporary.Close()
		return fmt.Errorf("cannot write the binary in %s: %w", dir, err)
	}
	if err := temporary.Chmod(0o755); err != nil {
		temporary.Close()
		return fmt.Errorf("cannot make the binary in %s executable: %w", dir, err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("cannot write the binary in %s: %w", dir, err)
	}
	if err := os.Rename(name, binary); err != nil {
		return fmt.Errorf("cannot put the binary at %s: %w", binary, err)
	}
	return nil
}

// extract takes the supabase binary out of the release archive and nothing else:
// a second file, or one that is not the binary, is an error.
func extract(archive []byte) ([]byte, error) {
	uncompressed, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, err
	}
	defer uncompressed.Close()

	reader := tar.NewReader(uncompressed)
	var binary []byte
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if header.Typeflag != tar.TypeReg || filepath.Base(header.Name) != "supabase" {
			return nil, fmt.Errorf("it holds %q, not the supabase binary alone", header.Name)
		}
		if binary != nil {
			return nil, fmt.Errorf("it holds more than one supabase binary")
		}
		contents, err := io.ReadAll(io.LimitReader(reader, maxBinary+1))
		if err != nil {
			return nil, err
		}
		if len(contents) > maxBinary {
			return nil, fmt.Errorf("the binary is over the size limit")
		}
		binary = contents
	}
	if binary == nil {
		return nil, errors.New("it holds no supabase binary")
	}
	return binary, nil
}

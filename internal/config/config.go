// Package config is what `sibilla login` writes and every other command reads:
// the platform, the official CLI's profile, the access token and the certificate
// authority, when there is one.
package config

import (
	"bytes"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// The files of the configuration directory.
const (
	platformFile = "platform.json"
	profileFile  = "profile.yaml"
	tokenFile    = "token"
	caFile       = "ca.crt"
	// combinedFile is our authority and the caller's in one file, which is what
	// NODE_EXTRA_CA_CERTS can name: it reads a single path.
	combinedFile = "ca-combined.crt"
)

// profileName is the profile's name in the official CLI's file. It is ours, so a
// person's own supabase profiles are never touched.
const profileName = "sibilla"

// Platform is what platform.json holds: the address a person typed and the
// address the platform knows them by.
type Platform struct {
	Address string `json:"address"`
	Email   string `json:"email"`
}

// CLIProfile is the official CLI's YAML profile. The fields are written by hand
// because the file has four keys and a YAML encoder would be a dependency for
// nothing.
type CLIProfile struct {
	Name         string
	APIURL       string
	DashboardURL string
	ProjectHost  string
}

// Dir is where the configuration lives: $SIBILLA_CONFIG_DIR, else
// $XDG_CONFIG_HOME/sibilla, else ~/.config/sibilla.
func Dir() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("SIBILLA_CONFIG_DIR")); dir != "" {
		return dir, nil
	}
	if dir := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); dir != "" {
		return filepath.Join(dir, "sibilla"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot find the home directory for the configuration: %w", err)
	}
	return filepath.Join(home, ".config", "sibilla"), nil
}

// ErrNotSignedIn is a configuration directory with no platform in it.
var ErrNotSignedIn = errors.New("not signed in")

// Paths are the files of one configuration directory.
type Paths struct {
	Dir      string
	Platform string
	Profile  string
	Token    string
	CA       string
	Combined string
}

// PathsFor is the file set of one directory.
func PathsFor(dir string) Paths {
	return Paths{
		Dir:      dir,
		Platform: filepath.Join(dir, platformFile),
		Profile:  filepath.Join(dir, profileFile),
		Token:    filepath.Join(dir, tokenFile),
		CA:       filepath.Join(dir, caFile),
		Combined: filepath.Join(dir, combinedFile),
	}
}

// ours are the files we write, which is what logout removes and nothing else.
func (p Paths) ours() []string {
	return []string{p.Platform, p.Profile, p.Token, p.CA, p.Combined}
}

// ReadPlatform reads platform.json. A directory with none is ErrNotSignedIn.
func ReadPlatform(dir string) (Platform, error) {
	contents, err := os.ReadFile(PathsFor(dir).Platform)
	if errors.Is(err, os.ErrNotExist) {
		return Platform{}, ErrNotSignedIn
	}
	if err != nil {
		return Platform{}, fmt.Errorf("cannot read %s: %w", PathsFor(dir).Platform, err)
	}
	var platform Platform
	if err := json.Unmarshal(contents, &platform); err != nil {
		return Platform{}, fmt.Errorf("%s is not valid JSON: %w", PathsFor(dir).Platform, err)
	}
	if platform.Address == "" || platform.Email == "" {
		return Platform{}, fmt.Errorf("%s names no address or no email", PathsFor(dir).Platform)
	}
	return platform, nil
}

// ReadToken reads the access token of a signed-in platform.
func ReadToken(dir string) (string, error) {
	contents, err := os.ReadFile(PathsFor(dir).Token)
	if errors.Is(err, os.ErrNotExist) {
		return "", ErrNotSignedIn
	}
	if err != nil {
		return "", fmt.Errorf("cannot read %s: %w", PathsFor(dir).Token, err)
	}
	token := strings.TrimSpace(string(contents))
	if token == "" {
		return "", ErrNotSignedIn
	}
	return token, nil
}

// ReadCA returns the certificate authority file when there is one, and "" when
// there is none.
func ReadCA(dir string) (string, error) {
	path := PathsFor(dir).CA
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("cannot read %s: %w", path, err)
	}
	return path, nil
}

// Save writes a signed-in configuration, every file private and renamed into
// place at the end with the token last, so a run that dies halfway leaves no
// address with another platform's token.
func Save(dir string, platform Platform, profile CLIProfile, token string, ca []byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("cannot create %s: %w", dir, err)
	}
	// Also when it already exists with a wider mode.
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("cannot make %s private: %w", dir, err)
	}

	paths := PathsFor(dir)
	encodedPlatform, err := json.Marshal(platform)
	if err != nil {
		return fmt.Errorf("cannot encode the platform: %w", err)
	}

	// Every file is written under a temporary name first, so a run that dies
	// while it prepares them changes nothing.
	type pending struct {
		path      string
		temporary string
	}
	var prepared []pending
	defer func() {
		for _, one := range prepared {
			os.Remove(one.temporary)
		}
	}()
	for _, write := range []struct {
		path    string
		content []byte
	}{
		{paths.Platform, append(encodedPlatform, '\n')},
		{paths.Profile, profile.Bytes()},
		{paths.CA, ca},
		{paths.Token, []byte(token + "\n")},
	} {
		if write.path == paths.CA && len(ca) == 0 {
			continue
		}
		temporary, err := prepare(write.path, write.content)
		if err != nil {
			return err
		}
		prepared = append(prepared, pending{path: write.path, temporary: temporary})
	}

	// The old token goes before the new files land, so the platform, the
	// profile and the token are never a mix of two logins, and the token is the
	// last one in.
	if err := remove(paths.Token); err != nil {
		return err
	}
	// The joined file is of the login that made it, never of this one.
	if err := remove(paths.Combined); err != nil {
		return err
	}
	if len(ca) == 0 {
		if err := remove(paths.CA); err != nil {
			return err
		}
	}

	for _, one := range prepared {
		if err := os.Rename(one.temporary, one.path); err != nil {
			return fmt.Errorf("cannot write %s: %w", one.path, err)
		}
	}
	return nil
}

// Clear removes what a login wrote, and the directory only when that leaves it
// empty: a file somebody else put there stays, and so does a directory with one
// in it.
func Clear(dir string) error {
	paths := PathsFor(dir)
	for _, path := range paths.ours() {
		if err := remove(path); err != nil {
			return err
		}
	}
	// The temporary files of a run that died mid-write.
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("cannot read %s: %w", dir, err)
	}
	for _, entry := range entries {
		if isOurs(entry.Name()) && strings.HasPrefix(entry.Name(), ".") {
			if err := remove(filepath.Join(dir, entry.Name())); err != nil {
				return err
			}
		}
	}
	if err := os.Remove(dir); err != nil && !errors.Is(err, os.ErrNotExist) && !isNotEmpty(err) {
		return fmt.Errorf("cannot remove %s: %w", dir, err)
	}
	return nil
}

// isOurs says whether a file name is one a login writes, with or without the
// leading dot of a temporary name.
func isOurs(name string) bool {
	trimmed := strings.TrimPrefix(name, ".")
	for _, file := range []string{platformFile, profileFile, tokenFile, caFile, combinedFile} {
		if trimmed == file || strings.HasPrefix(trimmed, file+".") {
			return true
		}
	}
	return false
}

func isNotEmpty(err error) bool {
	return errors.Is(err, syscall.ENOTEMPTY) || errors.Is(err, syscall.EEXIST)
}

// remove deletes one file, and a file that is not there is not an error.
func remove(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("cannot remove %s: %w", path, err)
	}
	return nil
}

// SaveCombined writes our certificate authority and the caller's into the one
// file NODE_EXTRA_CA_CERTS can name, and returns its path.
func SaveCombined(dir, ours, theirs string) (string, error) {
	first, err := os.ReadFile(ours)
	if err != nil {
		return "", fmt.Errorf("cannot read %s: %w", ours, err)
	}
	second, err := os.ReadFile(theirs)
	if err != nil {
		return "", fmt.Errorf("cannot read NODE_EXTRA_CA_CERTS=%s: %w", theirs, err)
	}
	path := PathsFor(dir).Combined
	joined := append(append(append([]byte{}, first...), '\n'), second...)
	if err := WriteFile(path, joined); err != nil {
		return "", err
	}
	return path, nil
}

// WriteFile writes one private file through a temporary name and a rename, which
// is how every file of the configuration lands.
func WriteFile(path string, content []byte) error {
	return writeFile(path, content)
}

// writeFile writes one private file through a temporary name in the same
// directory and a rename, so a reader never sees half of it.
func writeFile(path string, content []byte) error {
	temporary, err := prepare(path, content)
	if err != nil {
		return err
	}
	defer os.Remove(temporary)
	if err := os.Rename(temporary, path); err != nil {
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	return nil
}

// prepare writes the content beside the file it is for and hands back the
// temporary name, ready to be renamed into place.
func prepare(path string, content []byte) (string, error) {
	file, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return "", fmt.Errorf("cannot write %s: %w", path, err)
	}
	temporary := file.Name()
	if err := file.Chmod(0o600); err != nil {
		file.Close()
		os.Remove(temporary)
		return "", fmt.Errorf("cannot make %s private: %w", path, err)
	}
	if _, err := file.Write(content); err != nil {
		file.Close()
		os.Remove(temporary)
		return "", fmt.Errorf("cannot write %s: %w", path, err)
	}
	if err := file.Close(); err != nil {
		os.Remove(temporary)
		return "", fmt.Errorf("cannot write %s: %w", path, err)
	}
	return temporary, nil
}

// Bytes is the profile file the official CLI reads: four keys, no quoting
// needed because every value is an address we built ourselves.
func (p CLIProfile) Bytes() []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "name: %s\n", p.Name)
	fmt.Fprintf(&b, "api_url: %s\n", p.APIURL)
	fmt.Fprintf(&b, "dashboard_url: %s\n", p.DashboardURL)
	fmt.Fprintf(&b, "project_host: %s\n", p.ProjectHost)
	return b.Bytes()
}

// ProfileFor is the official CLI's profile of one platform address: the API is
// api.<host>, the console console.<host>, and the project host carries no port
// because the CLI appends the port it reaches the platform on.
func ProfileFor(address Address) CLIProfile {
	return CLIProfile{
		Name:         profileName,
		APIURL:       address.API(),
		DashboardURL: address.Console(),
		ProjectHost:  address.Host(),
	}
}

// CertificatesIn says whether a PEM file holds at least one certificate, which
// is what --ca refuses to accept without.
func CertificatesIn(contents []byte) bool {
	for {
		var block *pem.Block
		block, contents = pem.Decode(contents)
		if block == nil {
			return false
		}
		if block.Type == "CERTIFICATE" {
			if _, err := x509.ParseCertificate(block.Bytes); err == nil {
				return true
			}
		}
	}
}

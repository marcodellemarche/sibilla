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
)

// The files of the configuration directory.
const (
	platformFile = "platform.json"
	profileFile  = "profile.yaml"
	tokenFile    = "token"
	caFile       = "ca.crt"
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
}

// PathsFor is the file set of one directory.
func PathsFor(dir string) Paths {
	return Paths{
		Dir:      dir,
		Platform: filepath.Join(dir, platformFile),
		Profile:  filepath.Join(dir, profileFile),
		Token:    filepath.Join(dir, tokenFile),
		CA:       filepath.Join(dir, caFile),
	}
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

// Save writes a signed-in configuration: every file private, each through a
// temporary name and a rename. A login without a certificate authority removes
// the one an earlier login wrote.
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
	writes := []struct {
		path    string
		content []byte
	}{
		{paths.Platform, append(encodedPlatform, '\n')},
		{paths.Profile, profile.Bytes()},
		{paths.Token, []byte(token + "\n")},
	}
	for _, write := range writes {
		if err := writeFile(write.path, write.content); err != nil {
			return err
		}
	}

	if len(ca) == 0 {
		if err := os.Remove(paths.CA); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("cannot remove %s: %w", paths.CA, err)
		}
		return nil
	}
	return writeFile(paths.CA, ca)
}

// Clear removes the configuration, so `sibilla logout` leaves nothing of a
// platform behind. A directory that is not there is not an error.
func Clear(dir string) error {
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("cannot remove %s: %w", dir, err)
	}
	return nil
}

// writeFile writes one private file through a temporary name in the same
// directory and a rename, so a reader never sees half of it.
func writeFile(path string, content []byte) error {
	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	temporary := file.Name()
	defer os.Remove(temporary)

	if err := file.Chmod(0o600); err != nil {
		file.Close()
		return fmt.Errorf("cannot make %s private: %w", path, err)
	}
	if _, err := file.Write(content); err != nil {
		file.Close()
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	if err := os.Rename(temporary, path); err != nil {
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	return nil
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

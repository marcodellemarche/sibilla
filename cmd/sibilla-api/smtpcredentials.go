package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// The Secret sibilla-smtp's keys, which are the files it is mounted as.
const (
	smtpUserFile       = "user"
	smtpPasswordFile   = "password"
	smtpCAFile         = "ca.crt"
	smtpGenerationFile = "generation"
)

// smtpCredentials is what the Secret sibilla-smtp holds.
type smtpCredentials struct {
	User     string
	Password string
	CAPEM    string
	// Generation is the value the install drew when it wrote these, and an
	// empty one is a Secret from an install that drew none.
	Generation string
}

// readSMTPCredentials reads the credentials from the directory the Secret is
// mounted at. Missing or empty means none; files without a user stop the API.
func readSMTPCredentials(dir string) (smtpCredentials, error) {
	if dir == "" {
		return smtpCredentials{}, nil
	}
	entries, err := os.ReadDir(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return smtpCredentials{}, nil
	case err != nil:
		return smtpCredentials{}, fmt.Errorf("read the mail credentials: %w", err)
	case len(entries) == 0:
		return smtpCredentials{}, nil
	}
	read := func(name string) (string, error) {
		value, err := os.ReadFile(filepath.Join(dir, name))
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		if err != nil {
			return "", fmt.Errorf("read the mail credentials: %w", err)
		}
		return string(value), nil
	}

	var credentials smtpCredentials
	if credentials.User, err = read(smtpUserFile); err != nil {
		return smtpCredentials{}, err
	}
	// Not trimmed: a password may start or end with a space, and the Secret
	// holds exactly what the operator gave.
	if credentials.Password, err = read(smtpPasswordFile); err != nil {
		return smtpCredentials{}, err
	}
	if credentials.CAPEM, err = read(smtpCAFile); err != nil {
		return smtpCredentials{}, err
	}
	if credentials.Generation, err = read(smtpGenerationFile); err != nil {
		return smtpCredentials{}, err
	}
	credentials.User = strings.TrimSpace(credentials.User)
	credentials.Generation = strings.TrimSpace(credentials.Generation)
	if credentials.User == "" {
		return smtpCredentials{}, fmt.Errorf("%s holds no %s: the mail credentials are incomplete", dir, smtpUserFile)
	}
	if credentials.Password == "" {
		return smtpCredentials{}, fmt.Errorf("%s holds no %s: the mail credentials are incomplete", dir, smtpPasswordFile)
	}
	if credentials.Generation == "" {
		return smtpCredentials{}, fmt.Errorf("%s holds no %s: the install that wrote it is older than this API", dir, smtpGenerationFile)
	}
	return credentials, nil
}

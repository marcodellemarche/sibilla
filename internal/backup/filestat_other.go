//go:build !linux

package backup

import (
	"errors"
	"os"
)

// Storage's volume is only ever read on Linux; elsewhere a file's change time
// is its modification time and it has no attributes.
func statFile(path string) (fileStat, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return fileStat{}, err
	}
	return fileStat{size: info.Size(), mode: info.Mode().Perm(), modified: info.ModTime()}, nil
}

func userXattrs(string) (map[string][]byte, error) { return nil, nil }

func setXattrs(_ string, attrs map[string][]byte) error {
	if len(attrs) > 0 {
		return errors.New("backup: extended attributes are written only on Linux")
	}
	return nil
}

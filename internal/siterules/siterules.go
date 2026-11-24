// Package siterules is what a site deploy may hold: the limits and the path
// rules of docs/spec/sites.md, shared by the API that stores a deploy and the
// CLI that builds one, which have to agree.
package siterules

import (
	"path"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The limits of one site deploy. They keep one upload from filling the platform
// database, which holds every deploy's bodies.
const (
	MaxUpload   = 100 << 20
	MaxUnpacked = 100 << 20
	MaxFile     = 25 << 20
	MaxFiles    = 5000
	MaxPath     = 1024
	// Overhead bounds what comes out of gzip and is not a file's content:
	// headers, PAX records and padding, about 3 KiB for a file with a long path.
	Overhead = 24 << 20
)

const (
	// IndexFile has to be at the root of every deploy.
	IndexFile = "index.html"
	// ReservedPath is the top-level folder the platform keeps for itself: what a
	// site uploads there is refused, and nothing under it is served.
	ReservedPath = "_sibilla"
)

// Refused is a path the platform does not store, and the reason. Its message is
// what the API answers and what the CLI prints, so both say the same thing.
type Refused struct {
	Path   string
	Reason string
}

func (r *Refused) Error() string {
	if r.Path == "" {
		return r.Reason
	}
	return r.Path + ": " + r.Reason
}

func refuse(where, reason string) error { return &Refused{Path: where, Reason: reason} }

// Clean returns an entry's path as it is stored, and the reason it is refused. A
// leading ./ is dropped; everything else has to be a plain relative path under
// the site's root.
func Clean(name string) (string, error) {
	if name == "" {
		return "", refuse("", "an entry of the archive has no name")
	}
	if len(name) > MaxPath {
		return "", refuse("", "a path in the archive is longer than "+itoa(MaxPath)+" bytes")
	}
	if !utf8.ValidString(name) {
		return "", refuse("", "a path in the archive is not valid UTF-8")
	}
	cleaned := strings.TrimPrefix(name, "./")
	cleaned = strings.TrimSuffix(cleaned, "/")
	if cleaned == "" {
		return "", refuse(name, "the archive's root is not a file")
	}
	if strings.HasPrefix(cleaned, "/") {
		return "", refuse(cleaned, "a path in the archive cannot be absolute")
	}
	if strings.Contains(cleaned, "\\") {
		return "", refuse(cleaned, "a path in the archive cannot hold a backslash")
	}
	for _, r := range cleaned {
		if r < 0x20 || r == 0x7f {
			return "", refuse(cleaned, "a path in the archive cannot hold a control character")
		}
	}

	segments := strings.Split(cleaned, "/")
	for i, segment := range segments {
		switch segment {
		case "":
			return "", refuse(cleaned, "a path in the archive cannot hold an empty segment")
		case ".", "..":
			return "", refuse(cleaned, "a path in the archive cannot climb out of it")
		}
		// A dot file in a built folder is a leftover (.env, .git). Only
		// .well-known at the root is meant to be public.
		if strings.HasPrefix(segment, ".") && !(i == 0 && segment == ".well-known") {
			return "", refuse(cleaned, "a path in the archive cannot hold a segment starting with a dot")
		}
	}
	if segments[0] == ReservedPath {
		return "", refuse(cleaned, "the folder "+ReservedPath+" belongs to the platform")
	}
	// path.Clean would collapse these; the checks above refuse them instead of
	// silently storing one path for two entries.
	if path.Clean(cleaned) != cleaned {
		return "", refuse(cleaned, "a path in the archive must be spelled plainly")
	}
	return cleaned, nil
}

func itoa(value int) string { return strconv.Itoa(value) }

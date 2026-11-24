package main

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"sibilla/internal/config"
	"sibilla/internal/siterules"
)

// The Finder's own files are left out in silence, because nobody meant to deploy
// them; any other dot file is refused instead, so nobody believes it was sent.
const (
	macStoreFile  = ".DS_Store"
	macResourceIn = "._"
)

// siteFolder is a built folder checked against the rules of the platform, ready
// to be written as the archive a deploy takes.
type siteFolder struct {
	entries []siteEntry
	bytes   int64
}

// siteEntry is one regular file of the folder, by its path in the deploy.
type siteEntry struct {
	path string
	full string
	size int64
}

// scanSiteFolder checks everything that can be checked without the platform and
// answers the files to send, in path order. Every refusal it finds is reported in
// one error, so a person fixes the folder once.
func scanSiteFolder(folder string) (*siteFolder, error) {
	root, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return nil, &config.Error{
			Message: fmt.Sprintf("cannot read %s", folder),
			Hint:    "pass the built folder, the one that holds index.html",
		}
	}

	found := &siteFolder{}
	var refused []string
	var files int

	var walk func(dir, prefix string) error
	walk = func(dir, prefix string) error {
		children, err := os.ReadDir(dir)
		if err != nil {
			return &config.Error{
				Message: fmt.Sprintf("cannot read the folder %s", displayPath(prefix)),
				Hint:    "check the permissions of the built folder",
			}
		}
		for _, child := range children {
			name := child.Name()
			if name == macStoreFile || strings.HasPrefix(name, macResourceIn) {
				continue
			}
			rel := name
			if prefix != "" {
				rel = prefix + "/" + name
			}
			full := filepath.Join(dir, name)

			if child.IsDir() {
				if err := walk(full, rel); err != nil {
					return err
				}
				continue
			}
			if !child.Type().IsRegular() {
				refused = append(refused, rel+" (only regular files can be deployed)")
				continue
			}
			cleaned, err := siterules.Clean(rel)
			if err != nil {
				refused = append(refused, rel+" ("+refusalReason(err)+")")
				continue
			}
			info, err := child.Info()
			if err != nil {
				return &config.Error{
					Message: fmt.Sprintf("cannot read %s", rel),
					Hint:    "check the permissions of the built folder",
				}
			}
			files++
			if files > siterules.MaxFiles {
				return &config.Error{
					Message: fmt.Sprintf("the folder holds more than %d files, which is what a deploy takes", siterules.MaxFiles),
					Hint:    "leave the files the app does not need out of the built folder",
				}
			}
			if info.Size() > siterules.MaxFile {
				return &config.Error{
					Message: fmt.Sprintf("%s is %s, and one file can be at most %s", rel, mib(info.Size()), mib(siterules.MaxFile)),
					Hint:    "leave that file out of the built folder, or split it",
				}
			}
			found.bytes += info.Size()
			if found.bytes > siterules.MaxUnpacked {
				return &config.Error{
					Message: fmt.Sprintf("the folder is over the %s a deploy takes", mib(siterules.MaxUnpacked)),
					Hint:    "leave the files the app does not need out of the built folder",
				}
			}
			found.entries = append(found.entries, siteEntry{path: cleaned, full: full, size: info.Size()})
		}
		return nil
	}

	if err := walk(root, ""); err != nil {
		return nil, err
	}
	if len(refused) > 0 {
		return nil, refusedPaths(refused)
	}
	sort.Slice(found.entries, func(i, j int) bool { return found.entries[i].path < found.entries[j].path })

	for _, entry := range found.entries {
		if entry.path == siterules.IndexFile {
			return found, nil
		}
	}
	return nil, &config.Error{
		Message: "index.html is missing",
		Hint:    "pass the built folder itself, not the folder that holds it",
	}
}

// refusedPaths is one error for every path the platform would not take, at most
// ten of them and how many more.
func refusedPaths(refused []string) error {
	const shown = 10
	listed := refused
	more := ""
	if len(listed) > shown {
		more = fmt.Sprintf(", and %d more", len(listed)-shown)
		listed = listed[:shown]
	}
	word := "paths"
	if len(refused) == 1 {
		word = "path"
	}
	return &config.Error{
		Message: fmt.Sprintf("the folder holds %d %s a deploy cannot take: %s%s", len(refused), word, strings.Join(listed, ", "), more),
		Hint:    "remove them from the built folder and run sibilla deploy again",
	}
}

// refusalReason is the rule a path broke, without the path it names.
func refusalReason(err error) string {
	var refusal *siterules.Refused
	if errors.As(err, &refusal) {
		return refusal.Reason
	}
	return err.Error()
}

func displayPath(path string) string {
	if path == "" {
		return "."
	}
	return path
}

func mib(bytes int64) string {
	return fmt.Sprintf("%.1f MiB", float64(bytes)/(1<<20))
}

// errArchiveTooLarge is the compressed body passing its limit while it is
// written, which is the one limit only the bytes can tell.
var errArchiveTooLarge = errors.New("the archive is over the limit")

// archive writes the folder as the gzipped tar a deploy takes, into a temporary
// file unlinked as soon as it is open, so no exit leaves it behind. Entries are in
// path order, with one mode and no times: the same folder gives the same bytes.
func (f *siteFolder) archive() (*os.File, int64, error) {
	file, err := os.CreateTemp("", "sibilla-site-*.tar.gz")
	if err != nil {
		return nil, 0, fmt.Errorf("cannot write the archive: %w", err)
	}
	if err := os.Remove(file.Name()); err != nil {
		_ = file.Close()
		return nil, 0, fmt.Errorf("cannot write the archive: %w", err)
	}

	bounded := &boundedWriter{w: file, limit: siterules.MaxUpload}
	packed := gzip.NewWriter(bounded)
	packed.Header.OS = 255
	entries := tar.NewWriter(packed)

	fail := func(err error) (*os.File, int64, error) {
		_ = file.Close()
		if errors.Is(err, errArchiveTooLarge) {
			return nil, 0, &config.Error{
				Message: fmt.Sprintf("the folder is over the %s a deploy takes even compressed", mib(siterules.MaxUpload)),
				Hint:    "leave the files the app does not need out of the built folder",
			}
		}
		return nil, 0, err
	}

	for _, entry := range f.entries {
		if err := writeSiteEntry(entries, entry); err != nil {
			return fail(err)
		}
	}
	if err := entries.Close(); err != nil {
		return fail(err)
	}
	if err := packed.Close(); err != nil {
		return fail(err)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return fail(fmt.Errorf("cannot read the archive back: %w", err))
	}
	return file, bounded.written, nil
}

// writeSiteEntry writes one file of the folder into the archive, holding one
// chunk of it at a time.
func writeSiteEntry(archive *tar.Writer, entry siteEntry) error {
	file, err := os.Open(entry.full)
	if err != nil {
		return &config.Error{
			Message: fmt.Sprintf("cannot read %s", entry.path),
			Hint:    "check the permissions of the built folder",
		}
	}
	defer file.Close()

	header := &tar.Header{
		Typeflag: tar.TypeReg,
		Name:     entry.path,
		Size:     entry.size,
		Mode:     0o644,
		Format:   tar.FormatPAX,
	}
	if err := archive.WriteHeader(header); err != nil {
		return fmt.Errorf("cannot write %s into the archive: %w", entry.path, err)
	}

	written, err := io.CopyN(archive, file, entry.size)
	if err != nil {
		if errors.Is(err, io.EOF) {
			return changedSize(entry.path)
		}
		return fmt.Errorf("cannot read %s: %w", entry.path, err)
	}
	if written != entry.size {
		return changedSize(entry.path)
	}
	// One byte more means the file grew under the read, which the header has
	// already promised otherwise.
	var extra [1]byte
	if n, _ := file.Read(extra[:]); n > 0 {
		return changedSize(entry.path)
	}
	return nil
}

// changedSize is the error of a file that is not the size it was when the folder
// was checked, which would make the archive disagree with its own headers.
func changedSize(path string) error {
	return &config.Error{
		Message: fmt.Sprintf("%s changed while it was being read", path),
		Hint:    "run sibilla deploy again once the build has finished",
	}
}

// boundedWriter stops the archive at the compressed limit instead of filling the
// disk with it.
type boundedWriter struct {
	w       io.Writer
	limit   int64
	written int64
}

func (b *boundedWriter) Write(p []byte) (int, error) {
	if b.written+int64(len(p)) > b.limit {
		return 0, errArchiveTooLarge
	}
	n, err := b.w.Write(p)
	b.written += int64(n)
	return n, err
}

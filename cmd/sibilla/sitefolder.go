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
	"strconv"
	"strings"
	"syscall"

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
	refused := &refusals{}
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
			rel := name
			if prefix != "" {
				rel = prefix + "/" + name
			}
			// The Finder's own files are left out in silence, but only when they
			// are files: a folder of that name is not one of its leftovers.
			if child.Type().IsRegular() && (name == macStoreFile || strings.HasPrefix(name, macResourceIn)) {
				continue
			}

			cleaned, err := siterules.Clean(rel)
			if err != nil {
				// A folder refused by its own name is one entry, not its whole
				// tree: .git holds thousands of files nobody meant to deploy.
				refused.add(refusalForPerson(err))
				continue
			}
			if child.IsDir() {
				if err := walk(filepath.Join(dir, name), cleaned); err != nil {
					return err
				}
				continue
			}

			// A directory entry already says what a path is, so a symlink, a
			// socket and a FIFO are refused here, without being opened at all.
			if !child.Type().IsRegular() {
				refused.add(cleaned + ": only regular files can be deployed")
				continue
			}

			file, info, err := openSiteFile(filepath.Join(dir, name), cleaned)
			if err != nil {
				var refusal *config.Error
				if errors.As(err, &refusal) && refusal.Status == refusedFileStatus {
					refused.add(refusal.Message)
					continue
				}
				return err
			}
			size := info.Size()
			_ = file.Close()

			files++
			switch {
			case files > siterules.MaxFiles:
				refused.addOnce("the folder holds more than " + itoa(siterules.MaxFiles) + " files, which is what a deploy takes")
			case size > siterules.MaxFile:
				refused.add(fmt.Sprintf("%s is %s, and one file can be at most %s", cleaned, mib(size), mib(siterules.MaxFile)))
			default:
				found.bytes += size
				if found.bytes > siterules.MaxUnpacked {
					refused.addOnce("the folder is over the " + mib(siterules.MaxUnpacked) + " a deploy takes")
					continue
				}
				found.entries = append(found.entries, siteEntry{path: cleaned, full: filepath.Join(dir, name), size: size})
			}
		}
		return nil
	}

	if err := walk(root, ""); err != nil {
		return nil, err
	}
	if err := refused.error(); err != nil {
		return nil, err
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

// refusedFileStatus marks the errors openSiteFile returns about one file of the
// folder, which the scan lists with the rest rather than stopping at.
const refusedFileStatus = -1

// refusals is the list of paths a deploy cannot take, in the order they were
// found, with the limits that hold for the whole folder in it once.
type refusals struct {
	paths []string
	once  map[string]bool
}

func (r *refusals) add(path string) { r.paths = append(r.paths, path) }

// addOnce adds a limit that is about the folder and not a path, so a second file
// over it does not say the same thing twice.
func (r *refusals) addOnce(sentence string) {
	if r.once == nil {
		r.once = map[string]bool{}
	}
	if r.once[sentence] {
		return
	}
	r.once[sentence] = true
	r.paths = append(r.paths, sentence)
}

// error is one error for everything the folder cannot give, at most ten entries
// and then how many more.
func (r *refusals) error() error {
	if len(r.paths) == 0 {
		return nil
	}
	const shown = 10
	listed := r.paths
	more := ""
	if len(listed) > shown {
		more = fmt.Sprintf(", and %d more", len(listed)-shown)
		listed = listed[:shown]
	}
	word := "paths"
	if len(r.paths) == 1 {
		word = "path"
	}
	return &config.Error{
		Message: fmt.Sprintf("the folder holds %d %s a deploy cannot take: %s%s", len(r.paths), word, strings.Join(listed, ", "), more),
		Hint:    "remove them from the built folder and run sibilla deploy again",
	}
}

// refusalForPerson is the rule a path broke, in the words of a folder: whoever
// runs the CLI has no archive to look at.
func refusalForPerson(err error) string {
	var refusal *siterules.Refused
	if errors.As(err, &refusal) {
		return refusal.ForPerson()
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

func itoa(value int) string { return strconv.Itoa(value) }

// openSiteFile opens one file of the folder as a regular file of the size it has,
// without following a symlink and without blocking on a FIFO: a path can become
// either between the scan and the archive.
func openSiteFile(full, shown string) (*os.File, os.FileInfo, error) {
	file, err := os.OpenFile(full, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, nil, &config.Error{
				Message: shown + ": only regular files can be deployed",
				Status:  refusedFileStatus,
			}
		}
		return nil, nil, &config.Error{
			Message: fmt.Sprintf("cannot read %s", shown),
			Hint:    "check the permissions of the built folder",
			Status:  refusedFileStatus,
		}
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, nil, &config.Error{
			Message: fmt.Sprintf("cannot read %s", shown),
			Hint:    "check the permissions of the built folder",
			Status:  refusedFileStatus,
		}
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, nil, &config.Error{
			Message: shown + ": only regular files can be deployed",
			Status:  refusedFileStatus,
		}
	}
	return file, info, nil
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
		return nil, 0, cannotWriteArchive(err)
	}
	if err := os.Remove(file.Name()); err != nil {
		_ = file.Close()
		return nil, 0, cannotWriteArchive(err)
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
		return fail(cannotWriteArchive(err))
	}
	return file, bounded.written, nil
}

// cannotWriteArchive is a temporary file the machine would not write: it is this
// side that failed, not the folder, and the hint says where.
func cannotWriteArchive(err error) error {
	return &config.Error{
		Message: "cannot write the archive of the folder",
		Hint:    "free some space in " + os.TempDir() + " and run sibilla deploy again: " + err.Error(),
	}
}

// writeSiteEntry writes one file of the folder into the archive, holding one
// chunk of it at a time. The file is opened again here, so it is checked again:
// between the scan and now a path can have become a symlink or a FIFO.
func writeSiteEntry(archive *tar.Writer, entry siteEntry) error {
	file, info, err := openSiteFile(entry.full, entry.path)
	if err != nil {
		return err
	}
	defer file.Close()
	if info.Size() != entry.size {
		return changedSize(entry.path)
	}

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
		return unreadable(entry.path, err)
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

// unreadable is a file the folder would not give back, which is the folder's
// failure and not the archive's: they are two different machines.
func unreadable(path string, err error) error {
	return &config.Error{
		Message: fmt.Sprintf("cannot read %s", path),
		Hint:    "check the permissions of the built folder: " + err.Error(),
	}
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

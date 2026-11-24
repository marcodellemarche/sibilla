package main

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
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"sibilla/internal/store"
)

// The limits of one site deploy. They keep one upload from filling the platform
// database, which holds every deploy's bodies.
const (
	maxSiteUpload   = 100 << 20
	maxSiteUnpacked = 100 << 20
	maxSiteFile     = 25 << 20
	maxSiteFiles    = 5000
	maxSitePath     = 1024
	// siteOverhead bounds what comes out of gzip and is not a file's content:
	// headers, PAX records and padding, which compress a thousand times.
	siteOverhead = 8 << 20
)

// siteArchive is an upload spooled to a temporary file: the files it holds, in
// archive order, and the spool they are read from again when the store asks for
// their bodies.
type siteArchive struct {
	files []store.SiteFile
	// spool is the compressed body on disk, removed by Close.
	spool *os.File
}

// Close removes the temporary file the body was spooled to.
func (a *siteArchive) Close() {
	if a.spool == nil {
		return
	}
	_ = a.spool.Close()
	_ = os.Remove(a.spool.Name())
	a.spool = nil
}

// siteUploadError is a refusal of an upload: the status and the message the
// route answers with.
type siteUploadError struct {
	status  int
	message string
}

func (e *siteUploadError) Error() string { return e.message }

func refuseSiteUpload(message string) error {
	return &siteUploadError{status: http.StatusBadRequest, message: message}
}

func refuseSiteUploadSize(message string) error {
	return &siteUploadError{status: http.StatusRequestEntityTooLarge, message: message}
}

// readSiteArchive spools the body to a temporary file and checks the archive in
// it before the database transaction starts, so a slow client holds no
// connection and a broken upload changes nothing.
func readSiteArchive(w http.ResponseWriter, r *http.Request) (*siteArchive, error) {
	if mediaType := r.Header.Get("Content-Type"); mediaType != "application/gzip" {
		return nil, &siteUploadError{status: http.StatusUnsupportedMediaType,
			message: "the deploy must be sent as a gzipped tar, Content-Type: application/gzip"}
	}

	spool, err := os.CreateTemp("", "sibilla-site-*.tar.gz")
	if err != nil {
		return nil, fmt.Errorf("spool the upload: %w", err)
	}
	archive := &siteArchive{spool: spool}

	// MaxBytesReader bounds the compressed body as it arrives. What it unpacks
	// to is bounded separately, while the archive is walked.
	body := http.MaxBytesReader(w, readingBody{body: r.Body}, maxSiteUpload)
	if _, err := io.Copy(spool, body); err != nil {
		archive.Close()
		return nil, spoolFailure(err)
	}
	if err := archive.read(); err != nil {
		archive.Close()
		return nil, err
	}
	return archive, nil
}

// spoolFailure tells a client that sent a body we could not read from a disk of
// ours that could not take it: the first is the client's, the second is ours.
func spoolFailure(err error) error {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return refuseSiteUploadSize("the upload is over the " + itoa(maxSiteUpload>>20) + " MiB limit")
	}
	// MaxBytesReader answers its own error type for a body over the limit and
	// hands the body's own failure through otherwise: a read error is the
	// client's, a write error is the spool's.
	var readErr *readFailure
	if errors.As(err, &readErr) {
		return refuseSiteUpload("the upload could not be read: " + readErr.err.Error())
	}
	return fmt.Errorf("write the upload to the spool: %w", err)
}

// readFailure marks an error that came from reading the request's body.
type readFailure struct{ err error }

func (e *readFailure) Error() string { return e.err.Error() }
func (e *readFailure) Unwrap() error { return e.err }

// readingBody marks every error of the body it wraps as the client's, so
// spoolFailure can tell it from the spool's.
type readingBody struct{ body io.ReadCloser }

func (r readingBody) Read(p []byte) (int, error) {
	n, err := r.body.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		return n, &readFailure{err: err}
	}
	return n, err
}

func (r readingBody) Close() error { return r.body.Close() }

// siteArchiveRead is what one walk over the archive cost: every byte that came
// out of gzip, headers and padding included.
type siteArchiveRead struct {
	unpacked int64
}

// siteEntry is one regular file of the archive.
type siteEntry struct {
	path string
	size int64
}

// read walks the archive once, checking every entry and taking each file's
// digest. The content of a file is held only for as long as hashing it takes.
func (a *siteArchive) read() error {
	walk, err := a.walk(func(entry siteEntry, content io.Reader) error {
		digest, _, err := hashAndCount(content)
		if err != nil {
			return refuseSiteUpload(entry.path + ": the file could not be read: " + err.Error())
		}
		a.files = append(a.files, store.SiteFile{Path: entry.path, SHA256: digest, Size: entry.size})
		return nil
	})
	if err != nil {
		return err
	}
	if walk.unpacked > maxSiteUnpacked+siteOverhead {
		return refuseSiteUploadSize("the archive unpacks to more than " + itoa(maxSiteUnpacked>>20) + " MiB")
	}
	for _, file := range a.files {
		if file.Path == indexFile {
			return nil
		}
	}
	return refuseSiteUpload("index.html is missing: upload the built folder itself, not the folder that holds it")
}

// Bodies hands the content of the files the store asks for over, one at a time,
// reading the spool again: nothing keeps the whole archive in memory.
func (a *siteArchive) Bodies(yield func(sha string, size int64, body []byte) error) error {
	_, err := a.walk(func(entry siteEntry, content io.Reader) error {
		body, err := io.ReadAll(io.LimitReader(content, entry.size+1))
		if err != nil {
			return fmt.Errorf("read %q of the upload again: %w", entry.path, err)
		}
		if int64(len(body)) != entry.size {
			return fmt.Errorf("the upload changed between the two reads of %q", entry.path)
		}
		return yield(store.SiteDigest(body), entry.size, body)
	})
	return err
}

// walk reads the archive from its spool and calls visit for each regular file,
// with a reader over its content. It answers what the walk cost, which is every
// byte that came out of gzip.
func (a *siteArchive) walk(visit func(entry siteEntry, content io.Reader) error) (siteArchiveRead, error) {
	var read siteArchiveRead
	if _, err := a.spool.Seek(0, io.SeekStart); err != nil {
		return read, fmt.Errorf("read the upload again: %w", err)
	}
	unpacked, err := gzip.NewReader(a.spool)
	if err != nil {
		return read, refuseSiteUpload("the upload is not a gzipped tar: " + err.Error())
	}
	defer func() { _ = unpacked.Close() }()

	// Every byte that comes out of gzip is counted, whatever it turns into: a
	// directory entry or a PAX record is not a file's content, and a walk of
	// them is what would otherwise be unbounded.
	counted := &countingReader{reader: unpacked, budget: maxSiteUnpacked + siteOverhead}
	reader := tar.NewReader(counted)
	seen := map[string]bool{}
	var files int64
	var content int64
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if counted.over() {
				return read, refuseSiteUploadSize("the archive unpacks to more than " +
					itoa(maxSiteUnpacked>>20) + " MiB")
			}
			return read, refuseSiteUpload("the upload is not a readable tar: " + err.Error())
		}
		// A directory carries no content of its own: its files' paths say
		// where they go. Its header is already counted above.
		if header.Typeflag == tar.TypeDir {
			continue
		}
		name, err := cleanSitePath(header.Name)
		if err != nil {
			return read, err
		}
		if header.Typeflag != tar.TypeReg {
			return read, refuseSiteUpload(name + ": only regular files can be uploaded")
		}
		if seen[name] {
			return read, refuseSiteUpload(name + ": the archive holds this path twice")
		}
		seen[name] = true
		files++
		if files > maxSiteFiles {
			return read, refuseSiteUploadSize("the archive holds more than " + itoa(maxSiteFiles) + " files")
		}
		if header.Size > maxSiteFile {
			return read, refuseSiteUploadSize(name + ": the file is over the " + itoa(maxSiteFile>>20) + " MiB limit")
		}
		if content += header.Size; content > maxSiteUnpacked {
			return read, refuseSiteUploadSize("the archive unpacks to more than " + itoa(maxSiteUnpacked>>20) + " MiB")
		}
		if err := visit(siteEntry{path: name, size: header.Size}, reader); err != nil {
			return read, err
		}
	}

	// tar pads an archive to a whole number of blocks with zeros. Anything else
	// after its end means the upload is not the archive it claims to be.
	var tail bytes.Buffer
	if _, err := io.Copy(&tail, io.LimitReader(counted, siteOverhead+1)); err != nil {
		if counted.over() {
			return read, refuseSiteUploadSize("the archive unpacks to more than " + itoa(maxSiteUnpacked>>20) + " MiB")
		}
		return read, refuseSiteUpload("the upload has unreadable data after the archive: " + err.Error())
	}
	if tail.Len() > siteOverhead || !allZero(tail.Bytes()) {
		return read, refuseSiteUpload("the upload has data after the end of its archive")
	}
	read.unpacked = counted.read
	return read, nil
}

// countingReader counts what comes out of gzip and stops reading once the
// budget is spent, so a bomb costs the bound and not the archive.
type countingReader struct {
	reader io.Reader
	budget int64
	read   int64
	spent  bool
}

func (c *countingReader) Read(p []byte) (int, error) {
	if c.spent {
		return 0, errSiteBudgetSpent
	}
	if int64(len(p)) > c.budget-c.read {
		p = p[:c.budget-c.read]
	}
	n, err := c.reader.Read(p)
	c.read += int64(n)
	if c.read >= c.budget {
		c.spent = true
	}
	return n, err
}

// over says whether the walk stopped because the budget was spent, which is the
// archive unpacking to more than the limit.
func (c *countingReader) over() bool { return c.spent }

var errSiteBudgetSpent = errors.New("the archive unpacks past its limit")

// hashAndCount reads a content once and answers its digest and its size, holding
// at most one chunk of it.
func hashAndCount(content io.Reader) (string, int64, error) {
	sum := sha256.New()
	size, err := io.Copy(sum, content)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(sum.Sum(nil)), size, nil
}

// cleanSitePath returns an entry's path as it is stored, and the reason it is
// refused. A leading ./ is dropped; everything else has to be a plain relative
// path under the site's root.
func cleanSitePath(name string) (string, error) {
	if name == "" {
		return "", refuseSiteUpload("an entry of the archive has no name")
	}
	if len(name) > maxSitePath {
		return "", refuseSiteUpload("a path in the archive is longer than " + itoa(maxSitePath) + " bytes")
	}
	if !utf8.ValidString(name) {
		return "", refuseSiteUpload("a path in the archive is not valid UTF-8")
	}
	cleaned := strings.TrimPrefix(name, "./")
	cleaned = strings.TrimSuffix(cleaned, "/")
	if cleaned == "" {
		return "", refuseSiteUpload(name + ": the archive's root is not a file")
	}
	if strings.HasPrefix(cleaned, "/") {
		return "", refuseSiteUpload(cleaned + ": a path in the archive cannot be absolute")
	}
	if strings.Contains(cleaned, "\\") {
		return "", refuseSiteUpload(cleaned + ": a path in the archive cannot hold a backslash")
	}
	for _, r := range cleaned {
		if r < 0x20 || r == 0x7f {
			return "", refuseSiteUpload(cleaned + ": a path in the archive cannot hold a control character")
		}
	}

	segments := strings.Split(cleaned, "/")
	for i, segment := range segments {
		switch segment {
		case "":
			return "", refuseSiteUpload(cleaned + ": a path in the archive cannot hold an empty segment")
		case ".", "..":
			return "", refuseSiteUpload(cleaned + ": a path in the archive cannot climb out of it")
		}
		// A dot file is the owner's business, except at the root, where
		// .well-known is how a site publishes what the standard puts there.
		if strings.HasPrefix(segment, ".") && !(i == 0 && segment == ".well-known") {
			return "", refuseSiteUpload(cleaned + ": a path in the archive cannot hold a segment starting with a dot")
		}
	}
	if segments[0] == reservedSitePath {
		return "", refuseSiteUpload(cleaned + ": the folder " + reservedSitePath + " belongs to the platform")
	}
	// path.Clean would collapse these; the checks above refuse them instead of
	// silently storing one path for two entries.
	if path.Clean(cleaned) != cleaned {
		return "", refuseSiteUpload(cleaned + ": a path in the archive must be spelled plainly")
	}
	return cleaned, nil
}

// allZero says whether every byte is zero, which is what tar's padding is.
func allZero(body []byte) bool {
	for _, b := range body {
		if b != 0 {
			return false
		}
	}
	return true
}

func itoa(value int) string { return strconv.Itoa(value) }

func itoa64(value int64) string { return strconv.FormatInt(value, 10) }

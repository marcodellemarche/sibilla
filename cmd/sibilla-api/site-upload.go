package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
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
	// siteTailAllowance is how much zero padding tar may add after the end of
	// an archive: GNU tar pads to 10240 bytes.
	siteTailAllowance = 1 << 20
)

// siteArchive is an upload spooled to a temporary file and checked: its files
// with their digests, in the order the archive holds them, and a way to read one
// file's content again.
type siteArchive struct {
	files []store.SiteFile
	// content reads one file back, by its digest, from the spooled archive.
	content map[string]string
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

// Open answers a reader over one file's content, for the store to stream into
// the body row. The whole archive is small enough to be read again: it is
// bounded by maxSiteUnpacked.
func (a *siteArchive) Open(sha string) (io.Reader, error) {
	content, ok := a.content[sha]
	if !ok {
		return nil, fmt.Errorf("the archive holds no content for %s", sha)
	}
	return strings.NewReader(content), nil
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
	archive := &siteArchive{spool: spool, content: map[string]string{}}

	// The limit is on the compressed body, and MaxBytesReader counts it as it
	// arrives, so a bomb stops at the limit instead of being unpacked first.
	body := http.MaxBytesReader(w, r.Body, maxSiteUpload)
	if _, err := io.Copy(spool, body); err != nil {
		archive.Close()
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return nil, refuseSiteUploadSize("the upload is over the " + itoa(maxSiteUpload>>20) + " MiB limit")
		}
		return nil, refuseSiteUpload("the upload could not be read: " + err.Error())
	}
	if err := archive.read(); err != nil {
		archive.Close()
		return nil, err
	}
	return archive, nil
}

// read walks the archive: every entry is checked, and each file's content is
// held once, under its digest.
func (a *siteArchive) read() error {
	if _, err := a.spool.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("read the upload again: %w", err)
	}
	unpacked, err := gzip.NewReader(a.spool)
	if err != nil {
		return refuseSiteUpload("the upload is not a gzipped tar: " + err.Error())
	}
	defer func() { _ = unpacked.Close() }()

	reader := tar.NewReader(unpacked)
	seen := map[string]bool{}
	var total int64
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return refuseSiteUpload("the upload is not a readable tar: " + err.Error())
		}

		// A directory carries no content of its own: its files' paths say
		// where they go.
		if header.Typeflag == tar.TypeDir {
			continue
		}
		name, err := cleanSitePath(header.Name)
		if err != nil {
			return err
		}
		if header.Typeflag != tar.TypeReg {
			return refuseSiteUpload(name + ": only regular files can be uploaded")
		}
		if seen[name] {
			return refuseSiteUpload(name + ": the archive holds this path twice")
		}
		seen[name] = true
		if len(seen) > maxSiteFiles {
			return refuseSiteUploadSize("the archive holds more than " + itoa(maxSiteFiles) + " files")
		}
		if header.Size > maxSiteFile {
			return refuseSiteUploadSize(name + ": the file is over the " + itoa(maxSiteFile>>20) + " MiB limit")
		}

		// One file at a time: the content is read here and never held whole
		// beyond this file.
		content, err := io.ReadAll(io.LimitReader(reader, maxSiteFile+1))
		if err != nil {
			return refuseSiteUpload(name + ": the file could not be read: " + err.Error())
		}
		if int64(len(content)) != header.Size {
			return refuseSiteUpload(name + ": the archive says " + itoa64(header.Size) +
				" bytes but holds " + itoa64(int64(len(content))))
		}
		total += int64(len(content))
		if total > maxSiteUnpacked {
			return refuseSiteUploadSize("the archive unpacks to more than " + itoa(maxSiteUnpacked>>20) + " MiB")
		}

		digest := store.SiteDigest(content)
		a.content[digest] = string(content)
		a.files = append(a.files, store.SiteFile{Path: name, SHA256: digest, Size: int64(len(content))})
	}

	// tar pads an archive to a whole number of blocks with zeros. Anything
	// else after its end means the upload is not the archive it claims to be.
	var tail bytes.Buffer
	if _, err := io.Copy(&tail, io.LimitReader(unpacked, siteTailAllowance+1)); err != nil {
		return refuseSiteUpload("the upload has unreadable data after the archive: " + err.Error())
	}
	if tail.Len() > siteTailAllowance || !allZero(tail.Bytes()) {
		return refuseSiteUpload("the upload has data after the end of its archive")
	}
	if !seen["index.html"] {
		return refuseSiteUpload("index.html is missing: upload the built folder itself, not the folder that holds it")
	}
	return nil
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

// uploadBytes is the size of a body that was spooled, for the log line that
// names a refused upload.
func (a *siteArchive) bytes() int64 {
	info, err := a.spool.Stat()
	if err != nil {
		return 0
	}
	return info.Size()
}

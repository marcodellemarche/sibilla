package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"sibilla/internal/siterules"
	"sibilla/internal/store"
)

// The lookup of decision 0020: the file; path/index.html, with a redirect to the
// trailing slash; path.html; the deploy's own 404.html; and, for a navigation,
// /index.html so a single-page app answers its own routes. Anything else is 404.
const (
	indexFile    = siterules.IndexFile
	notFoundFile = "404.html"
	// chunkSize is how much of a body one read fetches: a 25 MiB file and a
	// slow reader cost one chunk of memory.
	chunkSize = 256 << 10
)

// reservedSitePath is the top-level folder the platform keeps for itself: what
// a site uploads there is refused, and nothing under it is served.
const reservedSitePath = siterules.ReservedPath

// serveSite answers one request for one project's site.
func (s *sitesServer) serveSite(w http.ResponseWriter, r *http.Request, ref string) {
	// One request reads one deploy: the pointer is read here and never again,
	// so a deploy that goes live halfway through does not mix with this one.
	site, err := s.store.LiveSiteFor(r.Context(), ref)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.notFound(w, r, "there is no site at this address")
			return
		}
		s.logger.Printf("read the live site of %s: %v", ref, err)
		writePlain(w, http.StatusServiceUnavailable, "the site is not available right now")
		return
	}
	if site.Kind == store.DeployImage {
		s.proxy.ServeHTTP(w, withAppTarget(r, ref))
		return
	}

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	cleaned, ok := cleanRequestPath(r.URL)
	if !ok {
		s.notFound(w, r, "there is no such page on this site")
		return
	}

	found, status, location, err := s.lookup(r.Context(), site, cleaned, isNavigation(r))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.notFound(w, r, "there is no such page on this site")
			return
		}
		s.logger.Printf("look %q up in the site of %s: %v", cleaned, ref, err)
		writePlain(w, http.StatusServiceUnavailable, "the site is not available right now")
		return
	}
	if location != "" {
		// The location is a path, so it is escaped the way a browser sends one
		// back: a folder named `a?b` or `50% off` must not become a query or a
		// broken address. A 308 is cached for good by a browser, so it carries
		// the same revalidation a file does and a later deploy is not stuck
		// behind it.
		target := (&url.URL{Path: location, RawQuery: r.URL.RawQuery}).String()
		w.Header().Set("Cache-Control", "public, max-age=0, must-revalidate")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.Redirect(w, r, target, http.StatusPermanentRedirect)
		return
	}
	s.serveFile(w, r, site, found, status)
}

// lookup finds what a path answers with: the file, the status, and where to
// redirect when the path needs a trailing slash.
func (s *sitesServer) lookup(ctx context.Context, site store.LiveSite, cleaned string, navigation bool) (store.SiteFile, int, string, error) {
	// The platform's own folder is never served out of a deploy, and nothing
	// under it falls back either.
	if isReserved(cleaned) {
		return store.SiteFile{}, 0, "", store.ErrNotFound
	}

	candidates := []struct {
		path     string
		location string
	}{
		{path: cleaned},
		// A directory is its index, and the address a browser keeps has the
		// slash, so a relative link inside the page resolves inside it.
		{path: path.Join(cleaned, indexFile), location: trailingSlash(cleaned)},
		{path: cleaned + ".html"},
	}
	for _, candidate := range candidates {
		file, err := s.store.SiteFileAt(ctx, site.ProjectRef, site.Deploy, candidate.path)
		if err == nil {
			return file, http.StatusOK, candidate.location, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return store.SiteFile{}, 0, "", err
		}
	}
	// A path under .well-known is published or it is not: it never becomes the
	// app's shell, and the deploy's own 404 page is not what the standard puts
	// there either.
	if isWellKnown(cleaned) {
		return store.SiteFile{}, 0, "", store.ErrNotFound
	}

	notFound, err := s.store.SiteFileAt(ctx, site.ProjectRef, site.Deploy, notFoundFile)
	switch {
	case err == nil:
		return notFound, http.StatusNotFound, "", nil
	case !errors.Is(err, store.ErrNotFound):
		return store.SiteFile{}, 0, "", err
	}

	if !navigation {
		return store.SiteFile{}, 0, "", store.ErrNotFound
	}
	shell, err := s.store.SiteFileAt(ctx, site.ProjectRef, site.Deploy, indexFile)
	if err != nil {
		return store.SiteFile{}, 0, "", err
	}
	return shell, http.StatusOK, "", nil
}

// serveFile writes one file of a deploy: its headers, then its content, with the
// ranges and the conditional requests a browser sends.
func (s *sitesServer) serveFile(w http.ResponseWriter, r *http.Request, site store.LiveSite, file store.SiteFile, status int) {
	header := w.Header()
	header.Set("Content-Type", siteContentType(file.Path))
	header.Set("ETag", `"`+file.SHA256+`"`)
	header.Set("Cache-Control", "public, max-age=0, must-revalidate")
	header.Set("X-Content-Type-Options", "nosniff")

	content := &siteBody{
		ctx:     r.Context(),
		store:   s.store,
		project: site.ProjectRef,
		sha:     file.SHA256,
		size:    file.Size,
	}
	if status == http.StatusNotFound {
		// A 404 is always a whole 404: the deploy's own page is sent as it is,
		// never as a 304 or a 206 of it.
		header.Del("ETag")
		header.Set("Content-Length", itoa64(file.Size))
		w.WriteHeader(http.StatusNotFound)
		if r.Method != http.MethodHead {
			_, _ = io.Copy(w, content)
		}
		return
	}
	http.ServeContent(w, r, file.Path, time.Time{}, content)
}

// siteBody is one file's content, read from the store in chunks:
// http.ServeContent reads and seeks it, so a 25 MiB file never sits in memory
// whole.
type siteBody struct {
	ctx     context.Context
	store   siteStore
	project string
	sha     string
	size    int64
	offset  int64
	// chunk is the part fetched last, of which `kept` bytes are still to be
	// handed out: io.Copy asks 32 KiB at a time, and one query per 32 KiB of a
	// 25 MiB file is 800 queries.
	chunk []byte
	kept  int
}

func (b *siteBody) Read(p []byte) (int, error) {
	if b.kept == 0 {
		if b.offset >= b.size {
			return 0, io.EOF
		}
		want := int64(chunkSize)
		if b.offset+want > b.size {
			want = b.size - b.offset
		}
		part, err := b.store.SiteBodyAt(b.ctx, b.project, b.sha, b.offset, want)
		if err != nil {
			return 0, err
		}
		if len(part) == 0 {
			return 0, io.EOF
		}
		b.chunk, b.kept = part, len(part)
	}
	n := copy(p, b.chunk[:b.kept])
	b.chunk = b.chunk[n:]
	b.kept -= n
	b.offset += int64(n)
	return n, nil
}

func (b *siteBody) Seek(offset int64, whence int) (int64, error) {
	b.kept = 0
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += b.offset
	case io.SeekEnd:
		offset += b.size
	default:
		return 0, errors.New("site body: unknown whence")
	}
	if offset < 0 {
		return 0, errors.New("site body: negative offset")
	}
	b.offset = offset
	return offset, nil
}

// cleanRequestPath turns a request's path into the path a deploy is looked up
// with, relative to the site's root. A path that cannot name a file of a deploy
// answers false.
func cleanRequestPath(u *url.URL) (string, bool) {
	raw := u.EscapedPath()
	if raw == "" {
		raw = "/"
	}
	// A percent-encoded slash names no file: a deploy's paths hold slashes as
	// separators, and one that arrives encoded is not a name a client sent.
	if strings.Contains(strings.ToLower(raw), "%2f") || strings.Contains(strings.ToLower(raw), "%5c") {
		return "", false
	}
	decoded, err := url.PathUnescape(raw)
	if err != nil {
		return "", false
	}
	// Postgres refuses text that is not UTF-8, and no stored path holds any.
	if !utf8.ValidString(decoded) || strings.ContainsRune(decoded, 0) || strings.Contains(decoded, "\\") {
		return "", false
	}
	if !strings.HasPrefix(decoded, "/") {
		return "", false
	}
	for _, segment := range strings.Split(decoded, "/") {
		if segment == "." || segment == ".." {
			return "", false
		}
	}

	// path.Clean never answers a name starting with //, so the location a
	// redirect builds from it can never leave the host.
	cleaned := path.Clean(decoded)
	if cleaned == "/" {
		return indexFile, true
	}
	cleaned = strings.TrimPrefix(cleaned, "/")
	if strings.HasSuffix(decoded, "/") {
		cleaned += "/"
	}
	return cleaned, true
}

// trailingSlash is the address of a directory: the path with a slash at its end,
// and nothing when it already has one.
func trailingSlash(cleaned string) string {
	if strings.HasSuffix(cleaned, "/") || cleaned == indexFile {
		return ""
	}
	return "/" + cleaned + "/"
}

// isNavigation says whether a request is a browser opening a page: a script or
// an image asks for its own type, and gets a 404 rather than the app's shell.
func isNavigation(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "text/html")
}

// isWellKnown says whether a path is under .well-known, which is published as
// the standard says or not at all.
func isWellKnown(cleaned string) bool {
	return cleaned == ".well-known" || strings.HasPrefix(cleaned, ".well-known/")
}

// isReserved says whether a path is under the folder the platform keeps.
func isReserved(cleaned string) bool {
	return cleaned == reservedSitePath || strings.HasPrefix(cleaned, reservedSitePath+"/")
}

// notFound answers the platform's own 404: one small page, never cached, the
// same for a project that does not exist, one with no live deploy, one that is
// going away, and a path that is not there.
func (s *sitesServer) notFound(w http.ResponseWriter, r *http.Request, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusNotFound)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = io.WriteString(w, "<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\">"+
		"<title>Not found</title></head><body><h1>Not found</h1><p>"+message+"</p></body></html>\n")
}

// siteContentType answers a file's type from a table of our own: the image has no
// system table, so nothing is left to guess.
func siteContentType(name string) string {
	if contentType, ok := siteContentTypes[strings.ToLower(path.Ext(name))]; ok {
		return contentType
	}
	return "application/octet-stream"
}

// siteContentTypes is the table: web types, fonts, images, media, the manifest
// and the source map. A text type carries its charset.
var siteContentTypes = map[string]string{
	".html":        "text/html; charset=utf-8",
	".htm":         "text/html; charset=utf-8",
	".css":         "text/css; charset=utf-8",
	".js":          "text/javascript; charset=utf-8",
	".mjs":         "text/javascript; charset=utf-8",
	".cjs":         "text/javascript; charset=utf-8",
	".json":        "application/json",
	".map":         "application/json",
	".webmanifest": "application/manifest+json",
	".txt":         "text/plain; charset=utf-8",
	".md":          "text/markdown; charset=utf-8",
	".csv":         "text/csv; charset=utf-8",
	".xml":         "application/xml",
	".svg":         "image/svg+xml",
	".ico":         "image/x-icon",
	".png":         "image/png",
	".jpg":         "image/jpeg",
	".jpeg":        "image/jpeg",
	".gif":         "image/gif",
	".webp":        "image/webp",
	".avif":        "image/avif",
	".bmp":         "image/bmp",
	".woff":        "font/woff",
	".woff2":       "font/woff2",
	".ttf":         "font/ttf",
	".otf":         "font/otf",
	".eot":         "application/vnd.ms-fontobject",
	".mp4":         "video/mp4",
	".webm":        "video/webm",
	".mp3":         "audio/mpeg",
	".ogg":         "audio/ogg",
	".wav":         "audio/wav",
	".wasm":        "application/wasm",
	".pdf":         "application/pdf",
	".zip":         "application/zip",
	".gz":          "application/gzip",
}

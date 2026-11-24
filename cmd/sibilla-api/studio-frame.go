package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
)

//go:embed studio-frame/frame.css studio-frame/frame.js
var studioFrameFiles embed.FS

const (
	// studioFramePath is where the two files are served on a Studio host.
	studioFramePath = "/_sibilla/frame"
	// studioFrameHeadLimit is how much of a page is read to find its <head>.
	studioFrameHeadLimit = 64 << 10
	// studioPathMax is the longest page a ticket may ask for.
	studioPathMax = 200
	// studioDefaultPath is the page a ticket with no path lands on.
	studioDefaultPath = "/"
	// studioProjectPrefix is where every page of a project's Studio lives.
	studioProjectPrefix = "/project/default"
	// frameDestHeader is how a browser says what it is loading a page into.
	frameDestHeader = "Sec-Fetch-Dest"
)

// studioFrameAsset is one of the two files the proxy adds to a page in a frame.
type studioFrameAsset struct {
	path        string
	body        []byte
	contentType string
}

// frameAsset builds the address of one embedded file, with a hash of its bytes
// in the name, so a new stylesheet is never a stale one in a cache.
func frameAsset(file, contentType string) studioFrameAsset {
	body, err := studioFrameFiles.ReadFile("studio-frame/" + file)
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(body)
	return studioFrameAsset{
		path:        studioFramePath + "." + hex.EncodeToString(sum[:6]) + file[strings.LastIndex(file, "."):],
		body:        body,
		contentType: contentType,
	}
}

var (
	studioFrameCSS = frameAsset("frame.css", "text/css; charset=utf-8")
	studioFrameJS  = frameAsset("frame.js", "text/javascript; charset=utf-8")
)

// studioFrameTags is what goes into a page right after its opening <head>. The
// script comes first so the theme is set before any other script of the page
// reads it.
func studioFrameTags() string {
	return `<script src="` + studioFrameJS.path + `"></script>` +
		`<link rel="stylesheet" href="` + studioFrameCSS.path + `">`
}

// studioFrameAssetFor answers the embedded file a path names.
func studioFrameAssetFor(path string) (studioFrameAsset, bool) {
	for _, asset := range []studioFrameAsset{studioFrameCSS, studioFrameJS} {
		if path == asset.path {
			return asset, true
		}
	}
	return studioFrameAsset{}, false
}

// serveStudioFrameAsset answers one of the two files. Neither holds a secret,
// and the hash in the name makes it cacheable for good.
func serveStudioFrameAsset(w http.ResponseWriter, asset studioFrameAsset) {
	w.Header().Set("Content-Type", asset.contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	_, _ = w.Write(asset.body)
}

// consoleOrigin is the one origin allowed to frame a Studio host: the console's
// own, with the port the platform answers on when it has one.
func (a *api) consoleOrigin() string {
	origin := a.publicURL.Scheme + "://console." + a.publicURL.Domain
	if a.publicURL.Port != 0 {
		origin += ":" + strconv.Itoa(a.publicURL.Port)
	}
	return origin
}

// frameWriter is what every answer of a Studio host goes through, the API's own
// pages included: it names the console in frame-ancestors and takes
// X-Frame-Options away. The origin is named and not left open because a
// project's own site runs tenant code on the same site.
type frameWriter struct {
	http.ResponseWriter
	origin string
	wrote  bool
}

// Unwrap lets the reverse proxy reach the connection it upgrades.
func (w *frameWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *frameWriter) WriteHeader(status int) {
	// An interim answer is not the one the browser keeps: the headers that
	// decide who may frame the page come with the final one.
	if status >= 200 || status == http.StatusSwitchingProtocols {
		w.adjust()
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *frameWriter) Write(body []byte) (int, error) {
	w.adjust()
	return w.ResponseWriter.Write(body)
}

func (w *frameWriter) adjust() {
	if w.wrote {
		return
	}
	w.wrote = true
	header := w.Header()
	header.Del("X-Frame-Options")
	policies := header.Values("Content-Security-Policy")
	header.Del("Content-Security-Policy")
	if len(policies) == 0 {
		policies = []string{""}
	}
	for _, policy := range policies {
		header.Add("Content-Security-Policy", withFrameAncestors(policy, w.origin))
	}
	if isHTML(header.Get("Content-Type")) {
		addVary(header, frameDestHeader)
	}
}

// withFrameAncestors puts the one allowed origin into a policy's
// frame-ancestors directive and keeps the rest of the policy as it is.
func withFrameAncestors(policy, origin string) string {
	directive := "frame-ancestors " + origin
	parts := strings.Split(policy, ";")
	kept := make([]string, 0, len(parts)+1)
	replaced := false
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		if strings.EqualFold(directiveName(trimmed), "frame-ancestors") {
			if !replaced {
				kept = append(kept, directive)
				replaced = true
			}
			continue
		}
		kept = append(kept, trimmed)
	}
	if !replaced {
		kept = append(kept, directive)
	}
	return strings.Join(kept, "; ")
}

// directiveName is the first word of a policy directive.
func directiveName(directive string) string {
	if index := strings.IndexAny(directive, " \t"); index >= 0 {
		return directive[:index]
	}
	return directive
}

// addVary names a request header an answer depends on, once.
func addVary(header http.Header, name string) {
	existing := header.Values("Vary")
	for _, value := range existing {
		for _, token := range strings.Split(value, ",") {
			if strings.EqualFold(strings.TrimSpace(token), name) {
				return
			}
		}
	}
	if len(existing) == 0 {
		header.Set("Vary", name)
		return
	}
	header.Set("Vary", strings.Join(existing, ", ")+", "+name)
}

// isHTML reports whether a content type is a page.
func isHTML(contentType string) bool {
	base, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), "text/html")
	}
	return base == "text/html"
}

// frameRequest reports whether the browser is loading the page into a frame. A
// browser that sends no such header gets the page as Studio answers it.
func frameRequest(r *http.Request) bool {
	return strings.EqualFold(strings.TrimSpace(r.Header.Get(frameDestHeader)), "iframe")
}

// askForPlainBody makes the answer one that can be edited: no conditional
// headers, so no 304 to edit, and nothing compressed to undo.
func askForPlainBody(r *http.Request) {
	for _, name := range []string{"If-None-Match", "If-Modified-Since", "If-Match", "If-Unmodified-Since", "If-Range"} {
		r.Header.Del(name)
	}
	r.Header.Set("Accept-Encoding", "identity")
}

// framePage adds the stylesheet and the script right after a page's opening
// <head> tag. At most studioFrameHeadLimit bytes are read; a page with no <head>
// in reach, and anything that is not HTML with 200, pass through unchanged.
func framePage(res *http.Response) error {
	// A stream, an upgrade and a page that is not a page are left whole: only
	// HTML with 200 has a head to put the tags in.
	if res.StatusCode != http.StatusOK || !isHTML(res.Header.Get("Content-Type")) {
		return nil
	}
	body, err := plainBody(res)
	if err != nil {
		return err
	}
	res.Body = body

	buffered, rest, err := readHead(body)
	if err != nil {
		return err
	}
	insertion := headInsertion(buffered)
	if insertion < 0 {
		res.Body = &streamBody{Reader: io.MultiReader(bytes.NewReader(buffered), rest), closer: body}
		return errNoHead
	}

	page := make([]byte, 0, len(buffered)+len(studioFrameTags()))
	page = append(page, buffered[:insertion]...)
	page = append(page, studioFrameTags()...)
	page = append(page, buffered[insertion:]...)
	res.Body = &streamBody{Reader: io.MultiReader(bytes.NewReader(page), rest), closer: body}
	// The bytes differ from the ones upstream measured and fingerprinted.
	res.Header.Del("Content-Length")
	res.Header.Del("ETag")
	res.ContentLength = -1
	return nil
}

// errNoHead says that a page has no <head> in reach, so nothing was added.
var errNoHead = errors.New("no <head> tag in the first bytes of the page")

// plainBody undoes the compression of an answer, so its bytes can be searched
// and edited. An encoding it cannot undo is left alone, and the answer with it.
func plainBody(res *http.Response) (io.ReadCloser, error) {
	if !strings.EqualFold(strings.TrimSpace(res.Header.Get("Content-Encoding")), "gzip") {
		return res.Body, nil
	}
	buffered := bufio.NewReaderSize(res.Body, 4096)
	reader, err := gzip.NewReader(buffered)
	if err != nil {
		return &streamBody{Reader: buffered, closer: res.Body}, err
	}
	res.Header.Del("Content-Encoding")
	res.Header.Del("Content-Length")
	res.ContentLength = -1
	return &streamBody{Reader: reader, closer: res.Body}, nil
}

// streamBody is a body whose reader is not the reader it closes.
type streamBody struct {
	io.Reader
	closer io.Closer
}

func (b *streamBody) Close() error { return b.closer.Close() }

// readHead reads a page up to its opening <head> tag, or up to
// studioFrameHeadLimit bytes when there is none, and answers what is left of
// the body so nothing past the tag is buffered.
func readHead(body io.Reader) ([]byte, io.Reader, error) {
	buffered := make([]byte, 0, 4096)
	chunk := make([]byte, 32<<10)
	for len(buffered) < studioFrameHeadLimit {
		if room := studioFrameHeadLimit - len(buffered); room < len(chunk) {
			chunk = chunk[:room]
		}
		n, err := body.Read(chunk)
		buffered = append(buffered, chunk[:n]...)
		if headInsertion(buffered) >= 0 {
			return buffered, body, nil
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return buffered, body, nil
			}
			return buffered, body, err
		}
	}
	return buffered, body, nil
}

// headInsertion is where the tags go: right after the opening <head ...> tag,
// or -1 when there is none.
func headInsertion(page []byte) int {
	lower := bytes.ToLower(page)
	for offset := 0; offset < len(lower); {
		found := bytes.Index(lower[offset:], []byte("<head"))
		if found < 0 {
			return -1
		}
		start := offset + found
		after := start + len("<head")
		// <header> and <heading> are not the tag we want.
		if after < len(page) && (page[after] == '>' || page[after] == ' ' || page[after] == '\t' || page[after] == '\n' || page[after] == '\r') {
			end := bytes.IndexByte(page[after:], '>')
			if end < 0 {
				return -1
			}
			return after + end + 1
		}
		offset = after
	}
	return -1
}

// studioTicketPath reads the page a ticket asks for, from an optional JSON body
// of {"path": "/project/default/..."}. Nothing is taken from the address, so a
// link cannot choose where a browser lands.
func studioTicketPath(w http.ResponseWriter, r *http.Request) (string, bool) {
	var body struct {
		Path string `json:"path"`
	}
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body)
	switch {
	case errors.Is(err, io.EOF):
		return studioDefaultPath, true
	case err != nil:
		writeError(w, http.StatusBadRequest, `the Studio body is not {"path": "/project/default/..."}`)
		return "", false
	}
	if body.Path == "" {
		return studioDefaultPath, true
	}
	if !validStudioPath(body.Path) {
		writeError(w, http.StatusBadRequest,
			"a Studio path is "+studioProjectPrefix+" or a page under it, like "+studioProjectPrefix+
				"/editor, of at most "+strconv.Itoa(studioPathMax)+" bytes of letters, digits, - and _")
		return "", false
	}
	return body.Path, true
}

// validStudioPath reports whether a path names a page of a project's Studio and
// nothing else: no other host, no query, no fragment, no escape.
func validStudioPath(path string) bool {
	if len(path) > studioPathMax || strings.ContainsAny(path, "?#%") {
		return false
	}
	rest, ok := strings.CutPrefix(path, studioProjectPrefix)
	if !ok {
		return false
	}
	if rest == "" {
		return true
	}
	rest, ok = strings.CutPrefix(rest, "/")
	if !ok {
		return false
	}
	if rest == "" {
		return true
	}
	for _, segment := range strings.Split(rest, "/") {
		if segment == "" {
			return false
		}
		for _, r := range segment {
			plain := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_'
			if !plain {
				return false
			}
		}
	}
	return true
}

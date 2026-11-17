package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// functionRecord is one deployed function, kept in memory for the length of
// the stub's run. Bundle holds the bytes of a default-mode deploy, Files the
// sources of an --use-api deploy.
type functionRecord struct {
	ID             string
	Slug           string
	Name           string
	Status         string
	Version        int
	CreatedAt      int64
	UpdatedAt      int64
	VerifyJWT      *bool
	EntrypointPath string
	ImportMapPath  string
	EzbrSha256     string
	Mode           string
	Bundle         []byte
	Files          map[string][]byte
}

// response is the shape the CLI decodes: FunctionResponse_Output for the list,
// FunctionSlugResponse_Output for create and update. Both require the
// timestamps; the deploy response only requires id, slug, name, status, version.
func (f *functionRecord) response() map[string]any {
	out := map[string]any{
		"id":              f.ID,
		"slug":            f.Slug,
		"name":            f.Name,
		"status":          f.Status,
		"version":         f.Version,
		"created_at":      f.CreatedAt,
		"updated_at":      f.UpdatedAt,
		"entrypoint_path": f.EntrypointPath,
	}
	if f.VerifyJWT != nil {
		out["verify_jwt"] = *f.VerifyJWT
	}
	if f.ImportMapPath != "" {
		out["import_map_path"] = f.ImportMapPath
	}
	if f.EzbrSha256 != "" {
		out["ezbr_sha256"] = f.EzbrSha256
	}
	return out
}

// uploadStore writes every upload to a directory so verify-functions.sh can
// feed it to the prep program. One numbered subdirectory per upload.
type uploadStore struct {
	dir string

	mu  sync.Mutex
	seq int
}

func newUploadStore(dir string) *uploadStore {
	return &uploadStore{dir: dir}
}

type uploadMeta struct {
	Slug           string   `json:"slug"`
	Mode           string   `json:"mode"`
	ContentType    string   `json:"content_type"`
	ContentLength  int      `json:"content_length"`
	Sha256         string   `json:"sha256"`
	EntrypointPath string   `json:"entrypoint_path"`
	ImportMapPath  string   `json:"import_map_path"`
	VerifyJWT      *bool    `json:"verify_jwt,omitempty"`
	StaticPatterns []string `json:"static_patterns,omitempty"`
	Files          []string `json:"files,omitempty"`
}

// localNameOK reports whether a client-supplied name is safe to join under a
// directory. The CLI uploads `../`-relative names for out-of-workdir imports.
func localNameOK(name string) bool {
	if name == "" {
		return false
	}
	return filepath.IsLocal(filepath.FromSlash(path.Clean(name)))
}

// record writes one upload and returns the directory it went to, so the caller
// can log it. files is empty for a bundled upload, body is empty for a source
// upload.
func (u *uploadStore) record(meta uploadMeta, body []byte, files map[string][]byte) (string, error) {
	if !localNameOK(meta.Slug) {
		return "", fmt.Errorf("refusing upload for slug %q: not a local name", meta.Slug)
	}
	for name := range files {
		if !localNameOK(name) {
			return "", fmt.Errorf("refusing upload file %q: not a local name", name)
		}
	}

	u.mu.Lock()
	u.seq++
	seq := u.seq
	u.mu.Unlock()

	name := fmt.Sprintf("%04d-%s-%s", seq, meta.Mode, meta.Slug)
	dir := filepath.Join(u.dir, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if len(body) > 0 {
		if err := os.WriteFile(filepath.Join(dir, "body.eszip"), body, 0o644); err != nil {
			return "", err
		}
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	meta.Files = names
	for _, name := range names {
		target := filepath.Join(dir, "files", filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(target, files[name], 0o644); err != nil {
			return "", err
		}
	}
	encoded, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), append(encoded, '\n'), 0o644); err != nil {
		return "", err
	}
	return dir, nil
}

// functions returns the project's functions under the projects lock. The map is
// created on first use, so the project literals stay unchanged.
func functionsOf(p *project) map[string]*functionRecord {
	if p.functions == nil {
		p.functions = map[string]*functionRecord{}
	}
	return p.functions
}

func sortedFunctions(p *project) []*functionRecord {
	out := make([]*functionRecord, 0, len(functionsOf(p)))
	for _, f := range functionsOf(p) {
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b *functionRecord) int { return strings.Compare(a.Slug, b.Slug) })
	return out
}

func boolPtr(value bool) *bool { return &value }

func queryBool(r *http.Request, name string) *bool {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return nil
	}
	parsed, err := strconv.ParseBool(raw)
	if err != nil {
		return nil
	}
	return &parsed
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// magicOf is the upload's first four bytes, logged so the eszip wrapper shows
// up in the request log without opening the file.
func magicOf(body []byte) string {
	if len(body) < 4 {
		return string(body)
	}
	return string(body[:4])
}

// rawPartFileName keeps the directory part multipart.Part.FileName drops:
// the CLI names each uploaded source with its workdir-relative path.
func rawPartFileName(part *multipart.Part) string {
	_, params, err := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
	if err != nil {
		return ""
	}
	return params["filename"]
}

// applyMetadata copies the query parameters the CLI sends alongside a bundled
// upload onto the record.
func applyMetadata(f *functionRecord, r *http.Request) {
	q := r.URL.Query()
	if name := q.Get("name"); name != "" {
		f.Name = name
	}
	if v := queryBool(r, "verify_jwt"); v != nil {
		f.VerifyJWT = v
	}
	if v := q.Get("entrypoint_path"); v != "" {
		f.EntrypointPath = v
	}
	if v := q.Get("import_map_path"); v != "" {
		f.ImportMapPath = v
	}
	if v := q.Get("ezbr_sha256"); v != "" {
		f.EzbrSha256 = v
	}
}

func (s *server) handleFunctionsList(w http.ResponseWriter, p *project) {
	projectsMu.Lock()
	defer projectsMu.Unlock()
	out := make([]map[string]any, 0)
	for _, f := range sortedFunctions(p) {
		out = append(out, f.response())
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) handleFunctionGet(w http.ResponseWriter, p *project, slug string) {
	projectsMu.Lock()
	defer projectsMu.Unlock()
	f, ok := functionsOf(p)[slug]
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "function not found"})
		return
	}
	writeJSON(w, http.StatusOK, f.response())
}

// readBundledUpload reads the raw eszip body. The CLI sends the bundle as the
// whole body, with the metadata in the query string.
func readBundledUpload(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"message": err.Error()})
		return nil, false
	}
	return body, true
}

func (s *server) handleFunctionCreate(w http.ResponseWriter, r *http.Request, p *project) {
	body, ok := readBundledUpload(w, r)
	if !ok {
		return
	}
	slug := r.URL.Query().Get("slug")
	if !localNameOK(slug) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"message": "slug must be a local name"})
		log.Printf("functions: refused create with slug %q: not a local name", slug)
		return
	}
	sha := sha256Hex(body)

	projectsMu.Lock()
	existing, found := functionsOf(p)[slug]
	var record *functionRecord
	if found {
		record = existing
		record.Version++
		record.UpdatedAt = nowUnix()
	} else {
		record = &functionRecord{
			ID:        slug + "-id",
			Slug:      slug,
			Name:      slug,
			Status:    "ACTIVE",
			Version:   1,
			CreatedAt: nowUnix(),
			UpdatedAt: nowUnix(),
		}
		functionsOf(p)[slug] = record
	}
	applyMetadata(record, r)
	record.Mode = "bundled"
	record.Bundle = body
	record.Files = nil
	record.EzbrSha256 = sha
	if found {
		// A create for an existing slug is the CLI's duplicate path: it retries
		// as an update. Answering 200 keeps that path visible in the log.
		writeJSON(w, http.StatusOK, record.response())
		projectsMu.Unlock()
		log.Printf("functions: create for existing slug %s answered 200 (update)", slug)
		return
	}
	response := record.response()
	projectsMu.Unlock()

	dir, err := s.uploads.record(uploadMeta{
		Slug:           slug,
		Mode:           "bundled",
		ContentType:    r.Header.Get("Content-Type"),
		ContentLength:  len(body),
		Sha256:         sha,
		EntrypointPath: record.EntrypointPath,
		ImportMapPath:  record.ImportMapPath,
		VerifyJWT:      record.VerifyJWT,
	}, body, nil)
	if err != nil {
		log.Printf("functions: could not write upload: %v", err)
	}
	writeJSON(w, http.StatusCreated, response)
	log.Printf("functions: created %s, content type %q, %d bytes starting %q, sha %s, upload %s",
		slug, r.Header.Get("Content-Type"), len(body), magicOf(body), sha, dir)
}

func (s *server) handleFunctionUpdate(w http.ResponseWriter, r *http.Request, p *project, slug string) {
	body, ok := readBundledUpload(w, r)
	if !ok {
		return
	}
	sha := sha256Hex(body)

	projectsMu.Lock()
	record, found := functionsOf(p)[slug]
	if !found {
		projectsMu.Unlock()
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "function not found"})
		return
	}
	record.Version++
	record.UpdatedAt = nowUnix()
	applyMetadata(record, r)
	record.Mode = "bundled"
	record.Bundle = body
	record.Files = nil
	record.EzbrSha256 = sha
	response := record.response()
	entrypoint, importMap, verify := record.EntrypointPath, record.ImportMapPath, record.VerifyJWT
	projectsMu.Unlock()

	dir, err := s.uploads.record(uploadMeta{
		Slug:           slug,
		Mode:           "bundled",
		ContentType:    r.Header.Get("Content-Type"),
		ContentLength:  len(body),
		Sha256:         sha,
		EntrypointPath: entrypoint,
		ImportMapPath:  importMap,
		VerifyJWT:      verify,
	}, body, nil)
	if err != nil {
		log.Printf("functions: could not write upload: %v", err)
	}
	writeJSON(w, http.StatusOK, response)
	log.Printf("functions: updated %s, content type %q, %d bytes starting %q, sha %s, upload %s",
		slug, r.Header.Get("Content-Type"), len(body), magicOf(body), sha, dir)
}

// handleFunctionDeployAPI parses the --use-api multipart upload: a `metadata`
// JSON part and one `file` part per source file, each named with its
// workdir-relative path.
func (s *server) handleFunctionDeployAPI(w http.ResponseWriter, r *http.Request, p *project) {
	slug := r.URL.Query().Get("slug")
	if !localNameOK(slug) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"message": "slug must be a local name"})
		log.Printf("functions: refused deploy with slug %q: not a local name", slug)
		return
	}
	reader, err := r.MultipartReader()
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"message": err.Error()})
		return
	}
	var meta struct {
		Name           string   `json:"name"`
		VerifyJWT      *bool    `json:"verify_jwt"`
		EntrypointPath string   `json:"entrypoint_path"`
		ImportMapPath  string   `json:"import_map_path"`
		StaticPatterns []string `json:"static_patterns"`
	}
	files := map[string][]byte{}
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"message": err.Error()})
			return
		}
		contents, err := io.ReadAll(part)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"message": err.Error()})
			return
		}
		switch {
		case part.FormName() == "metadata":
			if err := json.Unmarshal(contents, &meta); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"message": "metadata: " + err.Error()})
				return
			}
		case strings.HasPrefix(part.FormName(), "file"):
			// part.FileName() runs the value through filepath.Base, which drops
			// the directory part the CLI puts in the name: read the header raw.
			name := rawPartFileName(part)
			if name == "" {
				name = part.FormName()
			}
			if !localNameOK(name) {
				writeJSON(w, http.StatusBadRequest, map[string]any{"message": "file name must be a local path: " + name})
				log.Printf("functions: refused upload file %q: not a local name", name)
				return
			}
			files[name] = contents
		default:
			log.Printf("functions: deploy multipart part the stub did not expect: %q (file %q)", part.FormName(), part.FileName())
		}
		part.Close()
	}

	projectsMu.Lock()
	record, found := functionsOf(p)[slug]
	if found {
		record.Version++
		record.UpdatedAt = nowUnix()
	} else {
		record = &functionRecord{
			ID:        slug + "-id",
			Slug:      slug,
			Status:    "ACTIVE",
			Version:   1,
			CreatedAt: nowUnix(),
			UpdatedAt: nowUnix(),
		}
		functionsOf(p)[slug] = record
	}
	record.Name = meta.Name
	if record.Name == "" {
		record.Name = slug
	}
	record.VerifyJWT = meta.VerifyJWT
	record.EntrypointPath = meta.EntrypointPath
	record.ImportMapPath = meta.ImportMapPath
	record.Mode = "api"
	record.Files = files
	record.Bundle = nil
	response := record.response()
	projectsMu.Unlock()

	dir, err := s.uploads.record(uploadMeta{
		Slug:           slug,
		Mode:           "api",
		ContentType:    r.Header.Get("Content-Type"),
		EntrypointPath: meta.EntrypointPath,
		ImportMapPath:  meta.ImportMapPath,
		VerifyJWT:      meta.VerifyJWT,
		StaticPatterns: meta.StaticPatterns,
	}, nil, files)
	if err != nil {
		log.Printf("functions: could not write upload: %v", err)
	}
	writeJSON(w, http.StatusCreated, response)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	log.Printf("functions: deployed %s via api, entrypoint %s, files %s, upload %s",
		slug, meta.EntrypointPath, strings.Join(names, ","), dir)
}

// handleFunctionsBulkUpdate answers the PUT the CLI sends after uploading
// several functions in one --use-api run. Only the status is checked.
func (s *server) handleFunctionsBulkUpdate(w http.ResponseWriter, r *http.Request, p *project) {
	var body []struct {
		ID             string `json:"id"`
		Slug           string `json:"slug"`
		Name           string `json:"name"`
		Status         string `json:"status"`
		Version        int    `json:"version"`
		CreatedAt      *int64 `json:"created_at"`
		VerifyJWT      *bool  `json:"verify_jwt"`
		EntrypointPath string `json:"entrypoint_path"`
		ImportMapPath  string `json:"import_map_path"`
		EzbrSha256     string `json:"ezbr_sha256"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"message": err.Error()})
		return
	}
	projectsMu.Lock()
	out := make([]map[string]any, 0, len(body))
	for _, item := range body {
		record, found := functionsOf(p)[item.Slug]
		if !found {
			record = &functionRecord{
				ID:        item.ID,
				Slug:      item.Slug,
				Name:      item.Name,
				Status:    item.Status,
				Version:   item.Version,
				CreatedAt: nowUnix(),
			}
			functionsOf(p)[item.Slug] = record
		}
		if item.Name != "" {
			record.Name = item.Name
		}
		if item.Status != "" {
			record.Status = item.Status
		}
		if item.VerifyJWT != nil {
			record.VerifyJWT = item.VerifyJWT
		}
		if item.EntrypointPath != "" {
			record.EntrypointPath = item.EntrypointPath
		}
		record.UpdatedAt = nowUnix()
		out = append(out, record.response())
	}
	projectsMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"functions": out})
	log.Printf("functions: bulk update of %d function(s)", len(body))
}

func (s *server) handleFunctionDelete(w http.ResponseWriter, p *project, slug string) {
	projectsMu.Lock()
	defer projectsMu.Unlock()
	record, ok := functionsOf(p)[slug]
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "function not found"})
		return
	}
	record.Status = "REMOVED"
	record.UpdatedAt = nowUnix()
	writeJSON(w, http.StatusOK, nil)
}

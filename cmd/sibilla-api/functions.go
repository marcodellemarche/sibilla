package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"sibilla/internal/store"
)

// maxFunctionUpload is the largest body a functions route accepts. The limit is
// ours, not the hosted platform's, and keeps one request from filling the store.
const maxFunctionUpload = 20 << 20

// eszipMagic starts every bundle the CLI's Docker bundler uploads.
var eszipMagic = []byte("EZBR")

// functionSlugPattern is the CLI's own rule for a function name, the one it
// applies before it sends anything.
var functionSlugPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)

// functionResponse is FunctionResponse: what the list, a create, an update and a
// get answer with. Every field the schema marks required is here.
type functionResponse struct {
	ID             string `json:"id"`
	Slug           string `json:"slug"`
	Name           string `json:"name"`
	Status         string `json:"status"`
	Version        int    `json:"version"`
	CreatedAt      int64  `json:"created_at"`
	UpdatedAt      int64  `json:"updated_at"`
	VerifyJWT      *bool  `json:"verify_jwt,omitempty"`
	EntrypointPath string `json:"entrypoint_path,omitempty"`
	ImportMapPath  string `json:"import_map_path,omitempty"`
	EzbrSha256     string `json:"ezbr_sha256,omitempty"`
}

// functionDeployResponse is DeployFunctionResponse: the answer to a --use-api
// upload, which the CLI decodes with only these fields required.
type functionDeployResponse struct {
	ID      string `json:"id"`
	Slug    string `json:"slug"`
	Name    string `json:"name"`
	Status  string `json:"status"`
	Version int    `json:"version"`
}

// bulkUpdateResponse is BulkUpdateFunctionResponse: the functions after the bulk
// update, wrapped in an object.
type bulkUpdateResponse struct {
	Functions []functionResponse `json:"functions"`
}

// renderFunction builds the answer for one stored function. The id is the slug:
// we have no numeric function id.
func renderFunction(f store.Function) functionResponse {
	return functionResponse{
		ID:             f.Slug,
		Slug:           f.Slug,
		Name:           f.Name,
		Status:         string(f.Status),
		Version:        f.Version,
		CreatedAt:      f.CreatedAt.UnixMilli(),
		UpdatedAt:      f.UpdatedAt.UnixMilli(),
		VerifyJWT:      f.VerifyJWT,
		EntrypointPath: f.EntrypointPath,
		ImportMapPath:  f.ImportMapPath,
		EzbrSha256:     f.EzbrSha256,
	}
}

func renderFunctions(functions []store.Function) []functionResponse {
	out := make([]functionResponse, 0, len(functions))
	for _, f := range functions {
		out = append(out, renderFunction(f))
	}
	return out
}

// functionsProject reads the project a functions route names and checks it is
// healthy: a function of a stack that is still coming up has nowhere to go.
func (a *api) functionsProject(w http.ResponseWriter, r *http.Request, user store.User) (store.Project, bool) {
	project, ok := a.projectForUser(w, r, user)
	if !ok {
		return store.Project{}, false
	}
	if project.Status != store.ProjectHealthy {
		writeError(w, http.StatusConflict,
			"project "+project.Ref+" is "+managementStatus(project.Status)+", its functions cannot be changed")
		return store.Project{}, false
	}
	return project, true
}

func (a *api) handleFunctionsList(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.functionsProject(w, r, user)
	if !ok {
		return
	}
	functions, err := a.backend.FunctionsForProject(r.Context(), project.Ref)
	if err != nil {
		a.logger.Printf("list the functions of %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot read the project's functions")
		return
	}
	writeJSON(w, http.StatusOK, renderFunctions(functions))
}

func (a *api) handleFunctionGet(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.functionsProject(w, r, user)
	if !ok {
		return
	}
	slug := r.PathValue("slug")
	function, err := a.backend.FunctionBySlug(r.Context(), project.Ref, slug)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "function not found")
			return
		}
		a.logger.Printf("read function %s of %s: %v", slug, project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot read the function")
		return
	}
	writeJSON(w, http.StatusOK, renderFunction(function))
}

// handleFunctionCreate stores a bundled deploy under a slug. A slug already
// taken answers 409 with the message the CLI looks for, and the CLI then updates
// the function instead: that is its duplicate path.
func (a *api) handleFunctionCreate(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.functionsProject(w, r, user)
	if !ok {
		return
	}
	slug := r.URL.Query().Get("slug")
	if message := checkFunctionSlug(slug); message != "" {
		writeError(w, http.StatusBadRequest, message)
		return
	}
	body, ok := readFunctionBody(w, r)
	if !ok {
		return
	}

	function, err := a.backend.CreateFunctionBundle(r.Context(), store.Actor{UserID: user.ID}, project.Ref,
		bundleFromRequest(slug, body, r))
	if errors.Is(err, store.ErrAlreadyExists) {
		writeError(w, http.StatusConflict, "Duplicated function slug: "+slug)
		return
	}
	if err != nil {
		a.logger.Printf("create function %s of %s: %v", slug, project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot store the function")
		return
	}
	writeJSON(w, http.StatusCreated, renderFunction(function))
}

// handleFunctionUpdate replaces an existing function's bundle.
func (a *api) handleFunctionUpdate(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.functionsProject(w, r, user)
	if !ok {
		return
	}
	slug := r.PathValue("slug")
	if message := checkFunctionSlug(slug); message != "" {
		writeError(w, http.StatusBadRequest, message)
		return
	}
	body, ok := readFunctionBody(w, r)
	if !ok {
		return
	}

	function, err := a.backend.UpdateFunctionBundle(r.Context(), store.Actor{UserID: user.ID}, project.Ref, slug,
		bundleFromRequest(slug, body, r))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "function not found")
		return
	}
	if err != nil {
		a.logger.Printf("update function %s of %s: %v", slug, project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot store the function")
		return
	}
	writeJSON(w, http.StatusOK, renderFunction(function))
}

// bundleFromRequest reads the metadata the CLI sends in the query string next to
// a bundled upload.
func bundleFromRequest(slug string, body []byte, r *http.Request) store.FunctionBundle {
	q := r.URL.Query()
	name := q.Get("name")
	if name == "" {
		name = slug
	}
	return store.FunctionBundle{
		Slug:           slug,
		Name:           name,
		VerifyJWT:      queryBool(r, "verify_jwt"),
		EntrypointPath: q.Get("entrypoint_path"),
		ImportMapPath:  q.Get("import_map_path"),
		Body:           body,
	}
}

// handleFunctionDeploy stores a --use-api upload: a metadata part and one file
// part per source, each named with its workdir-relative path.
func (a *api) handleFunctionDeploy(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.functionsProject(w, r, user)
	if !ok {
		return
	}
	slug := r.URL.Query().Get("slug")
	if message := checkFunctionSlug(slug); message != "" {
		writeError(w, http.StatusBadRequest, message)
		return
	}

	sources, message := readFunctionSources(w, r, slug)
	if message != "" {
		writeError(w, http.StatusBadRequest, message)
		return
	}

	function, err := a.backend.DeployFunctionSources(r.Context(), store.Actor{UserID: user.ID}, project.Ref, sources)
	if err != nil {
		a.logger.Printf("deploy function %s of %s: %v", slug, project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot store the function")
		return
	}
	writeJSON(w, http.StatusCreated, functionDeployResponse{
		ID:      function.Slug,
		Slug:    function.Slug,
		Name:    function.Name,
		Status:  string(function.Status),
		Version: function.Version,
	})
}

// readFunctionSources parses the multipart body of a --use-api upload. The
// second value is the reason the body was refused, empty when it was fine.
func readFunctionSources(w http.ResponseWriter, r *http.Request, slug string) (store.FunctionSources, string) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFunctionUpload)
	reader, err := r.MultipartReader()
	if err != nil {
		return store.FunctionSources{}, "the request body is not a multipart upload: " + err.Error()
	}

	var metadata struct {
		Name           string   `json:"name"`
		VerifyJWT      *bool    `json:"verify_jwt"`
		EntrypointPath string   `json:"entrypoint_path"`
		ImportMapPath  string   `json:"import_map_path"`
		StaticPatterns []string `json:"static_patterns"`
	}
	files := map[string][]byte{}
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return store.FunctionSources{}, "the multipart body is broken: " + err.Error()
		}
		contents, err := io.ReadAll(part)
		_ = part.Close()
		if err != nil {
			return store.FunctionSources{}, "the multipart body is broken: " + err.Error()
		}
		switch {
		case part.FormName() == "metadata":
			if err := json.Unmarshal(contents, &metadata); err != nil {
				return store.FunctionSources{}, "the metadata part is not JSON: " + err.Error()
			}
		case strings.HasPrefix(part.FormName(), "file"):
			name, message := cleanFunctionFilePath(partFileName(part))
			if message != "" {
				return store.FunctionSources{}, message
			}
			if _, taken := files[name]; taken {
				return store.FunctionSources{}, "two uploaded files have the same name: " + name
			}
			files[name] = contents
		default:
			return store.FunctionSources{}, "unexpected multipart part " + strconv.Quote(part.FormName())
		}
	}
	if len(files) == 0 {
		return store.FunctionSources{}, "the upload carries no source file"
	}

	name := metadata.Name
	if name == "" {
		name = slug
	}
	return store.FunctionSources{
		Slug:           slug,
		Name:           name,
		VerifyJWT:      metadata.VerifyJWT,
		EntrypointPath: metadata.EntrypointPath,
		ImportMapPath:  metadata.ImportMapPath,
		StaticPatterns: metadata.StaticPatterns,
		Files:          files,
	}, ""
}

// partFileName reads the filename of a part as the client wrote it.
// multipart.Part.FileName runs it through filepath.Base, which drops the
// directory the CLI names each source with, so the header is read directly.
func partFileName(part *multipart.Part) string {
	_, params, err := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
	if err != nil {
		return ""
	}
	return params["filename"]
}

// handleFunctionsBulkUpdate applies the metadata of a multi-function deploy. The
// CLI sends it after every upload of two or more functions and only looks at the
// status, so nothing here may fail for a field it did not mean to change.
func (a *api) handleFunctionsBulkUpdate(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.functionsProject(w, r, user)
	if !ok {
		return
	}

	var body []struct {
		Slug           string   `json:"slug"`
		Name           string   `json:"name"`
		VerifyJWT      *bool    `json:"verify_jwt"`
		EntrypointPath string   `json:"entrypoint_path"`
		ImportMapPath  string   `json:"import_map_path"`
		StaticPatterns []string `json:"static_patterns"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxFunctionUpload)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "the request body is not a list of functions")
		return
	}

	items := make([]store.FunctionMetadata, 0, len(body))
	for _, item := range body {
		if message := checkFunctionSlug(item.Slug); message != "" {
			writeError(w, http.StatusBadRequest, message)
			return
		}
		items = append(items, store.FunctionMetadata{
			Slug:           item.Slug,
			Name:           item.Name,
			VerifyJWT:      item.VerifyJWT,
			EntrypointPath: item.EntrypointPath,
			ImportMapPath:  item.ImportMapPath,
			StaticPatterns: item.StaticPatterns,
		})
	}

	functions, err := a.backend.UpdateFunctionMetadata(r.Context(), store.Actor{UserID: user.ID}, project.Ref, items)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "function not found")
		return
	}
	if err != nil {
		a.logger.Printf("bulk update the functions of %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot store the functions")
		return
	}
	writeJSON(w, http.StatusOK, bulkUpdateResponse{Functions: renderFunctions(functions)})
}

// handleFunctionDelete removes a function, which is what `functions delete`
// calls. A slug that is not there is 404: the CLI reports it as nothing to
// delete and exits non-zero.
func (a *api) handleFunctionDelete(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.functionsProject(w, r, user)
	if !ok {
		return
	}
	slug := r.PathValue("slug")
	function, err := a.backend.DeleteFunction(r.Context(), store.Actor{UserID: user.ID}, project.Ref, slug)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "function not found")
		return
	}
	if err != nil {
		a.logger.Printf("delete function %s of %s: %v", slug, project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot delete the function")
		return
	}
	writeJSON(w, http.StatusOK, renderFunction(function))
}

// readFunctionBody reads a bundled upload: the whole body is the eszip. The
// second value says whether the body may be used; when it may not, the answer is
// already written.
func readFunctionBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxFunctionUpload))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge,
				"the function bundle is over the "+strconv.Itoa(maxFunctionUpload>>20)+" MiB limit")
			return nil, false
		}
		writeError(w, http.StatusBadRequest, "cannot read the function bundle")
		return nil, false
	}
	if !bytes.HasPrefix(body, eszipMagic) {
		writeError(w, http.StatusBadRequest, "the function bundle does not start with EZBR")
		return nil, false
	}
	return body, true
}

// checkFunctionSlug returns why a slug is refused, and an empty string when it is
// fine. The slug becomes a directory the runtime resolves imports against, so it
// has to be a name and nothing else.
func checkFunctionSlug(slug string) string {
	if slug == "" {
		return "the slug is required"
	}
	if !functionSlugPattern.MatchString(slug) {
		return "a function slug must start with a letter and hold only letters, digits, underscores and hyphens"
	}
	return ""
}

// cleanFunctionFilePath returns an uploaded file's path as it is stored, and the
// reason it is refused. The names arrive from the client and become the tree the
// runtime resolves imports against, so the cleaned name is what is stored:
// `x/./a.ts` and `x/a.ts` are one file, not two rows written to one place.
func cleanFunctionFilePath(name string) (string, string) {
	if name == "" {
		return "", "an uploaded file has no name"
	}
	if strings.ContainsRune(name, '\\') {
		return "", "an uploaded file name cannot contain a backslash: " + name
	}
	cleaned := path.Clean(name)
	// filepath.IsLocal refuses an absolute path and a path that climbs out with
	// .., on the platform the API runs on.
	if !filepath.IsLocal(filepath.FromSlash(cleaned)) {
		return "", "an uploaded file name must be a path inside the function's tree: " + name
	}
	return cleaned, ""
}

// queryBool reads an optional boolean query parameter.
func queryBool(r *http.Request, name string) *bool {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return nil
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return nil
	}
	return &value
}

package main

// The internal routes the Edge Runtime's sidecar polls: what to serve, and a body
// per bundled function. They take the project's sync token and nothing else, write
// no audit events, and a sync token authenticates nothing but these.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"sibilla/internal/store"
)

// syncRevisionHeader carries the revision of the copy the sidecar holds, so an
// answer can say nothing changed without saying anything else.
const syncRevisionHeader = "X-Sibilla-Revision"

// syncAnswer is the whole answer, with the secrets' own revision in it.
// Unchanged is the only field set when the revision the sidecar sent is current.
type syncAnswer struct {
	Revision  string              `json:"revision"`
	Unchanged bool                `json:"unchanged"`
	Functions []syncFunctionEntry `json:"functions"`
	Secrets   map[string]string   `json:"secrets"`
	// SecretsRevision is the digest of the sorted names and values, the same
	// one the revision is built from. The sidecar copies it into the manifest
	// and the runtime uses it in the worker pool key, so no secret value ever
	// reaches it.
	SecretsRevision string `json:"secrets_revision"`
}

// syncAnswerFile is one source file, with its bytes and their digest: the
// sidecar checks the digest before it writes what it received.
type syncAnswerFile struct {
	Path   string `json:"path"`
	Sha256 string `json:"sha256"`
	Body   []byte `json:"body"`
}

// syncFunctionEntry is one function in the sync answer, the same type the
// sidecar decodes. VerifyJWT defaults to true, the way the hosted platform's
// does; the mode says where the code comes from: "eszip" from the body route,
// "sources" from the files list.
type syncFunctionEntry struct {
	Slug       string           `json:"slug"`
	Version    int              `json:"version"`
	VerifyJWT  bool             `json:"verify_jwt"`
	Mode       string           `json:"mode"`
	Entrypoint string           `json:"entrypoint,omitempty"`
	EzbrSha256 string           `json:"ezbr_sha256,omitempty"`
	Files      []syncAnswerFile `json:"files"`
	// Dir is where this version's code lives, filled by the sidecar when it
	// writes the manifest.
	Dir string `json:"dir,omitempty"`
}

// handleFunctionsSync answers everything the sidecar serves in one request:
// the metadata of every live function, the sources of a --use-api deploy, and
// the project's secrets.
func (a *api) handleFunctionsSync(w http.ResponseWriter, r *http.Request) {
	project, ok := a.syncProject(w, r, r.URL.Query().Get("ref"))
	if !ok {
		return
	}

	functions, err := a.backend.FunctionsForProject(r.Context(), project.Ref)
	if err != nil {
		a.logger.Printf("sync: list the functions of %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot read the project's functions")
		return
	}

	secrets, err := a.engine.Secrets(r.Context(), project.Ref)
	if err != nil {
		a.logger.Printf("sync: read the secrets of %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot read the project's secrets")
		return
	}
	answer := syncAnswer{Functions: []syncFunctionEntry{}, Secrets: map[string]string{}}
	for _, secret := range secrets {
		answer.Secrets[secret.Name] = secret.Value
	}

	// The revision and the secrets revision both carry a digest of every
	// secret, so a changed value moves them and the sidecar fetches the whole
	// answer again; the values never appear in either.
	names := make([]string, 0, len(answer.Secrets))
	for name := range answer.Secrets {
		names = append(names, name)
	}
	slices.Sort(names)
	secretsRevision := ""
	for _, name := range names {
		secretsRevision += name + ":" + sha256Hex([]byte(answer.Secrets[name])) + ";"
	}
	answer.SecretsRevision = sha256Hex([]byte(secretsRevision))

	revision := "functions:"
	for _, fn := range functions {
		revision += fn.Slug + ":" + fn.EzbrSha256 + ":" + strconv.Itoa(fn.Version) + ";"
	}
	answer.Revision = sha256Hex([]byte(revision + secretsRevision))
	// Every project polls every two seconds, so an unchanged answer is decided
	// before any function's files are read.
	if r.Header.Get(syncRevisionHeader) == answer.Revision {
		writeJSON(w, http.StatusOK, syncAnswer{Revision: answer.Revision, Unchanged: true})
		return
	}

	for _, fn := range functions {
		entry := syncFunctionEntry{
			Slug:       fn.Slug,
			Version:    fn.Version,
			VerifyJWT:  fn.VerifyJWT == nil || *fn.VerifyJWT,
			Mode:       "sources",
			EzbrSha256: fn.EzbrSha256,
		}
		if fn.EzbrSha256 != "" {
			entry.Mode = "eszip"
		} else {
			// The workdir-relative entrypoint path is what the sidecar locates
			// the function's own directory by.
			entry.Entrypoint = fn.EntrypointPath
			files, err := a.backend.FunctionFiles(r.Context(), project.Ref, fn.Slug)
			if err != nil {
				a.logger.Printf("sync: read the files of %s of %s: %v", fn.Slug, project.Ref, err)
				writeError(w, http.StatusInternalServerError, "cannot read the function's files")
				return
			}
			entry.Files = []syncAnswerFile{}
			for path, body := range files {
				entry.Files = append(entry.Files, syncAnswerFile{
					Path:   path,
					Sha256: sha256Hex(body),
					Body:   body,
				})
			}
		}
		answer.Functions = append(answer.Functions, entry)
	}
	writeJSON(w, http.StatusOK, answer)
}

// handleFunctionsSyncBody answers one bundled function's body, byte for byte as
// the CLI uploaded it.
func (a *api) handleFunctionsSyncBody(w http.ResponseWriter, r *http.Request) {
	project, ok := a.syncProject(w, r, r.URL.Query().Get("ref"))
	if !ok {
		return
	}
	slug := r.PathValue("slug")
	body, err := a.backend.FunctionBody(r.Context(), project.Ref, slug)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "function not found")
		return
	}
	if err != nil {
		a.logger.Printf("sync: read the body of %s of %s: %v", slug, project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot read the function's body")
		return
	}
	w.Header().Set("Content-Type", "application/vnd.denoland.eszip")
	_, _ = w.Write(body)
}

// syncProject authenticates the sync token and resolves the ref it names. The
// token names its own project: another ref is 404. A user's access token is
// refused without a lookup, and a sync token fails the user routes by its shape.
func (a *api) syncProject(w http.ResponseWriter, r *http.Request, ref string) (store.Project, bool) {
	token := bearerValue(r.Header.Get("Authorization"))
	if token == "" {
		writeError(w, http.StatusUnauthorized, "the sync token is missing")
		return store.Project{}, false
	}
	project, err := a.backend.SyncTokenProject(r.Context(), token, ref)
	if errors.Is(err, store.ErrNotFound) {
		// One answer for an unknown token, another project's ref and a token
		// of a deleted project: none of them says which.
		writeError(w, http.StatusNotFound, "not found")
		return store.Project{}, false
	}
	if err != nil {
		a.logger.Printf("sync: resolve the token: %v", err)
		writeError(w, http.StatusInternalServerError, "cannot authenticate the sync token")
		return store.Project{}, false
	}
	return project, true
}

// bearerValue reads the bearer token of an Authorization header, whatever its
// shape: the route decides what a token has to look like.
func bearerValue(header string) string {
	scheme, rest, found := strings.Cut(header, " ")
	if !found || !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(rest) == "" {
		return ""
	}
	return strings.TrimSpace(rest)
}

// sha256Hex is the SHA-256 of bytes as plain hex.
func sha256Hex(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"sibilla/internal/store"
)

// loginRoleTTL is how long the role the CLI logs in with stays usable. The CLI
// connects right after minting it, so a few minutes are plenty.
const loginRoleTTL = 5 * time.Minute

// secretNamePattern is the shape of a secret's name. The Management API takes
// an environment variable name, and so do we.
var secretNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// reservedSecretPrefix is refused on the server as well as by the CLI: the
// platform itself sets those variables in the runtime.
const reservedSecretPrefix = "SUPABASE_"

// loginRoleRequest is V1CreateLoginRoleBody. read_only is the only field the
// CLI sends, always false today. A read-only role is refused: the role is a
// member of postgres, and default_transaction_read_only is only a default the
// session can turn off, so it would not be read only.
type loginRoleRequest struct {
	ReadOnly bool `json:"read_only"`
}

// loginRoleResponse is V1CreateLoginRoleResponse: all three fields are
// required by the schema the CLI decodes against.
type loginRoleResponse struct {
	Role       string `json:"role"`
	Password   string `json:"password"`
	TTLSeconds int64  `json:"ttl_seconds"`
}

// secretResponse is SecretResponse: the value is a digest, never the value.
type secretResponse struct {
	Name      string `json:"name"`
	Value     string `json:"value"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

// typesResponse is TypescriptResponse: the types text in a JSON field, not the
// body of the answer.
type typesResponse struct {
	Types string `json:"types"`
}

// handleLoginRole mints a temporary role in the project's database for the CLI
// to push migrations with. Every mint is audited with the role's name and
// never its password.
func (a *api) handleLoginRole(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.projectForUser(w, r, user)
	if !ok {
		return
	}
	if project.Status != store.ProjectHealthy {
		writeError(w, http.StatusConflict,
			"project "+project.Ref+" is "+managementStatus(project.Status)+", its database is not ready")
		return
	}

	// An empty body is what a client that sends none sends; the schema only
	// has the optional read_only field.
	var body loginRoleRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "the request body is not valid JSON")
		return
	}

	if body.ReadOnly {
		writeError(w, http.StatusBadRequest, "read-only login roles are not supported")
		return
	}

	role, err := a.engine.CreateLoginRole(r.Context(), project.Ref, loginRoleTTL)
	if err != nil {
		a.logger.Printf("mint a login role for %s: %v", project.Ref, err)
		writeError(w, http.StatusServiceUnavailable, "cannot reach the project's database right now")
		return
	}

	if err := a.backend.RecordAudit(r.Context(), store.Actor{UserID: user.ID},
		project.OrganizationID, project.Ref, "login_role.created",
		map[string]any{"role": role.Role, "ttl_seconds": int64(role.TTL.Seconds())}); err != nil {
		a.logger.Printf("audit the login role of %s: %v", project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot record the login role")
		return
	}

	writeJSON(w, http.StatusCreated, loginRoleResponse{
		Role:       role.Role,
		Password:   role.Password,
		TTLSeconds: int64(role.TTL.Seconds()),
	})
}

// handleSecretsList answers the names and the digest of each secret.
func (a *api) handleSecretsList(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.projectForUser(w, r, user)
	if !ok {
		return
	}
	secrets, err := a.engine.Secrets(r.Context(), project.Ref)
	if err != nil {
		a.logger.Printf("read the secrets of %s: %v", project.Ref, err)
		writeError(w, http.StatusServiceUnavailable, "cannot read the project's secrets right now")
		return
	}

	response := make([]secretResponse, 0, len(secrets))
	for _, secret := range secrets {
		entry := secretResponse{Name: secret.Name, Value: digestOf(secret.Value)}
		if !secret.UpdatedAt.IsZero() {
			entry.UpdatedAt = secret.UpdatedAt.UTC().Format(time.RFC3339)
		}
		response = append(response, entry)
	}
	writeJSON(w, http.StatusOK, response)
}

// handleSecretsSet writes the secrets of the request and answers 201.
func (a *api) handleSecretsSet(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.projectForUser(w, r, user)
	if !ok {
		return
	}

	var body []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "the request body is not a list of secrets")
		return
	}
	if len(body) == 0 {
		writeError(w, http.StatusBadRequest, "no secret was given")
		return
	}

	values := make(map[string]string, len(body))
	names := make([]string, 0, len(body))
	for _, secret := range body {
		if message := checkSecretName(secret.Name); message != "" {
			writeError(w, http.StatusBadRequest, message)
			return
		}
		values[secret.Name] = secret.Value
		names = append(names, secret.Name)
	}

	if err := a.engine.SetSecrets(r.Context(), project.Ref, values); err != nil {
		a.logger.Printf("write the secrets of %s: %v", project.Ref, err)
		writeError(w, http.StatusServiceUnavailable, "cannot write the project's secrets right now")
		return
	}
	if err := a.auditSecretChange(w, r, user, project, "secrets.set", names); err != nil {
		return
	}
	writeJSON(w, http.StatusCreated, nil)
}

// handleSecretsDelete removes the named secrets.
func (a *api) handleSecretsDelete(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.projectForUser(w, r, user)
	if !ok {
		return
	}

	var names []string
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&names); err != nil {
		writeError(w, http.StatusBadRequest, "the request body is not a list of secret names")
		return
	}
	for _, name := range names {
		if message := checkSecretName(name); message != "" {
			writeError(w, http.StatusBadRequest, message)
			return
		}
	}

	if err := a.engine.DeleteSecrets(r.Context(), project.Ref, names); err != nil {
		a.logger.Printf("delete the secrets of %s: %v", project.Ref, err)
		writeError(w, http.StatusServiceUnavailable, "cannot delete the project's secrets right now")
		return
	}
	if err := a.auditSecretChange(w, r, user, project, "secrets.deleted", names); err != nil {
		return
	}
	writeJSON(w, http.StatusOK, nil)
}

// auditSecretChange records a secrets write with the names only: the values
// never reach the audit log.
func (a *api) auditSecretChange(w http.ResponseWriter, r *http.Request, user store.User, project store.Project, action string, names []string) error {
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)
	if err := a.backend.RecordAudit(r.Context(), store.Actor{UserID: user.ID},
		project.OrganizationID, project.Ref, action, map[string]any{"names": sorted}); err != nil {
		a.logger.Printf("audit %s of %s: %v", action, project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot record the change")
		return err
	}
	return nil
}

// checkSecretName returns the reason a name is refused, and an empty string
// when it is fine.
func checkSecretName(name string) string {
	if strings.HasPrefix(name, reservedSecretPrefix) {
		return "a secret name cannot start with " + reservedSecretPrefix
	}
	if !secretNamePattern.MatchString(name) {
		return "a secret name must be a variable name: letters, digits and underscores, not starting with a digit"
	}
	return ""
}

// handleTypes answers the project's TypeScript types, read from the project's
// own postgres-meta. A failure there is an error, never an empty answer.
func (a *api) handleTypes(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.projectForUser(w, r, user)
	if !ok {
		return
	}

	var schemas []string
	if raw := strings.TrimSpace(r.URL.Query().Get("included_schemas")); raw != "" {
		for _, schema := range strings.Split(raw, ",") {
			if trimmed := strings.TrimSpace(schema); trimmed != "" {
				schemas = append(schemas, trimmed)
			}
		}
	}

	types, err := a.engine.TypeScriptTypes(r.Context(), project.Ref, schemas)
	if err != nil {
		a.logger.Printf("generate the types of %s: %v", project.Ref, err)
		writeError(w, http.StatusBadGateway, "the project's postgres-meta did not answer with its types")
		return
	}
	writeJSON(w, http.StatusOK, typesResponse{Types: types})
}

// digestOf is the SHA-256 of a secret's value, in the shape the CLI prints.
func digestOf(value string) string {
	sum := sha256.Sum256([]byte(value))
	return "sha256:" + hex.EncodeToString(sum[:])
}

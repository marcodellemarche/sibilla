package main

import (
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"sibilla/internal/engine"
	"sibilla/internal/store"
)

// The routes the official MCP server's in-scope tools call: the SQL query
// and migration routes, the legacy key flag, one function's files, an
// organization by slug and the caller's profile.

// maxSQLBody bounds one query or migration an MCP client may send: the
// server's own limit, so one request cannot fill the API's memory.
const maxSQLBody = 2 << 20

// queryRequest is the body executeSql sends: the SQL text, bound parameters
// and whether the query runs in a read-only transaction.
type queryRequest struct {
	Query      string `json:"query"`
	ReadOnly   bool   `json:"read_only"`
	Parameters []any  `json:"parameters"`
}

// migrationRequest is the body applyMigration sends: a name and the SQL it
// applies in one transaction.
type migrationRequest struct {
	Name  string `json:"name"`
	Query string `json:"query"`
}

// migrationResponse is one row of the history the tools read: version is the
// timestamp the platform recorded for it, name what the caller named it.
type migrationResponse struct {
	Version string `json:"version"`
	Name    string `json:"name"`
}

// legacyAPIKeysResponse tells the tools whether legacy JWT keys are enabled
// on the project. The platform always answers them, so the value is true.
type legacyAPIKeysResponse struct {
	Enabled bool `json:"enabled"`
}

// profileResponse is what /v1/profile answers: the server does not use the
// body, and the MCP server reads only the X-Gotrue-Id header, so anything the
// auth schema requires is an empty object.
type profileResponse struct {
	ID string `json:"id"`
}

// handleQuery runs one SQL statement on the project's database, the route
// behind execute_sql, list_tables and list_extensions. The SQL text reaches
// no audit row and no log.
func (a *api) handleQuery(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.healthyProject(w, r, user)
	if !ok {
		return
	}

	var body queryRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxSQLBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "the request body is not valid JSON")
		return
	}
	if strings.TrimSpace(body.Query) == "" {
		writeError(w, http.StatusBadRequest, "the query is empty")
		return
	}
	if len(body.Parameters) > 100 {
		writeError(w, http.StatusBadRequest, "too many parameters")
		return
	}

	// The upstream answer is a JSON array of row objects, the column names
	// as keys. The MCP server hands the array to its tool, which either parses
	// it against its own schema (list_tables) or wraps it for the model
	// (execute_sql).
	rows, err := a.engine.Query(r.Context(), project.Ref, body.Query, body.Parameters, body.ReadOnly)
	if err != nil {
		a.writeSQLError(w, err)
		return
	}

	if err := a.auditSQL(w, r, user, project, "database.query", body.ReadOnly); err != nil {
		return
	}
	writeJSON(w, http.StatusOK, rowsToObjects(rows))
}

// handleMigrationsList answers the project's migration history, the same table
// the CLI's migration list reads.
func (a *api) handleMigrationsList(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.healthyProject(w, r, user)
	if !ok {
		return
	}
	migrations, err := a.engine.Migrations(r.Context(), project.Ref)
	if err != nil {
		a.writeSQLError(w, err)
		return
	}
	response := make([]migrationResponse, 0, len(migrations))
	for _, migration := range migrations {
		response = append(response, migrationResponse{Version: migration.Version, Name: migration.Name})
	}
	writeJSON(w, http.StatusOK, response)
}

// handleMigrationsApply applies {name, query} in one transaction and records
// it in the history the CLI reads. The SQL text reaches no audit row and no
// log.
func (a *api) handleMigrationsApply(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.healthyProject(w, r, user)
	if !ok {
		return
	}

	var body migrationRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxSQLBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "the request body is not valid JSON")
		return
	}
	if strings.TrimSpace(body.Name) == "" {
		writeError(w, http.StatusBadRequest, "the migration name is empty")
		return
	}
	if strings.TrimSpace(body.Query) == "" {
		writeError(w, http.StatusBadRequest, "the migration query is empty")
		return
	}

	migration, err := a.engine.ApplyMigration(r.Context(), project.Ref, body.Name, body.Query)
	if err != nil {
		a.writeSQLError(w, err)
		return
	}
	if err := a.auditSQL(w, r, user, project, "database.migration_applied", false); err != nil {
		return
	}
	writeJSON(w, http.StatusCreated, migrationResponse{Version: migration.Version, Name: migration.Name})
}

// handleLegacyAPIKeys answers whether the legacy JWT keys are enabled: the
// tools read this to mark the anon key in their answers. The platform serves
// the legacy JWTs, so this is the constant yes.
func (a *api) handleLegacyAPIKeys(w http.ResponseWriter, r *http.Request, user store.User) {
	if _, ok := a.projectForUser(w, r, user); !ok {
		return
	}
	writeJSON(w, http.StatusOK, legacyAPIKeysResponse{Enabled: true})
}

// handleFunctionBody answers one function's files as multipart/form-data, the
// shape get_edge_function reads: one file part per uploaded source, named by
// its workdir-relative path. A function the platform holds as a bundle has no
// sources, so the answer carries the stored bytes under the entrypoint path.
func (a *api) handleFunctionBody(w http.ResponseWriter, r *http.Request, user store.User) {
	project, ok := a.projectForUser(w, r, user)
	if !ok {
		return
	}
	slug := r.PathValue("slug")
	files, err := a.backend.FunctionFiles(r.Context(), project.Ref, slug)
	if err != nil {
		a.logger.Printf("read the files of %s of %s: %v", slug, project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot read the function's files")
		return
	}
	if len(files) == 0 {
		// The platform holds this function as a bundle, not as sources. The
		// tools expect the entrypoint to be there, so answer the stored bytes
		// under the entrypoint path the metadata carries.
		function, err := a.backend.FunctionBySlug(r.Context(), project.Ref, slug)
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "function not found")
			return
		}
		if err != nil {
			a.logger.Printf("read function %s of %s: %v", slug, project.Ref, err)
			writeError(w, http.StatusInternalServerError, "cannot read the function")
			return
		}
		body, err := a.backend.FunctionBody(r.Context(), project.Ref, slug)
		if err != nil {
			a.logger.Printf("read the body of %s of %s: %v", slug, project.Ref, err)
			writeError(w, http.StatusInternalServerError, "cannot read the function's body")
			return
		}
		name := function.EntrypointPath
		if name == "" {
			name = "index.ts"
		}
		files = map[string][]byte{(strings.TrimPrefix(name, "supabase/functions/")): body}
	}

	writer := multipartWriter(w)
	for name, body := range files {
		part, err := writer.CreateFormFile("file", strings.TrimPrefix(name, "supabase/functions/"))
		if err != nil {
			return
		}
		if _, err := part.Write(body); err != nil {
			return
		}
	}
	writer.Close()
}

// handleOrganizationBySlug answers one organization the token's user is a
// member of, by its slug or its uuid, in the shape get_organization parses.
func (a *api) handleOrganizationBySlug(w http.ResponseWriter, r *http.Request, user store.User) {
	named := r.PathValue("slug")
	org, err := a.backend.OrganizationBySlugOrID(r.Context(), named)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "organization "+named+" does not exist")
			return
		}
		a.logger.Printf("read organization %s: %v", named, err)
		writeError(w, http.StatusInternalServerError, "cannot read the organization")
		return
	}
	member, err := a.backend.UserIsMember(r.Context(), org.ID, user.ID)
	if err != nil {
		a.logger.Printf("check the membership of %s: %v", org.Slug, err)
		writeError(w, http.StatusInternalServerError, "cannot check the organization membership")
		return
	}
	if !member {
		writeError(w, http.StatusNotFound, "organization not found")
		return
	}
	writeJSON(w, http.StatusOK, organizationDetail{
		ID: org.ID.String(), Name: org.Name, Slug: org.Slug,
		AllowedReleaseChannels: []string{"ga"},
		OptInTags:              []string{},
	})
}

// organizationDetail is the shape organizationSchema parses: an organization
// with the fields the account tools read.
type organizationDetail struct {
	ID                     string   `json:"id"`
	Name                   string   `json:"name"`
	Slug                   string   `json:"slug"`
	Plan                   string   `json:"plan,omitempty"`
	AllowedReleaseChannels []string `json:"allowed_release_channels"`
	OptInTags              []string `json:"opt_in_tags"`
}

// handleProfile answers the caller's own profile. The MCP server's feedback
// group reads only the X-Gotrue-Id response header; the e2e suite proves the
// account tools work without it, so a plain JSON answer is what this is.
func (a *api) handleProfile(w http.ResponseWriter, r *http.Request, user store.User) {
	writeJSON(w, http.StatusOK, profileResponse{ID: user.ID.String()})
}

// healthyProject is projectForUser with the healthy check the SQL routes
// need: a database that is still coming up is not a database yet.
func (a *api) healthyProject(w http.ResponseWriter, r *http.Request, user store.User) (store.Project, bool) {
	project, ok := a.projectForUser(w, r, user)
	if !ok {
		return store.Project{}, false
	}
	if project.Status != store.ProjectHealthy {
		writeError(w, http.StatusConflict,
			"project "+project.Ref+" is "+managementStatus(project.Status)+", its database is not ready")
		return store.Project{}, false
	}
	return project, true
}

// writeSQLError answers a database failure the way the tools read it: the
// Postgres message in the JSON message field, so the model sees what the
// server said. The SQL text reaches neither the answer nor the log.
func (a *api) writeSQLError(w http.ResponseWriter, err error) {
	if errors.Is(err, engine.ErrReadOnly) {
		writeError(w, http.StatusForbidden, "cannot execute a write statement in read-only mode")
		return
	}
	auditLogLine := err.Error()
	if pgMessage(err) == "" {
		auditLogLine = "no postgres message"
	}
	a.logger.Printf("run SQL against the project's database: %s", auditLogLine)
	writeError(w, http.StatusServiceUnavailable, "cannot run the SQL against the project's database: "+pgMessage(err))
}

// pgMessage digs the Postgres error text out of the driver's error, so the
// client sees what the server said, without the SQL text the driver might
// carry in its own framing of the error.
func pgMessage(err error) string {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return ""
	}
	return pgErr.Message
}

// auditSQL records that SQL ran on a project, with never the SQL text or its
// results in the audit row.
func (a *api) auditSQL(w http.ResponseWriter, r *http.Request, user store.User, project store.Project, action string, readOnly bool) error {
	details := map[string]any{"read_only": readOnly}
	if err := a.backend.RecordAudit(r.Context(), store.Actor{UserID: user.ID},
		project.OrganizationID, project.Ref, action, details); err != nil {
		a.logger.Printf("audit %s of %s: %v", action, project.Ref, err)
		writeError(w, http.StatusInternalServerError, "cannot record the change")
		return err
	}
	return nil
}

// rowsToObjects renders the query answer as the upstream shape: one JSON
// object per row, the column names as keys, an array of them.
func rowsToObjects(rows engine.QueryResult) []map[string]any {
	objects := make([]map[string]any, 0, len(rows.Rows))
	for _, row := range rows.Rows {
		object := make(map[string]any, len(rows.Columns))
		for i, column := range rows.Columns {
			if i < len(row) {
				object[column] = row[i]
			}
		}
		objects = append(objects, object)
	}
	return objects
}

// multipartWriter keeps the multipart answer in one place: the boundary header
// and the writer that streams the parts.
func multipartWriter(w http.ResponseWriter) *multipart.Writer {
	writer := multipart.NewWriter(w)
	w.Header().Set("Content-Type", "multipart/form-data; boundary="+writer.Boundary())
	return writer
}

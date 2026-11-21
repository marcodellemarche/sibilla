package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// FunctionStatus is where a project's Edge Function is. A removed function
// keeps its slug and its version, and none of its code.
type FunctionStatus string

const (
	FunctionActive  FunctionStatus = "ACTIVE"
	FunctionRemoved FunctionStatus = "REMOVED"
)

// Function is one Edge Function of a project, as the client last uploaded it.
// The body or the sources are not part of this: they are read on their own, so
// listing functions never carries a megabyte.
type Function struct {
	ProjectRef     string
	Slug           string
	Name           string
	Version        int
	Status         FunctionStatus
	VerifyJWT      *bool
	EntrypointPath string
	ImportMapPath  string
	StaticPatterns []string
	// EzbrSha256 is the SHA-256 of the eszip body this platform holds, in hex.
	// It is what the CLI compares to decide a deploy has nothing to do.
	EzbrSha256 string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// FunctionBundle is a deploy the CLI bundled itself: the eszip body, whole.
type FunctionBundle struct {
	Slug           string
	Name           string
	VerifyJWT      *bool
	EntrypointPath string
	ImportMapPath  string
	Body           []byte
}

// FunctionSources is a deploy the CLI sent as sources: one entry per file, keyed
// by the workdir-relative path the CLI uploaded it with.
type FunctionSources struct {
	Slug           string
	Name           string
	VerifyJWT      *bool
	EntrypointPath string
	ImportMapPath  string
	StaticPatterns []string
	Files          map[string][]byte
}

// FunctionMetadata is what a bulk update may change about a function that is
// already stored. It never carries code and never moves the version.
type FunctionMetadata struct {
	Slug           string
	Name           string
	VerifyJWT      *bool
	EntrypointPath string
	ImportMapPath  string
	StaticPatterns []string
}

// functionUpload is what one deploy stores, whichever shape it arrived in.
type functionUpload struct {
	name           string
	verifyJWT      *bool
	entrypointPath string
	importMapPath  string
	staticPatterns []string
	eszip          []byte
	files          map[string][]byte
}

// FunctionsForProject lists a project's live functions, by slug.
func (s *Store) FunctionsForProject(ctx context.Context, projectRef string) ([]Function, error) {
	rows, err := s.pool.Query(ctx,
		`select project_ref, slug, name, version, status, verify_jwt, entrypoint_path,
		        import_map_path, static_patterns, coalesce(ezbr_sha256, ''), created_at, updated_at
		 from project_functions
		 where project_ref = $1 and status = $2
		 order by slug`, projectRef, FunctionActive)
	if err != nil {
		return nil, fmt.Errorf("list the functions of %s: %w", projectRef, err)
	}
	defer rows.Close()

	var functions []Function
	for rows.Next() {
		f, err := scanFunction(rows)
		if err != nil {
			return nil, fmt.Errorf("list the functions of %s: %w", projectRef, err)
		}
		functions = append(functions, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list the functions of %s: %w", projectRef, err)
	}
	return functions, nil
}

// FunctionBySlug reads one live function.
func (s *Store) FunctionBySlug(ctx context.Context, projectRef, slug string) (Function, error) {
	f, err := scanFunction(s.pool.QueryRow(ctx, functionColumns+`
		 where project_ref = $1 and slug = $2 and status = $3`, projectRef, slug, FunctionActive))
	if errors.Is(err, pgx.ErrNoRows) {
		return Function{}, fmt.Errorf("%w: function %q of %s", ErrNotFound, slug, projectRef)
	}
	if err != nil {
		return Function{}, fmt.Errorf("read function %s of %s: %w", slug, projectRef, err)
	}
	return f, nil
}

// FunctionBody is the eszip body of a function deployed as a bundle. A function
// deployed as sources has none.
func (s *Store) FunctionBody(ctx context.Context, projectRef, slug string) ([]byte, error) {
	var body []byte
	err := s.pool.QueryRow(ctx,
		`select eszip from project_functions where project_ref = $1 and slug = $2 and status = $3`,
		projectRef, slug, FunctionActive).Scan(&body)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: function %q of %s", ErrNotFound, slug, projectRef)
	}
	if err != nil {
		return nil, fmt.Errorf("read the body of %s of %s: %w", slug, projectRef, err)
	}
	if body == nil {
		return nil, fmt.Errorf("%w: function %s of %s was deployed as sources", ErrNotFound, slug, projectRef)
	}
	return body, nil
}

// FunctionFiles is the sources of a function deployed with --use-api, keyed by
// the path the CLI uploaded them with.
func (s *Store) FunctionFiles(ctx context.Context, projectRef, slug string) (map[string][]byte, error) {
	rows, err := s.pool.Query(ctx,
		`select path, body from function_files where project_ref = $1 and slug = $2 order by path`,
		projectRef, slug)
	if err != nil {
		return nil, fmt.Errorf("read the files of %s of %s: %w", slug, projectRef, err)
	}
	defer rows.Close()

	files := map[string][]byte{}
	for rows.Next() {
		var path string
		var body []byte
		if err := rows.Scan(&path, &body); err != nil {
			return nil, fmt.Errorf("read the files of %s of %s: %w", slug, projectRef, err)
		}
		files[path] = body
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the files of %s of %s: %w", slug, projectRef, err)
	}
	return files, nil
}

// CreateFunctionBundle stores a bundled deploy under a slug that has to be free.
// The slug being taken is ErrAlreadyExists, which is the CLI's duplicate path: it
// then updates instead.
func (s *Store) CreateFunctionBundle(ctx context.Context, actor Actor, projectRef string, bundle FunctionBundle) (Function, error) {
	upload := functionUpload{
		name:           bundle.Name,
		verifyJWT:      bundle.VerifyJWT,
		entrypointPath: bundle.EntrypointPath,
		importMapPath:  bundle.ImportMapPath,
		eszip:          bundle.Body,
	}
	return s.writeFunction(ctx, actor, projectRef, bundle.Slug, writeCreate, upload)
}

// UpdateFunctionBundle replaces the body of an existing function.
func (s *Store) UpdateFunctionBundle(ctx context.Context, actor Actor, projectRef, slug string, bundle FunctionBundle) (Function, error) {
	upload := functionUpload{
		name:           bundle.Name,
		verifyJWT:      bundle.VerifyJWT,
		entrypointPath: bundle.EntrypointPath,
		importMapPath:  bundle.ImportMapPath,
		eszip:          bundle.Body,
	}
	return s.writeFunction(ctx, actor, projectRef, slug, writeUpdate, upload)
}

// DeployFunctionSources stores a sources deploy, creating the function when it is
// not there yet: the --use-api route is the only one that writes this shape.
func (s *Store) DeployFunctionSources(ctx context.Context, actor Actor, projectRef string, sources FunctionSources) (Function, error) {
	upload := functionUpload{
		name:           sources.Name,
		verifyJWT:      sources.VerifyJWT,
		entrypointPath: sources.EntrypointPath,
		importMapPath:  sources.ImportMapPath,
		staticPatterns: sources.StaticPatterns,
		files:          sources.Files,
	}
	return s.writeFunction(ctx, actor, projectRef, sources.Slug, writeUpsert, upload)
}

// functionWrite says what a write does to the slug it names.
type functionWrite int

const (
	writeCreate functionWrite = iota
	writeUpdate
	writeUpsert
)

// writeFunction stores one deploy and its audit event in one transaction. The
// event carries the slug and the version, never the code.
func (s *Store) writeFunction(ctx context.Context, actor Actor, projectRef, slug string, mode functionWrite, upload functionUpload) (Function, error) {
	if err := actor.validate(); err != nil {
		return Function{}, err
	}
	if upload.name == "" {
		upload.name = slug
	}

	var function Function
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		organizationID, err := requireProjectMember(ctx, tx, actor, projectRef)
		if err != nil {
			return err
		}

		existing, err := functionForUpdate(ctx, tx, projectRef, slug)
		found := err == nil
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		// A removed function keeps its row and its slug, so deploying it again
		// brings it back rather than colliding with itself.
		removed := found && existing.Status == FunctionRemoved
		created := !found
		switch {
		case (created || removed) && mode == writeUpdate:
			return fmt.Errorf("%w: function %q of %s", ErrNotFound, slug, projectRef)
		case found && !removed && mode == writeCreate:
			return fmt.Errorf("%w: function %q of %s", ErrAlreadyExists, slug, projectRef)
		}

		if created {
			function, err = insertFunction(ctx, tx, projectRef, slug, upload)
		} else {
			function, err = updateFunction(ctx, tx, existing, upload)
		}
		if err != nil {
			return describe(err)
		}

		if err := writeFunctionFiles(ctx, tx, projectRef, slug, upload.files); err != nil {
			return err
		}

		action := "function.deployed"
		if created {
			action = "function.created"
		}
		return writeAudit(ctx, tx, auditEvent{
			actor:        actor,
			organization: &organizationID,
			projectRef:   &projectRef,
			action:       action,
			details: map[string]any{
				"slug":    slug,
				"version": function.Version,
				"mode":    uploadMode(upload),
			},
		})
	})
	if err != nil {
		return Function{}, err
	}
	return function, nil
}

// uploadMode names the shape a deploy arrived in, for the audit log.
func uploadMode(upload functionUpload) string {
	if upload.eszip != nil {
		return "bundle"
	}
	return "sources"
}

// insertFunction writes a new function at version 1.
func insertFunction(ctx context.Context, tx pgx.Tx, projectRef, slug string, upload functionUpload) (Function, error) {
	return scanFunction(tx.QueryRow(ctx,
		`insert into project_functions (project_ref, slug, name, version, status, verify_jwt,
		        entrypoint_path, import_map_path, static_patterns, ezbr_sha256, eszip)
		 values ($1, $2, $3, 1, $4, $5, $6, $7, $8, $9, $10)
		 returning `+functionFields,
		projectRef, slug, upload.name, FunctionActive, upload.verifyJWT,
		upload.entrypointPath, upload.importMapPath, staticPatterns(upload.staticPatterns),
		nullableSha(upload.eszip), upload.eszip))
}

// updateFunction replaces what a function holds and moves it to the next
// version. The payload of the other shape goes: a function served from sources
// has no eszip and the other way round.
func updateFunction(ctx context.Context, tx pgx.Tx, existing Function, upload functionUpload) (Function, error) {
	verifyJWT := existing.VerifyJWT
	if upload.verifyJWT != nil {
		verifyJWT = upload.verifyJWT
	}
	patterns := existing.StaticPatterns
	if upload.staticPatterns != nil {
		patterns = upload.staticPatterns
	}
	return scanFunction(tx.QueryRow(ctx,
		`update project_functions
		 set name = $3, version = version + 1, status = $4, verify_jwt = $5,
		     entrypoint_path = $6, import_map_path = $7, static_patterns = $8,
		     ezbr_sha256 = $9, eszip = $10, updated_at = now(), deleted_at = null
		 where project_ref = $1 and slug = $2
		 returning `+functionFields,
		existing.ProjectRef, existing.Slug, upload.name, FunctionActive, verifyJWT,
		upload.entrypointPath, upload.importMapPath, staticPatterns(patterns),
		nullableSha(upload.eszip), upload.eszip))
}

// writeFunctionFiles replaces a function's sources with the ones of this upload.
// A bundled upload has none, and the old ones go with it.
func writeFunctionFiles(ctx context.Context, tx pgx.Tx, projectRef, slug string, files map[string][]byte) error {
	if _, err := tx.Exec(ctx,
		"delete from function_files where project_ref = $1 and slug = $2", projectRef, slug); err != nil {
		return fmt.Errorf("clear the files of %s of %s: %w", slug, projectRef, err)
	}
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	for _, path := range paths {
		if _, err := tx.Exec(ctx,
			"insert into function_files (project_ref, slug, path, body) values ($1, $2, $3, $4)",
			projectRef, slug, path, files[path]); err != nil {
			return describe(err)
		}
	}
	return nil
}

// UpdateFunctionMetadata applies what a bulk update carries: the metadata of
// functions already stored, with no code and no version move.
func (s *Store) UpdateFunctionMetadata(ctx context.Context, actor Actor, projectRef string, items []FunctionMetadata) ([]Function, error) {
	if err := actor.validate(); err != nil {
		return nil, err
	}
	var functions []Function
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		organizationID, err := requireProjectMember(ctx, tx, actor, projectRef)
		if err != nil {
			return err
		}
		for _, item := range items {
			existing, err := functionForUpdate(ctx, tx, projectRef, item.Slug)
			if err != nil {
				return err
			}
			verifyJWT := existing.VerifyJWT
			if item.VerifyJWT != nil {
				verifyJWT = item.VerifyJWT
			}
			patterns := existing.StaticPatterns
			if item.StaticPatterns != nil {
				patterns = item.StaticPatterns
			}
			name := existing.Name
			if item.Name != "" {
				name = item.Name
			}
			entrypoint := existing.EntrypointPath
			if item.EntrypointPath != "" {
				entrypoint = item.EntrypointPath
			}
			importMap := existing.ImportMapPath
			if item.ImportMapPath != "" {
				importMap = item.ImportMapPath
			}
			updated, err := scanFunction(tx.QueryRow(ctx,
				`update project_functions
				 set name = $3, verify_jwt = $4, entrypoint_path = $5, import_map_path = $6,
				     static_patterns = $7, updated_at = now()
				 where project_ref = $1 and slug = $2
				 returning `+functionFields,
				projectRef, item.Slug, name, verifyJWT, entrypoint, importMap, staticPatterns(patterns)))
			if err != nil {
				return describe(err)
			}
			functions = append(functions, updated)
			if err := writeAudit(ctx, tx, auditEvent{
				actor:        actor,
				organization: &organizationID,
				projectRef:   &projectRef,
				action:       "function.updated",
				details:      map[string]any{"slug": item.Slug, "version": updated.Version},
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return functions, nil
}

// DeleteFunction removes a function's code and keeps its slug, its name and its
// version, so the audit log and the version history still name it.
func (s *Store) DeleteFunction(ctx context.Context, actor Actor, projectRef, slug string) (Function, error) {
	if err := actor.validate(); err != nil {
		return Function{}, err
	}
	var function Function
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		organizationID, err := requireProjectMember(ctx, tx, actor, projectRef)
		if err != nil {
			return err
		}
		function, err = scanFunction(tx.QueryRow(ctx,
			`update project_functions
			 set status = $3, deleted_at = now(), eszip = null, ezbr_sha256 = null, updated_at = now()
			 where project_ref = $1 and slug = $2 and status = $4
			 returning `+functionFields,
			projectRef, slug, FunctionRemoved, FunctionActive))
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: function %q of %s", ErrNotFound, slug, projectRef)
		}
		if err != nil {
			return describe(err)
		}
		if _, err := tx.Exec(ctx,
			"delete from function_files where project_ref = $1 and slug = $2", projectRef, slug); err != nil {
			return fmt.Errorf("clear the files of %s of %s: %w", slug, projectRef, err)
		}
		return writeAudit(ctx, tx, auditEvent{
			actor:        actor,
			organization: &organizationID,
			projectRef:   &projectRef,
			action:       "function.deleted",
			details:      map[string]any{"slug": slug, "version": function.Version},
		})
	})
	if err != nil {
		return Function{}, err
	}
	return function, nil
}

// requireProjectMember reads a project's organization and refuses an actor that
// does not belong to it. An unknown ref is ErrNotFound.
func requireProjectMember(ctx context.Context, tx pgx.Tx, actor Actor, projectRef string) (uuid.UUID, error) {
	var organizationID uuid.UUID
	err := tx.QueryRow(ctx, "select organization_id from projects where ref = $1", projectRef).Scan(&organizationID)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, fmt.Errorf("%w: project %q", ErrNotFound, projectRef)
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("read project %s: %w", projectRef, err)
	}
	if err := requireMember(ctx, tx, actor, organizationID); err != nil {
		return uuid.Nil, err
	}
	return organizationID, nil
}

// functionForUpdate reads a function and holds its row for the rest of the
// transaction, so two deploys of one slug queue instead of interleaving.
func functionForUpdate(ctx context.Context, tx pgx.Tx, projectRef, slug string) (Function, error) {
	f, err := scanFunction(tx.QueryRow(ctx, functionColumns+`
		 where project_ref = $1 and slug = $2 for update`, projectRef, slug))
	if errors.Is(err, pgx.ErrNoRows) {
		return Function{}, fmt.Errorf("%w: function %q of %s", ErrNotFound, slug, projectRef)
	}
	if err != nil {
		return Function{}, fmt.Errorf("read function %s of %s: %w", slug, projectRef, err)
	}
	return f, nil
}

// functionFields is the select list of every function read, in the order
// scanFunction expects.
const functionFields = `project_ref, slug, name, version, status, verify_jwt, entrypoint_path,
	        import_map_path, static_patterns, coalesce(ezbr_sha256, ''), created_at, updated_at`

const functionColumns = `select ` + functionFields + ` from project_functions`

// rowScanner is what pgx.Row and pgx.Rows have in common.
type rowScanner interface {
	Scan(dest ...any) error
}

func scanFunction(row rowScanner) (Function, error) {
	var f Function
	var patterns []string
	err := row.Scan(&f.ProjectRef, &f.Slug, &f.Name, &f.Version, &f.Status, &f.VerifyJWT,
		&f.EntrypointPath, &f.ImportMapPath, &patterns, &f.EzbrSha256, &f.CreatedAt, &f.UpdatedAt)
	if err != nil {
		return Function{}, err
	}
	f.StaticPatterns = patterns
	return f, nil
}

// staticPatterns turns an empty list into an empty array, so the column is never
// null.
func staticPatterns(patterns []string) []string {
	if patterns == nil {
		return []string{}
	}
	return patterns
}

// nullableSha is the SHA-256 of an eszip body, or null when there is no body.
func nullableSha(eszip []byte) *string {
	if eszip == nil {
		return nil
	}
	sum := sha256.Sum256(eszip)
	digest := hex.EncodeToString(sum[:])
	return &digest
}

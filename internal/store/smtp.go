package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// SMTPGenerationName is the platform_settings row holding the generation the
// API last spread: a random value the install draws, never a credential.
const SMTPGenerationName = "smtp.generation"

// SetSMTPGeneration records the generation and, when it moved, moves every live
// project to a new revision so the reconciler spreads the settings. The same
// generation changes nothing, which makes a restart of the API a no-op.
func (s *Store) SetSMTPGeneration(ctx context.Context, generation string) (bool, error) {
	generation = strings.TrimSpace(generation)
	if generation == "" {
		return false, fmt.Errorf("%w: the mail settings generation cannot be empty", ErrInvalidInput)
	}
	changed := false
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var current string
		err := tx.QueryRow(ctx,
			`select value from platform_settings where name = $1 for update`, SMTPGenerationName).Scan(&current)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			if _, err := tx.Exec(ctx,
				`insert into platform_settings (name, value) values ($1, $2)`,
				SMTPGenerationName, generation); err != nil {
				return fmt.Errorf("record the mail settings generation: %w", err)
			}
		case err != nil:
			return fmt.Errorf("read the mail settings generation: %w", err)
		case current == generation:
			return nil
		default:
			if _, err := tx.Exec(ctx,
				`update platform_settings set value = $2, updated_at = now() where name = $1`,
				SMTPGenerationName, generation); err != nil {
				return fmt.Errorf("record the mail settings generation: %w", err)
			}
		}
		changed = true
		if _, err := tx.Exec(ctx,
			`update projects set smtp_revision = smtp_revision + 1 where status <> 'deleted'`); err != nil {
			return fmt.Errorf("move the projects to the new mail settings: %w", err)
		}
		return nil
	})
	return changed, err
}

// ProjectsWithPendingSettings lists the healthy projects behind on something
// the platform sets for every project: the auth URLs or the mail credentials.
// Both travel in one upgrade, so a project behind on both is listed once.
func (s *Store) ProjectsWithPendingSettings(ctx context.Context) ([]Project, error) {
	rows, err := s.pool.Query(ctx,
		`select ref, organization_id, name, region, status, created_at, updated_at, deleted_at
		 from projects
		 where status = $1
		   and (auth_applied_revision < auth_revision or smtp_applied_revision < smtp_revision)
		 order by created_at, ref`, ProjectHealthy)
	if err != nil {
		return nil, fmt.Errorf("list the projects with pending settings: %w", err)
	}
	defer rows.Close()

	var projects []Project
	for rows.Next() {
		var p Project
		if err := rows.Scan(&p.Ref, &p.OrganizationID, &p.Name, &p.Region, &p.Status,
			&p.CreatedAt, &p.UpdatedAt, &p.DeletedAt); err != nil {
			return nil, fmt.Errorf("list the projects with pending settings: %w", err)
		}
		projects = append(projects, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list the projects with pending settings: %w", err)
	}
	return projects, nil
}

// SMTPRevisions reads where a project is with the mail settings: the revision
// the platform is at, and the one its namespace got.
func (s *Store) SMTPRevisions(ctx context.Context, ref string) (revision, applied int, err error) {
	err = s.pool.QueryRow(ctx,
		`select smtp_revision, smtp_applied_revision from projects where ref = $1`,
		strings.TrimSpace(ref)).Scan(&revision, &applied)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, 0, fmt.Errorf("%w: project %q", ErrNotFound, ref)
	}
	if err != nil {
		return 0, 0, fmt.Errorf("read the mail settings revision of %s: %w", ref, err)
	}
	return revision, applied, nil
}

// MarkSMTPSettingsApplied records that a project's namespace has revision. A
// revision that moved on meanwhile stays pending: the row keeps the higher one.
func (s *Store) MarkSMTPSettingsApplied(ctx context.Context, ref string, revision int) error {
	_, err := s.pool.Exec(ctx,
		`update projects set smtp_applied_revision = $2, updated_at = now()
		 where ref = $1 and smtp_applied_revision < $2`,
		strings.TrimSpace(ref), revision)
	if err != nil {
		return fmt.Errorf("mark the mail settings of %s applied: %w", ref, err)
	}
	return nil
}

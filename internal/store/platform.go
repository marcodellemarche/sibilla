package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// PlatformGenerationName is the platform_settings row holding the generation
// the API last spread: the API's own image plus a digest of what the engine
// renders a project from.
const PlatformGenerationName = "platform.generation"

// SetPlatformGeneration records the generation and, when it moved, moves every
// live project to a new revision of the platform. The same generation changes
// nothing, which makes a restart of the API a no-op.
func (s *Store) SetPlatformGeneration(ctx context.Context, generation string) (bool, error) {
	generation = strings.TrimSpace(generation)
	if generation == "" {
		return false, fmt.Errorf("%w: the platform generation cannot be empty", ErrInvalidInput)
	}
	changed := false
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		current, err := recordSetting(ctx, tx, PlatformGenerationName, generation)
		if err != nil {
			return err
		}
		if current == generation {
			return nil
		}
		if _, err := tx.Exec(ctx, `update platform_revision set revision = revision + 1`); err != nil {
			return fmt.Errorf("move the platform revision: %w", err)
		}
		changed = true
		return nil
	})
	return changed, err
}

// PlatformRevision is where the platform is and where a project is with it: the
// revision the API last spread, and the one a project's namespace got.
func (s *Store) PlatformRevision(ctx context.Context, ref string) (revision, applied int, err error) {
	err = s.pool.QueryRow(ctx,
		`select r.revision, p.platform_applied_revision
		 from projects p cross join platform_revision r
		 where p.ref = $1`, strings.TrimSpace(ref)).Scan(&revision, &applied)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, 0, fmt.Errorf("%w: project %q", ErrNotFound, ref)
	}
	if err != nil {
		return 0, 0, fmt.Errorf("read the platform revision of %s: %w", ref, err)
	}
	return revision, applied, nil
}

// CurrentPlatformRevision is the revision the platform is at.
func (s *Store) CurrentPlatformRevision(ctx context.Context) (int, error) {
	var revision int
	if err := s.pool.QueryRow(ctx, `select revision from platform_revision`).Scan(&revision); err != nil {
		return 0, fmt.Errorf("read the platform revision: %w", err)
	}
	return revision, nil
}

// MarkPlatformApplied records that a project's namespace has the platform's
// revision. A revision that moved on meanwhile stays pending.
func (s *Store) MarkPlatformApplied(ctx context.Context, ref string, revision int) error {
	_, err := s.pool.Exec(ctx,
		`update projects set platform_applied_revision = $2, updated_at = now()
		 where ref = $1 and platform_applied_revision < $2`,
		strings.TrimSpace(ref), revision)
	if err != nil {
		return fmt.Errorf("mark the platform of %s applied: %w", ref, err)
	}
	return nil
}

// recordSetting writes one platform_settings row and answers what it held
// before, so a caller tells a value that moved from one already there.
func recordSetting(ctx context.Context, tx pgx.Tx, name, value string) (string, error) {
	var current string
	err := tx.QueryRow(ctx,
		`select value from platform_settings where name = $1 for update`, name).Scan(&current)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if _, err := tx.Exec(ctx,
			`insert into platform_settings (name, value) values ($1, $2)`, name, value); err != nil {
			return "", fmt.Errorf("record %s: %w", name, err)
		}
		return "", nil
	case err != nil:
		return "", fmt.Errorf("read %s: %w", name, err)
	case current == value:
		return current, nil
	}
	if _, err := tx.Exec(ctx,
		`update platform_settings set value = $2, updated_at = now() where name = $1`, name, value); err != nil {
		return "", fmt.Errorf("record %s: %w", name, err)
	}
	return current, nil
}

// ProjectsMoving lists the projects a Helm run is on or is about to start: one
// coming up or going away, and one behind on something the platform sets. The
// upgrade waits for this to be empty before it replaces the platform, because a
// Helm run it interrupts is left pending.
func (s *Store) ProjectsMoving(ctx context.Context) ([]string, error) {
	rows, err := s.pool.Query(ctx,
		`select ref from projects p
		 where status in ($1, $2, $3)
		    or (status = $4 and (auth_applied_revision < auth_revision
		        or smtp_applied_revision < smtp_revision
		        or platform_applied_revision < (select revision from platform_revision)))
		 order by ref`,
		ProjectCreating, ProjectDeleting, ProjectUpgrading, ProjectHealthy)
	if err != nil {
		return nil, fmt.Errorf("list the projects that are moving: %w", err)
	}
	defer rows.Close()

	var refs []string
	for rows.Next() {
		var ref string
		if err := rows.Scan(&ref); err != nil {
			return nil, fmt.Errorf("list the projects that are moving: %w", err)
		}
		refs = append(refs, ref)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list the projects that are moving: %w", err)
	}
	return refs, nil
}

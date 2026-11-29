package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// ErrNoFinalCopy is a removal that must keep a final copy of the database and
// has not closed it yet: the stack's rows stay until it has.
var ErrNoFinalCopy = errors.New("store: the final copy of the backend is not closed")

// BackendRemoval is a removal of a project's backend that is under way.
type BackendRemoval struct {
	Generation int
	// Copy says whether the removal keeps a final copy of the database, and
	// ClosedAt when that copy was closed and checked.
	Copy     bool
	ClosedAt *time.Time
}

// removableStatuses are the statuses a backend can be removed from. Only a
// backend that was healthy has data of its owner: one coming up or failed
// never served a request.
var removableStatuses = []ProjectStatus{ProjectCreating, ProjectHealthy, ProjectFailed}

// RemoveBackend moves a project with a backend to removing_backend, where the
// reconciler takes the stack down and the project stays. The removal keeps a
// final copy when the install backs up and the backend was healthy.
func (s *Store) RemoveBackend(ctx context.Context, actor Actor, ref string, backupsOn bool) (Project, BackendRemoval, error) {
	if err := actor.validate(); err != nil {
		return Project{}, BackendRemoval{}, err
	}
	ref = strings.TrimSpace(ref)

	var project Project
	var removal BackendRemoval
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := lockProject(ctx, tx, ref, &project); err != nil {
			return err
		}
		if err := requireMember(ctx, tx, actor, project.OrganizationID); err != nil {
			return err
		}
		removable := false
		for _, status := range removableStatuses {
			removable = removable || project.Status == status
		}
		if !removable {
			return fmt.Errorf("%w: %s is %s, its backend cannot be removed", ErrInvalidTransition, ref, project.Status)
		}

		previous := project.Status
		removal = BackendRemoval{Generation: project.BackendGeneration, Copy: backupsOn && previous == ProjectHealthy}
		if err := tx.QueryRow(ctx,
			`update projects set status = $2, backend_removal_copy = $3, backend_closed_at = null, updated_at = now()
			 where ref = $1
			 returning status, updated_at`,
			ref, ProjectRemovingBackend, removal.Copy).Scan(&project.Status, &project.UpdatedAt); err != nil {
			return describe(err)
		}
		return writeAudit(ctx, tx, auditEvent{
			actor:        actor,
			organization: &project.OrganizationID,
			projectRef:   &project.Ref,
			action:       "project.backend_removal_started",
			details: map[string]any{
				"generation": removal.Generation, "from": string(previous), "copy": removal.Copy,
			},
		})
	})
	if err != nil {
		return Project{}, BackendRemoval{}, err
	}
	return project, removal, nil
}

// BackendRemovalOf reads the removal a project in removing_backend is under.
func (s *Store) BackendRemovalOf(ctx context.Context, ref string) (BackendRemoval, error) {
	var removal BackendRemoval
	var status ProjectStatus
	var keep *bool
	err := s.pool.QueryRow(ctx,
		`select status, backend_generation, backend_removal_copy, backend_closed_at from projects where ref = $1`,
		strings.TrimSpace(ref)).Scan(&status, &removal.Generation, &keep, &removal.ClosedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return BackendRemoval{}, fmt.Errorf("%w: project %q", ErrNotFound, ref)
	}
	if err != nil {
		return BackendRemoval{}, fmt.Errorf("read the removal of %s: %w", ref, err)
	}
	if status != ProjectRemovingBackend {
		return BackendRemoval{}, fmt.Errorf("%w: %s is %s", ErrInvalidTransition, ref, status)
	}
	// A row without the column set is a removal no route started; it keeps a
	// copy rather than lose one.
	removal.Copy = keep == nil || *keep
	return removal, nil
}

// MarkBackendClosed records that the final copy of a backend being removed is
// closed and checked, with what the check found, before its stack goes.
func (s *Store) MarkBackendClosed(ctx context.Context, ref string, details map[string]any) error {
	ref = strings.TrimSpace(ref)
	return s.inTx(ctx, func(tx pgx.Tx) error {
		var project Project
		if err := lockProject(ctx, tx, ref, &project); err != nil {
			return err
		}
		if project.Status != ProjectRemovingBackend {
			return fmt.Errorf("%w: %s is %s", ErrInvalidTransition, ref, project.Status)
		}
		if _, err := tx.Exec(ctx, "update projects set backend_closed_at = now() where ref = $1", ref); err != nil {
			return describe(err)
		}
		recorded := map[string]any{"generation": project.BackendGeneration}
		for key, value := range details {
			recorded[key] = value
		}
		return writeAudit(ctx, tx, auditEvent{
			actor:        SystemActor,
			organization: &project.OrganizationID,
			projectRef:   &project.Ref,
			action:       "project.backend_closed",
			details:      recorded,
		})
	})
}

// FinishBackendRemoval drops the rows of a stack that is gone and leaves the
// project in no_backend: its sync token and its functions' code go, its site,
// domains, sign-in addresses and mail stay. A removal that keeps a copy is
// refused until the copy is closed.
func (s *Store) FinishBackendRemoval(ctx context.Context, ref string) (Project, error) {
	ref = strings.TrimSpace(ref)
	var project Project
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := lockProject(ctx, tx, ref, &project); err != nil {
			return err
		}
		if project.Status != ProjectRemovingBackend {
			return fmt.Errorf("%w: %s is %s", ErrInvalidTransition, ref, project.Status)
		}
		var keep *bool
		var closedAt *time.Time
		if err := tx.QueryRow(ctx, "select backend_removal_copy, backend_closed_at from projects where ref = $1", ref).
			Scan(&keep, &closedAt); err != nil {
			return describe(err)
		}
		keepsCopy := keep == nil || *keep
		if keepsCopy && closedAt == nil {
			return fmt.Errorf("%w: %s", ErrNoFinalCopy, ref)
		}

		if err := tx.QueryRow(ctx,
			`update projects set status = $2, backend_removal_copy = null, backend_closed_at = null, updated_at = now()
			 where ref = $1
			 returning status, updated_at`,
			ref, ProjectNoBackend).Scan(&project.Status, &project.UpdatedAt); err != nil {
			return describe(err)
		}
		if _, err := tx.Exec(ctx, "delete from project_sync_tokens where project_ref = $1", ref); err != nil {
			return fmt.Errorf("remove the sync token of %s: %w", ref, err)
		}
		// As a functions delete does: the slug and the version stay, the code goes.
		removed, err := tx.Exec(ctx,
			`update project_functions
			 set status = $2, deleted_at = now(), eszip = null, ezbr_sha256 = null, updated_at = now()
			 where project_ref = $1 and status = $3`,
			ref, FunctionRemoved, FunctionActive)
		if err != nil {
			return fmt.Errorf("remove the functions of %s: %w", ref, err)
		}
		if _, err := tx.Exec(ctx, "delete from function_files where project_ref = $1", ref); err != nil {
			return fmt.Errorf("remove the function files of %s: %w", ref, err)
		}
		return writeAudit(ctx, tx, auditEvent{
			actor:        SystemActor,
			organization: &project.OrganizationID,
			projectRef:   &project.Ref,
			action:       "project.backend_removed",
			details: map[string]any{
				"generation": project.BackendGeneration, "copy": keepsCopy, "functions_removed": removed.RowsAffected(),
			},
		})
	})
	if err != nil {
		return Project{}, err
	}
	return project, nil
}

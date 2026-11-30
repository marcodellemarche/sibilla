package store

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// A row waits in awaiting_restore for a restore into its own ref (decision
// 0028), and keeps its place in the organization's max_projects meanwhile.

// StackMissingFrom are the statuses whose row says a stack runs for it, which
// MarkAwaitingRestore takes a project from when the stack is not there.
var StackMissingFrom = []ProjectStatus{ProjectHealthy, ProjectUpgrading, ProjectCreating, ProjectRemovingBackend}

// MarkAwaitingRestore moves a project whose stack is missing from the cluster
// to awaiting_restore, so nothing waits for it or runs Helm on it. A removal
// that was under way is dropped with it: there is no stack left to copy.
func (s *Store) MarkAwaitingRestore(ctx context.Context, ref, reason string) (Project, error) {
	ref = strings.TrimSpace(ref)
	var project Project
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := lockProject(ctx, tx, ref, &project); err != nil {
			return err
		}
		if !slices.Contains(StackMissingFrom, project.Status) {
			return fmt.Errorf("%w: %s from %s to %s", ErrInvalidTransition, ref, project.Status, ProjectAwaitingRestore)
		}
		previous := project.Status
		if err := tx.QueryRow(ctx,
			`update projects set status = $2, backend_removal_copy = null, backend_closed_at = null, updated_at = now()
			 where ref = $1
			 returning status, updated_at`,
			ref, ProjectAwaitingRestore).Scan(&project.Status, &project.UpdatedAt); err != nil {
			return describe(err)
		}
		return writeAudit(ctx, tx, auditEvent{
			actor:        SystemActor,
			organization: &project.OrganizationID,
			projectRef:   &project.Ref,
			action:       "project.stack_missing",
			details:      map[string]any{"from": string(previous), "reason": reason},
		})
	})
	if err != nil {
		return Project{}, err
	}
	return project, nil
}

// AwaitRestore moves a project with no backend to awaiting_restore, for a
// restore into its ref, within the organization's max_projects. Nothing else
// can add a backend to it meanwhile.
func (s *Store) AwaitRestore(ctx context.Context, ref string) (Project, error) {
	return s.moveForRestore(ctx, ref, ProjectNoBackend, ProjectAwaitingRestore, "project.restore_started")
}

// CancelAwaitRestore puts back a project AwaitRestore moved, after a restore
// into it failed.
func (s *Store) CancelAwaitRestore(ctx context.Context, ref string) (Project, error) {
	return s.moveForRestore(ctx, ref, ProjectAwaitingRestore, ProjectNoBackend, "project.restore_abandoned")
}

func (s *Store) moveForRestore(ctx context.Context, ref string, from, to ProjectStatus, action string) (Project, error) {
	ref = strings.TrimSpace(ref)
	var project Project
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := lockProject(ctx, tx, ref, &project); err != nil {
			return err
		}
		if project.Status != from {
			return fmt.Errorf("%w: %s is %s, not %s", ErrInvalidTransition, ref, project.Status, from)
		}
		if to == ProjectAwaitingRestore {
			if err := requireBackendQuota(ctx, tx, project.OrganizationID); err != nil {
				return err
			}
		}
		if err := tx.QueryRow(ctx,
			`update projects set status = $2, updated_at = now() where ref = $1 returning status, updated_at`,
			ref, to).Scan(&project.Status, &project.UpdatedAt); err != nil {
			return describe(err)
		}
		return writeAudit(ctx, tx, auditEvent{
			actor:        SystemActor,
			organization: &project.OrganizationID,
			projectRef:   &project.Ref,
			action:       action,
			details:      map[string]any{"from": string(from)},
		})
	})
	if err != nil {
		return Project{}, err
	}
	return project, nil
}

// RestoreInto is what FinishRestoreInto records: the backend the restore
// installed, where its data came from, and the digest of the sync token its
// namespace holds.
type RestoreInto struct {
	Generation      int
	From            string
	SyncTokenDigest string
}

// FinishRestoreInto makes a project awaiting a restore creating once the
// restore installed its stack, at the current revisions, as AddBackend does.
func (s *Store) FinishRestoreInto(ctx context.Context, ref string, restored RestoreInto) (Project, error) {
	ref = strings.TrimSpace(ref)
	var project Project
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := lockProject(ctx, tx, ref, &project); err != nil {
			return err
		}
		if project.Status != ProjectAwaitingRestore {
			return fmt.Errorf("%w: %s is %s, not %s", ErrInvalidTransition, ref, project.Status, ProjectAwaitingRestore)
		}
		if restored.Generation <= project.BackendGeneration {
			return fmt.Errorf("%w: the restored backend of %s is generation %d, and it had %d", ErrInvalidInput, ref,
				restored.Generation, project.BackendGeneration)
		}
		if err := tx.QueryRow(ctx,
			`update projects set status = $2, backend_requested_at = now(), backend_generation = $3,
			     auth_applied_revision = auth_revision,
			     smtp_applied_revision = smtp_revision,
			     platform_applied_revision = (select revision from platform_revision),
			     updated_at = now()
			 where ref = $1
			 returning ref, organization_id, name, region, status, created_at, updated_at, deleted_at, backend_requested_at,
			     backend_generation`,
			ref, ProjectCreating, restored.Generation).
			Scan(&project.Ref, &project.OrganizationID, &project.Name, &project.Region,
				&project.Status, &project.CreatedAt, &project.UpdatedAt, &project.DeletedAt, &project.BackendRequestedAt,
				&project.BackendGeneration); err != nil {
			return describe(err)
		}
		if _, err := tx.Exec(ctx, "delete from project_sync_tokens where project_ref = $1", ref); err != nil {
			return fmt.Errorf("remove the sync token of %s: %w", ref, err)
		}
		if _, err := tx.Exec(ctx,
			"insert into project_sync_tokens (project_ref, token_sha256) values ($1, $2)",
			ref, restored.SyncTokenDigest); err != nil {
			return fmt.Errorf("write the sync token of %s: %w", ref, err)
		}
		return writeAudit(ctx, tx, auditEvent{
			actor:        SystemActor,
			organization: &project.OrganizationID,
			projectRef:   &project.Ref,
			action:       "project.restored",
			details:      map[string]any{"from": restored.From, "into": ref, "generation": restored.Generation},
		})
	})
	if err != nil {
		return Project{}, err
	}
	return project, nil
}

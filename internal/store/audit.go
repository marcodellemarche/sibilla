package store

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// AuditEvent is one recorded action, with who did it and what it touched.
type AuditEvent struct {
	ID             uuid.UUID
	At             time.Time
	ActorUserID    *uuid.UUID
	ActorTokenID   *uuid.UUID
	OrganizationID *uuid.UUID
	ProjectRef     *string
	Action         string
	Details        map[string]any
}

// RecordAudit writes one audit event for something the platform did outside
// its own tables, such as a change to a project's database or its secrets. The
// actor must belong to the project's organization.
func (s *Store) RecordAudit(ctx context.Context, actor Actor, organizationID uuid.UUID, projectRef, action string, details map[string]any) error {
	if err := actor.validate(); err != nil {
		return err
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		if err := requireMember(ctx, tx, actor, organizationID); err != nil {
			return err
		}
		return writeAudit(ctx, tx, auditEvent{
			actor:        actor,
			organization: &organizationID,
			projectRef:   &projectRef,
			action:       action,
			details:      details,
		})
	})
}

// AuditEventsForOrganization lists the audit log of an organization, newest
// first.
func (s *Store) AuditEventsForOrganization(ctx context.Context, organizationID uuid.UUID) ([]AuditEvent, error) {
	return s.auditEvents(ctx, "where organization_id = $1", organizationID)
}

// AllAuditEvents lists the whole audit log, newest first. Sign-in events carry
// no organization, so this is how they are read.
func (s *Store) AllAuditEvents(ctx context.Context) ([]AuditEvent, error) {
	return s.auditEvents(ctx, "")
}

func (s *Store) auditEvents(ctx context.Context, where string, args ...any) ([]AuditEvent, error) {
	rows, err := s.pool.Query(ctx,
		`select id, at, actor_user_id, actor_token_id, organization_id, project_ref, action, details
		 from audit_events `+where+`
		 order by at desc, id desc`, args...)
	if err != nil {
		return nil, fmt.Errorf("list audit events: %w", err)
	}
	defer rows.Close()

	var events []AuditEvent
	for rows.Next() {
		var e AuditEvent
		if err := rows.Scan(&e.ID, &e.At, &e.ActorUserID, &e.ActorTokenID, &e.OrganizationID,
			&e.ProjectRef, &e.Action, &e.Details); err != nil {
			return nil, fmt.Errorf("list audit events: %w", err)
		}
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list audit events: %w", err)
	}
	return events, nil
}

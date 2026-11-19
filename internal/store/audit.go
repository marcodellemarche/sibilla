package store

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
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

// AuditEventsForOrganization lists the audit log of an organization, newest
// first.
func (s *Store) AuditEventsForOrganization(ctx context.Context, organizationID uuid.UUID) ([]AuditEvent, error) {
	rows, err := s.pool.Query(ctx,
		`select id, at, actor_user_id, actor_token_id, organization_id, project_ref, action, details
		 from audit_events where organization_id = $1
		 order by at desc, id desc`, organizationID)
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

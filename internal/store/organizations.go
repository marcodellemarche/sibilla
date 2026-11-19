package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Role is what a user may do inside an organization.
type Role string

const (
	RoleOwner  Role = "owner"
	RoleMember Role = "member"
)

// Organization is a tenant: a set of projects with a quota and its members.
type Organization struct {
	ID          uuid.UUID
	Slug        string
	Name        string
	MaxProjects int
	CreatedAt   time.Time
}

// OrganizationMembership is an organization as one user sees it.
type OrganizationMembership struct {
	Organization
	Role Role
}

// CreateOrganizationParams is what CreateOrganization needs.
type CreateOrganizationParams struct {
	Slug        string
	Name        string
	OwnerID     uuid.UUID
	MaxProjects int
}

// CreateOrganization creates an organization with its owner and its quota. The
// owner becomes a member with the owner role.
func (s *Store) CreateOrganization(ctx context.Context, actor Actor, params CreateOrganizationParams) (Organization, error) {
	if err := actor.validate(); err != nil {
		return Organization{}, err
	}
	params.Slug = strings.TrimSpace(params.Slug)
	params.Name = strings.TrimSpace(params.Name)
	if params.MaxProjects < 0 {
		return Organization{}, fmt.Errorf("%w: max_projects %d", ErrInvalidInput, params.MaxProjects)
	}
	if params.OwnerID == uuid.Nil {
		return Organization{}, fmt.Errorf("%w: an organization needs an owner", ErrInvalidInput)
	}

	var org Organization
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx,
			`insert into organizations (slug, name) values ($1, $2) returning id, slug, name, created_at`,
			params.Slug, params.Name).Scan(&org.ID, &org.Slug, &org.Name, &org.CreatedAt); err != nil {
			return describe(err)
		}
		org.MaxProjects = params.MaxProjects
		if _, err := tx.Exec(ctx,
			"insert into organization_quotas (organization_id, max_projects) values ($1, $2)",
			org.ID, org.MaxProjects); err != nil {
			return describe(err)
		}
		if _, err := tx.Exec(ctx,
			"insert into organization_members (organization_id, user_id, role) values ($1, $2, $3)",
			org.ID, params.OwnerID, RoleOwner); err != nil {
			return describe(err)
		}
		return writeAudit(ctx, tx, auditEvent{
			actor:        actor,
			organization: &org.ID,
			action:       "organization.created",
			details:      map[string]any{"slug": org.Slug, "owner_id": params.OwnerID.String(), "max_projects": org.MaxProjects},
		})
	})
	if err != nil {
		return Organization{}, err
	}
	return org, nil
}

// OrganizationsForUser lists the organizations a user belongs to, oldest first.
func (s *Store) OrganizationsForUser(ctx context.Context, userID uuid.UUID) ([]OrganizationMembership, error) {
	rows, err := s.pool.Query(ctx,
		`select o.id, o.slug, o.name, o.created_at, q.max_projects, m.role
		 from organization_members m
		 join organizations o on o.id = m.organization_id
		 join organization_quotas q on q.organization_id = o.id
		 where m.user_id = $1
		 order by o.created_at, o.slug`, userID)
	if err != nil {
		return nil, fmt.Errorf("list organizations for user: %w", err)
	}
	defer rows.Close()

	var memberships []OrganizationMembership
	for rows.Next() {
		var m OrganizationMembership
		if err := rows.Scan(&m.ID, &m.Slug, &m.Name, &m.CreatedAt, &m.MaxProjects, &m.Role); err != nil {
			return nil, fmt.Errorf("list organizations for user: %w", err)
		}
		memberships = append(memberships, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list organizations for user: %w", err)
	}
	return memberships, nil
}

// OrganizationBySlug finds an organization by its slug.
func (s *Store) OrganizationBySlug(ctx context.Context, slug string) (Organization, error) {
	var org Organization
	err := s.pool.QueryRow(ctx,
		`select o.id, o.slug, o.name, o.created_at, q.max_projects
		 from organizations o join organization_quotas q on q.organization_id = o.id
		 where o.slug = $1`, strings.TrimSpace(slug)).
		Scan(&org.ID, &org.Slug, &org.Name, &org.CreatedAt, &org.MaxProjects)
	if errors.Is(err, pgx.ErrNoRows) {
		return Organization{}, fmt.Errorf("%w: organization %q", ErrNotFound, slug)
	}
	if err != nil {
		return Organization{}, fmt.Errorf("find organization by slug: %w", err)
	}
	return org, nil
}

// OrganizationByID finds an organization by its id.
func (s *Store) OrganizationByID(ctx context.Context, id uuid.UUID) (Organization, error) {
	var org Organization
	err := s.pool.QueryRow(ctx,
		`select o.id, o.slug, o.name, o.created_at, q.max_projects
		 from organizations o join organization_quotas q on q.organization_id = o.id
		 where o.id = $1`, id).
		Scan(&org.ID, &org.Slug, &org.Name, &org.CreatedAt, &org.MaxProjects)
	if errors.Is(err, pgx.ErrNoRows) {
		return Organization{}, fmt.Errorf("%w: organization %s", ErrNotFound, id)
	}
	if err != nil {
		return Organization{}, fmt.Errorf("find organization by id: %w", err)
	}
	return org, nil
}

// OrganizationBySlugOrID resolves the organization a client names, by slug or
// by the uuid the API accepts as an id.
func (s *Store) OrganizationBySlugOrID(ctx context.Context, value string) (Organization, error) {
	value = strings.TrimSpace(value)
	if id, err := uuid.Parse(value); err == nil {
		org, err := s.OrganizationByID(ctx, id)
		if err == nil || !errors.Is(err, ErrNotFound) {
			return org, err
		}
	}
	return s.OrganizationBySlug(ctx, value)
}

// UserIsMember reports whether a user belongs to an organization.
func (s *Store) UserIsMember(ctx context.Context, organizationID, userID uuid.UUID) (bool, error) {
	var member bool
	err := s.pool.QueryRow(ctx,
		"select exists (select 1 from organization_members where organization_id = $1 and user_id = $2)",
		organizationID, userID).Scan(&member)
	if err != nil {
		return false, fmt.Errorf("check organization membership: %w", err)
	}
	return member, nil
}

// AddOrganizationMember adds a user to an organization with a role.
func (s *Store) AddOrganizationMember(ctx context.Context, actor Actor, organizationID, userID uuid.UUID, role Role) error {
	if err := actor.validate(); err != nil {
		return err
	}
	if role != RoleOwner && role != RoleMember {
		return fmt.Errorf("%w: role %q", ErrInvalidInput, role)
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			"insert into organization_members (organization_id, user_id, role) values ($1, $2, $3)",
			organizationID, userID, role); err != nil {
			return describe(err)
		}
		return writeAudit(ctx, tx, auditEvent{
			actor:        actor,
			organization: &organizationID,
			action:       "organization.member_added",
			details:      map[string]any{"user_id": userID.String(), "role": string(role)},
		})
	})
}

// isMember reports whether the user belongs to the organization.
func isMember(ctx context.Context, tx pgx.Tx, organizationID, userID uuid.UUID) (bool, error) {
	var member bool
	err := tx.QueryRow(ctx,
		"select exists (select 1 from organization_members where organization_id = $1 and user_id = $2)",
		organizationID, userID).Scan(&member)
	if err != nil {
		return false, fmt.Errorf("check organization membership: %w", err)
	}
	return member, nil
}

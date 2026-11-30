package store

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ProjectStatus is where a project is in its life. The Management API maps
// these to its own status values; the store keeps ours.
type ProjectStatus string

const (
	ProjectCreating  ProjectStatus = "creating"
	ProjectHealthy   ProjectStatus = "healthy"
	ProjectFailed    ProjectStatus = "failed"
	ProjectUpgrading ProjectStatus = "upgrading"
	ProjectDeleting  ProjectStatus = "deleting"
	ProjectDeleted   ProjectStatus = "deleted"
	// A project with no backend is live and has nothing in the cluster; one
	// removing its backend is having its stack taken down and stays.
	ProjectNoBackend       ProjectStatus = "no_backend"
	ProjectRemovingBackend ProjectStatus = "removing_backend"
	// A project awaiting a restore should have a stack and has none, as after
	// its platform's database was restored on a new server: its backend comes
	// back only through a restore into its ref.
	ProjectAwaitingRestore ProjectStatus = "awaiting_restore"
)

// allowedTransitions is the lifecycle of docs/spec/projects.md. A deleted
// project goes nowhere.
var allowedTransitions = map[ProjectStatus][]ProjectStatus{
	ProjectCreating:  {ProjectHealthy, ProjectFailed, ProjectDeleting},
	ProjectHealthy:   {ProjectUpgrading, ProjectDeleting},
	ProjectUpgrading: {ProjectHealthy, ProjectFailed, ProjectDeleting},
	ProjectFailed:    {ProjectDeleting},
	// no_backend to creating is AddBackend's alone, which starts the row over.
	ProjectNoBackend:       {ProjectDeleting},
	ProjectRemovingBackend: {ProjectNoBackend, ProjectDeleting},
	// Into and out of awaiting_restore otherwise only through internal/store/restore.go.
	ProjectAwaitingRestore: {ProjectDeleting},
	ProjectDeleting:        {},
	ProjectDeleted:         {},
}

// HasBackend says whether a project in this status has, or is getting, a
// stack in the cluster that its backend routes can reach for.
func (s ProjectStatus) HasBackend() bool {
	return s != ProjectNoBackend && s != ProjectRemovingBackend && s != ProjectAwaitingRestore
}

// GoingAway says whether the project itself is being deleted or is gone.
func (s ProjectStatus) GoingAway() bool {
	return s == ProjectDeleting || s == ProjectDeleted
}

// Project is one instance of the stack, owned by an organization.
type Project struct {
	Ref            string
	OrganizationID uuid.UUID
	Name           string
	Region         string
	Status         ProjectStatus
	CreatedAt      time.Time
	UpdatedAt      time.Time
	DeletedAt      *time.Time
	// BackendRequestedAt is when a backend was last added to a project created
	// without one: its create deadline counts from here, not from CreatedAt.
	BackendRequestedAt *time.Time
	// BackendGeneration counts the backends the project has had: 0 before its
	// first, and the one it has or last had after that. Each one backs up to an
	// archive of its own.
	BackendGeneration int
}

// CreateProjectParams is what CreateProject needs.
type CreateProjectParams struct {
	OrganizationID uuid.UUID
	Name           string
	Region         string
	// Ref and RestoredFrom are a restored project's: its ref, drawn before
	// its namespace was filled, and the project and point it came from.
	Ref          string
	RestoredFrom string
	// NoBackend makes a project that is only a site: it rests in no_backend
	// and does not count against max_projects, which counts backends.
	NoBackend bool
}

// A project ref is exactly 20 lowercase letters, the shape the CLI checks before
// it sends anything.
const (
	refLength  = 20
	refRetries = 5
)

// CreateProject creates a project in an organization, provided the user belongs
// to it and, for a project with a backend, the organization runs fewer
// backends than its max_projects.
func (s *Store) CreateProject(ctx context.Context, actor Actor, params CreateProjectParams) (Project, error) {
	if err := actor.validate(); err != nil {
		return Project{}, err
	}
	params.Name = strings.TrimSpace(params.Name)
	params.Region = strings.TrimSpace(params.Region)
	if params.Name == "" || len(params.Name) > 200 {
		return Project{}, fmt.Errorf("%w: project name %q", ErrInvalidInput, params.Name)
	}
	if params.Region == "" || len(params.Region) > 100 {
		return Project{}, fmt.Errorf("%w: project region %q", ErrInvalidInput, params.Region)
	}
	var project Project
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := requireMember(ctx, tx, actor, params.OrganizationID); err != nil {
			return err
		}

		status := ProjectCreating
		if params.NoBackend {
			status = ProjectNoBackend
		} else if err := requireBackendQuota(ctx, tx, params.OrganizationID); err != nil {
			return err
		}

		for attempt := 0; ; attempt++ {
			ref, err := newProjectRef()
			if err != nil {
				return err
			}
			if params.Ref != "" {
				ref, attempt = params.Ref, refRetries-1
			}
			// The platform's revision is the platform's, not the project's: a
			// project made now is installed with what the platform renders now,
			// so it is not behind it from its first second.
			err = tx.QueryRow(ctx,
				`insert into projects (ref, organization_id, name, region, status, platform_applied_revision, backend_generation)
				 values ($1, $2, $3, $4, $5, (select revision from platform_revision), case when $5 = 'no_backend' then 0 else 1 end)
				 returning ref, organization_id, name, region, status, created_at, updated_at, deleted_at, backend_requested_at, backend_generation`,
				ref, params.OrganizationID, params.Name, params.Region, status).
				Scan(&project.Ref, &project.OrganizationID, &project.Name, &project.Region,
					&project.Status, &project.CreatedAt, &project.UpdatedAt, &project.DeletedAt, &project.BackendRequestedAt, &project.BackendGeneration)
			if err == nil {
				break
			}
			if !errors.Is(describe(err), ErrAlreadyExists) || attempt == refRetries-1 {
				return describe(err)
			}
			// The ref is taken: draw another one.
		}

		event := auditEvent{
			actor:        actor,
			organization: &params.OrganizationID,
			projectRef:   &project.Ref,
			action:       "project.created",
			details:      map[string]any{"name": project.Name, "region": project.Region, "backend": !params.NoBackend},
		}
		if params.RestoredFrom != "" {
			event.action = "project.restored"
			event.details["from"] = params.RestoredFrom
		}
		return writeAudit(ctx, tx, event)
	})
	if err != nil {
		return Project{}, err
	}
	return project, nil
}

// requireBackendQuota refuses one more backend in an organization at its
// max_projects. A project with no backend runs none and is not counted; one
// removing its backend still runs it and is.
func requireBackendQuota(ctx context.Context, tx pgx.Tx, organizationID uuid.UUID) error {
	// The row lock serialises every create in this organization, so two of
	// them cannot both read a count below the quota.
	var maxProjects int
	err := tx.QueryRow(ctx,
		"select max_projects from organization_quotas where organization_id = $1 for update",
		organizationID).Scan(&maxProjects)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%w: quota of organization %s", ErrNotFound, organizationID)
	}
	if err != nil {
		return fmt.Errorf("read the organization quota: %w", err)
	}

	var backends int
	if err := tx.QueryRow(ctx,
		"select count(*) from projects where organization_id = $1 and deleted_at is null and status <> $2",
		organizationID, ProjectNoBackend).Scan(&backends); err != nil {
		return fmt.Errorf("count the organization backends: %w", err)
	}
	if backends >= maxProjects {
		return fmt.Errorf("%w: organization %s has %d of %d backends",
			ErrQuotaExceeded, organizationID, backends, maxProjects)
	}
	return nil
}

// newProjectRef draws a random ref of 20 lowercase letters.
func newProjectRef() (string, error) {
	const alphabet = "abcdefghijklmnopqrstuvwxyz"
	// 20 letters fit in 20 bytes; rejection sampling keeps the distribution even
	// without pulling more than needed.
	buf := make([]byte, refLength*2)
	ref := make([]byte, 0, refLength)
	for len(ref) < refLength {
		if _, err := rand.Read(buf); err != nil {
			return "", fmt.Errorf("generate a project ref: %w", err)
		}
		for _, b := range buf {
			// 26 letters out of 256: keep the bytes that map evenly.
			if b >= 234 {
				continue
			}
			ref = append(ref, alphabet[int(b)%len(alphabet)])
			if len(ref) == refLength {
				break
			}
		}
	}
	return string(ref), nil
}

// ProjectByRef finds a project by its ref, deleted ones included.
func (s *Store) ProjectByRef(ctx context.Context, ref string) (Project, error) {
	var project Project
	err := s.pool.QueryRow(ctx,
		`select ref, organization_id, name, region, status, created_at, updated_at, deleted_at, backend_requested_at, backend_generation
		 from projects where ref = $1`, strings.TrimSpace(ref)).
		Scan(&project.Ref, &project.OrganizationID, &project.Name, &project.Region,
			&project.Status, &project.CreatedAt, &project.UpdatedAt, &project.DeletedAt, &project.BackendRequestedAt, &project.BackendGeneration)
	if errors.Is(err, pgx.ErrNoRows) {
		return Project{}, fmt.Errorf("%w: project %q", ErrNotFound, ref)
	}
	if err != nil {
		return Project{}, fmt.Errorf("find project by ref: %w", err)
	}
	return project, nil
}

// ProjectsByStatus lists every project in one of the given statuses, oldest
// first: what the reconciler works through.
func (s *Store) ProjectsByStatus(ctx context.Context, statuses ...ProjectStatus) ([]Project, error) {
	if len(statuses) == 0 {
		return nil, nil
	}
	wanted := make([]string, len(statuses))
	for i, status := range statuses {
		wanted[i] = string(status)
	}
	rows, err := s.pool.Query(ctx,
		`select ref, organization_id, name, region, status, created_at, updated_at, deleted_at, backend_requested_at, backend_generation
		 from projects where status = any($1::text[])
		 order by created_at, ref`, wanted)
	if err != nil {
		return nil, fmt.Errorf("list projects by status: %w", err)
	}
	defer rows.Close()

	var projects []Project
	for rows.Next() {
		var p Project
		if err := rows.Scan(&p.Ref, &p.OrganizationID, &p.Name, &p.Region, &p.Status,
			&p.CreatedAt, &p.UpdatedAt, &p.DeletedAt, &p.BackendRequestedAt, &p.BackendGeneration); err != nil {
			return nil, fmt.Errorf("list projects by status: %w", err)
		}
		projects = append(projects, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list projects by status: %w", err)
	}
	return projects, nil
}

// ProjectsForUser lists the projects of every organization the user belongs to,
// deleted ones left out, newest first.
func (s *Store) ProjectsForUser(ctx context.Context, userID uuid.UUID) ([]Project, error) {
	rows, err := s.pool.Query(ctx,
		`select p.ref, p.organization_id, p.name, p.region, p.status, p.created_at, p.updated_at, p.deleted_at, p.backend_requested_at, p.backend_generation
		 from projects p
		 join organization_members m on m.organization_id = p.organization_id
		 where m.user_id = $1 and p.deleted_at is null
		 order by p.created_at desc, p.ref`, userID)
	if err != nil {
		return nil, fmt.Errorf("list projects for user: %w", err)
	}
	defer rows.Close()

	var projects []Project
	for rows.Next() {
		var p Project
		if err := rows.Scan(&p.Ref, &p.OrganizationID, &p.Name, &p.Region, &p.Status,
			&p.CreatedAt, &p.UpdatedAt, &p.DeletedAt, &p.BackendRequestedAt, &p.BackendGeneration); err != nil {
			return nil, fmt.Errorf("list projects for user: %w", err)
		}
		projects = append(projects, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list projects for user: %w", err)
	}
	return projects, nil
}

// SetProjectStatus moves a project to status, refusing a step the lifecycle
// does not have. The actor must belong to the project's organization.
func (s *Store) SetProjectStatus(ctx context.Context, actor Actor, ref string, status ProjectStatus) (Project, error) {
	return s.SetProjectStatusWithReason(ctx, actor, ref, status, "")
}

// SetProjectStatusWithReason is SetProjectStatus with a reason recorded in the
// audit event: the reconciler says why it moved a project, not only where to.
func (s *Store) SetProjectStatusWithReason(ctx context.Context, actor Actor, ref string, status ProjectStatus, reason string) (Project, error) {
	if err := actor.validate(); err != nil {
		return Project{}, err
	}
	ref = strings.TrimSpace(ref)

	var project Project
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := lockProject(ctx, tx, ref, &project); err != nil {
			return err
		}
		if err := requireMember(ctx, tx, actor, project.OrganizationID); err != nil {
			return err
		}
		// Nothing reaches deleted this way: a deleted project also has its
		// deleted_at set, and only MarkProjectDeleted does both.
		if !canTransition(project.Status, status) {
			return fmt.Errorf("%w: %s from %s to %s", ErrInvalidTransition, ref, project.Status, status)
		}

		previous := project.Status
		if err := tx.QueryRow(ctx,
			`update projects set status = $2, updated_at = now() where ref = $1
			 returning ref, organization_id, name, region, status, created_at, updated_at, deleted_at, backend_requested_at, backend_generation`,
			ref, status).
			Scan(&project.Ref, &project.OrganizationID, &project.Name, &project.Region,
				&project.Status, &project.CreatedAt, &project.UpdatedAt, &project.DeletedAt, &project.BackendRequestedAt, &project.BackendGeneration); err != nil {
			return describe(err)
		}

		details := map[string]any{"from": string(previous), "to": string(status)}
		if reason != "" {
			details["reason"] = reason
		}
		return writeAudit(ctx, tx, auditEvent{
			actor:        actor,
			organization: &project.OrganizationID,
			projectRef:   &project.Ref,
			action:       "project.status_changed",
			details:      details,
		})
	})
	if err != nil {
		return Project{}, err
	}
	return project, nil
}

// MarkProjectDeleted keeps the row and frees the organization's quota. The ref
// stays taken: a new project never inherits an old one.
func (s *Store) MarkProjectDeleted(ctx context.Context, actor Actor, ref string) (Project, error) {
	if err := actor.validate(); err != nil {
		return Project{}, err
	}
	ref = strings.TrimSpace(ref)

	var project Project
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := lockProject(ctx, tx, ref, &project); err != nil {
			return err
		}
		if err := requireMember(ctx, tx, actor, project.OrganizationID); err != nil {
			return err
		}
		// deleting is where the engine removes the namespace; jumping there from
		// any other status would leave a project gone from the platform and
		// running in the cluster.
		if project.Status != ProjectDeleting {
			return fmt.Errorf("%w: %s from %s to deleted", ErrInvalidTransition, ref, project.Status)
		}

		previous := project.Status
		if err := tx.QueryRow(ctx,
			`update projects set status = $2, deleted_at = now(), updated_at = now() where ref = $1
			 returning ref, organization_id, name, region, status, created_at, updated_at, deleted_at, backend_requested_at, backend_generation`,
			ref, ProjectDeleted).
			Scan(&project.Ref, &project.OrganizationID, &project.Name, &project.Region,
				&project.Status, &project.CreatedAt, &project.UpdatedAt, &project.DeletedAt, &project.BackendRequestedAt, &project.BackendGeneration); err != nil {
			return describe(err)
		}

		// A deleted project serves nothing, and its site's bodies are the
		// largest thing the platform holds: they go with it.
		for _, table := range []string{"site_domains", "project_sites", "site_files", "site_deploys", "site_bodies"} {
			if _, err := tx.Exec(ctx, "delete from "+table+" where project_ref = $1", ref); err != nil {
				return fmt.Errorf("remove the site of %s: %w", ref, err)
			}
		}
		if _, err := tx.Exec(ctx, "delete from project_mail where project_ref = $1", ref); err != nil {
			return fmt.Errorf("remove the mail settings of %s: %w", ref, err)
		}

		return writeAudit(ctx, tx, auditEvent{
			actor:        actor,
			organization: &project.OrganizationID,
			projectRef:   &project.Ref,
			action:       "project.deleted",
			details:      map[string]any{"from": string(previous)},
		})
	})
	if err != nil {
		return Project{}, err
	}
	return project, nil
}

// AddBackend moves a project with no backend to creating, where the reconciler
// installs its stack as for a new project, within the organization's quota.
func (s *Store) AddBackend(ctx context.Context, actor Actor, ref string) (Project, error) {
	if err := actor.validate(); err != nil {
		return Project{}, err
	}
	ref = strings.TrimSpace(ref)

	var project Project
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := lockProject(ctx, tx, ref, &project); err != nil {
			return err
		}
		if err := requireMember(ctx, tx, actor, project.OrganizationID); err != nil {
			return err
		}
		if project.Status != ProjectNoBackend {
			return fmt.Errorf("%w: %s is %s, not %s", ErrInvalidTransition, ref, project.Status, ProjectNoBackend)
		}
		if err := requireBackendQuota(ctx, tx, project.OrganizationID); err != nil {
			return err
		}

		// The install renders every setting, so the row starts at the current
		// revisions, as a new project does.
		if err := tx.QueryRow(ctx,
			`update projects set status = $2, backend_requested_at = now(),
			     backend_generation = backend_generation + 1,
			     auth_applied_revision = auth_revision,
			     smtp_applied_revision = smtp_revision,
			     platform_applied_revision = (select revision from platform_revision),
			     updated_at = now()
			 where ref = $1
			 returning ref, organization_id, name, region, status, created_at, updated_at, deleted_at, backend_requested_at,
			     backend_generation`,
			ref, ProjectCreating).
			Scan(&project.Ref, &project.OrganizationID, &project.Name, &project.Region,
				&project.Status, &project.CreatedAt, &project.UpdatedAt, &project.DeletedAt, &project.BackendRequestedAt,
				&project.BackendGeneration); err != nil {
			return describe(err)
		}
		// EnsureSyncToken keeps a row it finds, and the new namespace's Secret
		// gets a new token.
		if _, err := tx.Exec(ctx, "delete from project_sync_tokens where project_ref = $1", ref); err != nil {
			return fmt.Errorf("remove the sync token of %s: %w", ref, err)
		}

		return writeAudit(ctx, tx, auditEvent{
			actor:        actor,
			organization: &project.OrganizationID,
			projectRef:   &project.Ref,
			action:       "project.backend_added",
			details:      map[string]any{"generation": project.BackendGeneration},
		})
	})
	if err != nil {
		return Project{}, err
	}
	return project, nil
}

// lockProject reads a project and holds its row for the rest of the transaction,
// so two changes to it queue instead of interleaving.
func lockProject(ctx context.Context, tx pgx.Tx, ref string, project *Project) error {
	err := tx.QueryRow(ctx,
		`select ref, organization_id, name, region, status, created_at, updated_at, deleted_at, backend_requested_at, backend_generation
		 from projects where ref = $1 for update`, ref).
		Scan(&project.Ref, &project.OrganizationID, &project.Name, &project.Region,
			&project.Status, &project.CreatedAt, &project.UpdatedAt, &project.DeletedAt, &project.BackendRequestedAt, &project.BackendGeneration)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%w: project %q", ErrNotFound, ref)
	}
	if err != nil {
		return fmt.Errorf("read project %s: %w", ref, err)
	}
	return nil
}

// requireMember refuses a user that does not belong to the organization. The
// system actor is not a user and passes.
func requireMember(ctx context.Context, tx pgx.Tx, actor Actor, organizationID uuid.UUID) error {
	if actor.System {
		return nil
	}
	member, err := isMember(ctx, tx, organizationID, actor.UserID)
	if err != nil {
		return err
	}
	if !member {
		return fmt.Errorf("%w: organization %s", ErrNotMember, organizationID)
	}
	return nil
}

func canTransition(from, to ProjectStatus) bool {
	for _, allowed := range allowedTransitions[from] {
		if allowed == to {
			return true
		}
	}
	return false
}

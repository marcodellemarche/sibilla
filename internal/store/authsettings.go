package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// ProjectAuthSettingsParams is what a project's owner sets: where a sign-in
// lands by default, and which other origins may finish it, comma-separated.
// An empty list is a real setting (only the site URL may finish a sign-in).
type ProjectAuthSettingsParams struct {
	SiteURL      string
	URIAllowList string
}

// ProjectAuthSettings is what a project has and where the cluster is with it:
// Revision grows on every change, AppliedRevision is the one the cluster last
// got. A project whose owner set nothing has neither value stored.
type ProjectAuthSettings struct {
	SiteURL         *string
	URIAllowList    *string
	Revision        int
	AppliedRevision int
}

// Pending says whether the cluster still has an older revision than the one
// the owner asked for.
func (s ProjectAuthSettings) Pending() bool { return s.AppliedRevision < s.Revision }

const authSettingsColumns = `auth_site_url, auth_uri_allow_list, auth_revision, auth_applied_revision`

func scanAuthSettings(row pgx.Row) (ProjectAuthSettings, error) {
	var settings ProjectAuthSettings
	err := row.Scan(&settings.SiteURL, &settings.URIAllowList, &settings.Revision, &settings.AppliedRevision)
	return settings, err
}

// ProjectAuthSettings reads a project's auth URL settings.
func (s *Store) ProjectAuthSettings(ctx context.Context, ref string) (ProjectAuthSettings, error) {
	settings, err := scanAuthSettings(s.pool.QueryRow(ctx,
		`select `+authSettingsColumns+` from projects where ref = $1`, strings.TrimSpace(ref)))
	if errors.Is(err, pgx.ErrNoRows) {
		return ProjectAuthSettings{}, fmt.Errorf("%w: project %q", ErrNotFound, ref)
	}
	if err != nil {
		return ProjectAuthSettings{}, fmt.Errorf("read the auth settings of %s: %w", ref, err)
	}
	return settings, nil
}

// SetProjectAuthSettings stores new settings and bumps the revision, in the
// transaction of its audit event. The event names the fields that changed,
// never their values: a redirect list says which origins a project trusts.
func (s *Store) SetProjectAuthSettings(ctx context.Context, actor Actor, ref string, params ProjectAuthSettingsParams) (ProjectAuthSettings, error) {
	if err := actor.validate(); err != nil {
		return ProjectAuthSettings{}, err
	}
	params.SiteURL = strings.TrimSpace(params.SiteURL)
	if params.SiteURL == "" {
		return ProjectAuthSettings{}, fmt.Errorf("%w: site_url cannot be empty", ErrInvalidInput)
	}
	ref = strings.TrimSpace(ref)

	var project Project
	var settings ProjectAuthSettings
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := lockProject(ctx, tx, ref, &project); err != nil {
			return err
		}
		if err := requireMember(ctx, tx, actor, project.OrganizationID); err != nil {
			return err
		}

		previous, err := scanAuthSettings(tx.QueryRow(ctx,
			`select `+authSettingsColumns+` from projects where ref = $1`, ref))
		if err != nil {
			return describe(err)
		}

		settings, err = scanAuthSettings(tx.QueryRow(ctx,
			`update projects
			 set auth_site_url = $2, auth_uri_allow_list = $3,
			     auth_revision = auth_revision + 1, updated_at = now()
			 where ref = $1
			 returning `+authSettingsColumns,
			ref, params.SiteURL, params.URIAllowList))
		if err != nil {
			return describe(err)
		}

		var changed []string
		if !sameOptional(previous.SiteURL, settings.SiteURL) {
			changed = append(changed, "site_url")
		}
		if !sameOptional(previous.URIAllowList, settings.URIAllowList) {
			changed = append(changed, "uri_allow_list")
		}
		return writeAudit(ctx, tx, auditEvent{
			actor:        actor,
			organization: &project.OrganizationID,
			projectRef:   &project.Ref,
			action:       "project.auth_settings_changed",
			details:      map[string]any{"fields": changed, "revision": settings.Revision},
		})
	})
	if err != nil {
		return ProjectAuthSettings{}, err
	}
	return settings, nil
}

func sameOptional(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// ProjectsWithPendingAuthSettings lists the healthy projects whose cluster has
// an older auth revision than the one their owner asked for, oldest first.
func (s *Store) ProjectsWithPendingAuthSettings(ctx context.Context) ([]Project, error) {
	rows, err := s.pool.Query(ctx,
		`select ref, organization_id, name, region, status, created_at, updated_at, deleted_at
		 from projects
		 where status = $1 and auth_applied_revision < auth_revision
		 order by created_at, ref`, ProjectHealthy)
	if err != nil {
		return nil, fmt.Errorf("list the projects with pending auth settings: %w", err)
	}
	defer rows.Close()

	var projects []Project
	for rows.Next() {
		var p Project
		if err := rows.Scan(&p.Ref, &p.OrganizationID, &p.Name, &p.Region, &p.Status,
			&p.CreatedAt, &p.UpdatedAt, &p.DeletedAt); err != nil {
			return nil, fmt.Errorf("list the projects with pending auth settings: %w", err)
		}
		projects = append(projects, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list the projects with pending auth settings: %w", err)
	}
	return projects, nil
}

// MarkAuthSettingsApplied records that the cluster has revision. A revision
// that moved on while the change was applied stays pending: the row keeps the
// higher one.
func (s *Store) MarkAuthSettingsApplied(ctx context.Context, ref string, revision int) (ProjectAuthSettings, error) {
	settings, err := scanAuthSettings(s.pool.QueryRow(ctx,
		`update projects set auth_applied_revision = $2, updated_at = now()
		 where ref = $1 and auth_applied_revision < $2
		 returning `+authSettingsColumns,
		strings.TrimSpace(ref), revision))
	if errors.Is(err, pgx.ErrNoRows) {
		// Nothing to move: the row is already at this revision or past it.
		return s.ProjectAuthSettings(ctx, ref)
	}
	if err != nil {
		return ProjectAuthSettings{}, fmt.Errorf("mark the auth settings of %s applied: %w", ref, err)
	}
	return settings, nil
}

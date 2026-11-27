package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// SiteDomain is a host a project's site answers on besides its own
// <ref>.site.<domain>. The host is checked and lower-cased before it gets here.
type SiteDomain struct {
	Host       string
	ProjectRef string
	CreatedAt  time.Time
}

// SiteDomainLimit is how many domains one project may have.
const SiteDomainLimit = 5

// The refusals of adding a domain, each one a thing a person can be told.
var (
	// ErrDomainTaken is a host that is a domain of a project already, this one
	// or another.
	ErrDomainTaken = errors.New("store: the domain belongs to a project already")
	// ErrDomainLimit is a project that has SiteDomainLimit domains already.
	ErrDomainLimit = errors.New("store: the project has as many domains as it may")
)

// SiteDomains lists a project's domains, oldest first.
func (s *Store) SiteDomains(ctx context.Context, projectRef string) ([]SiteDomain, error) {
	return s.siteDomains(ctx,
		`select host, project_ref, created_at from site_domains
		 where project_ref = $1 order by created_at, host`, projectRef)
}

// ServedSiteDomains lists the domains of every project that is not going away,
// which is what the cluster has to route.
func (s *Store) ServedSiteDomains(ctx context.Context) ([]SiteDomain, error) {
	return s.siteDomains(ctx,
		`select d.host, d.project_ref, d.created_at
		 from site_domains d join projects p on p.ref = d.project_ref
		 where p.status not in ('deleting', 'deleted')
		 order by d.host`)
}

func (s *Store) siteDomains(ctx context.Context, query string, args ...any) ([]SiteDomain, error) {
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list the site domains: %w", err)
	}
	defer rows.Close()
	domains := []SiteDomain{}
	for rows.Next() {
		var d SiteDomain
		if err := rows.Scan(&d.Host, &d.ProjectRef, &d.CreatedAt); err != nil {
			return nil, fmt.Errorf("list the site domains: %w", err)
		}
		domains = append(domains, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list the site domains: %w", err)
	}
	return domains, nil
}

// AddSiteDomain gives a healthy project's site one more host. A host any
// project has already is ErrDomainTaken, and a project at SiteDomainLimit is
// ErrDomainLimit, both as a Refusal.
func (s *Store) AddSiteDomain(ctx context.Context, actor Actor, projectRef, host string) (SiteDomain, error) {
	if err := actor.validate(); err != nil {
		return SiteDomain{}, err
	}
	var domain SiteDomain
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var project Project
		if err := lockProject(ctx, tx, projectRef, &project); err != nil {
			return err
		}
		if err := requireMember(ctx, tx, actor, project.OrganizationID); err != nil {
			return err
		}
		if project.Status != ProjectHealthy {
			return fmt.Errorf("%w: %s is %s", ErrProjectNotHealthy, projectRef, project.Status)
		}

		var owner string
		err := tx.QueryRow(ctx, "select project_ref from site_domains where host = $1", host).Scan(&owner)
		switch {
		case err == nil && owner == projectRef:
			return refuse(ErrDomainTaken, "%s is a domain of this project already", host)
		case err == nil:
			return refuse(ErrDomainTaken, "%s is a domain of another project", host)
		case !errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("look for the domain %s: %w", host, err)
		}

		var count int
		if err := tx.QueryRow(ctx,
			"select count(*) from site_domains where project_ref = $1", projectRef).Scan(&count); err != nil {
			return fmt.Errorf("count the domains of %s: %w", projectRef, err)
		}
		if count >= SiteDomainLimit {
			return refuse(ErrDomainLimit, "a project has at most %d domains, and this one has them all", SiteDomainLimit)
		}

		err = tx.QueryRow(ctx,
			`insert into site_domains (host, project_ref, created_by) values ($1, $2, $3)
			 returning host, project_ref, created_at`,
			host, projectRef, actor.userID()).Scan(&domain.Host, &domain.ProjectRef, &domain.CreatedAt)
		if err != nil {
			// Two projects adding the same host at once: the other one won.
			if errors.Is(describe(err), ErrAlreadyExists) {
				return refuse(ErrDomainTaken, "%s is a domain of another project", host)
			}
			return describe(err)
		}
		return writeAudit(ctx, tx, auditEvent{
			actor:        actor,
			organization: &project.OrganizationID,
			projectRef:   &project.Ref,
			action:       "site.domain_added",
			details:      map[string]any{"host": host},
		})
	})
	if err != nil {
		return SiteDomain{}, err
	}
	return domain, nil
}

// RemoveSiteDomain takes a host away from a project. A host the project does
// not have is ErrNotFound. Any status but deleted may lose a domain: one
// that is stuck must still be able to let a host go.
func (s *Store) RemoveSiteDomain(ctx context.Context, actor Actor, projectRef, host string) error {
	if err := actor.validate(); err != nil {
		return err
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		var project Project
		if err := lockProject(ctx, tx, projectRef, &project); err != nil {
			return err
		}
		if err := requireMember(ctx, tx, actor, project.OrganizationID); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, "delete from site_domains where host = $1 and project_ref = $2", host, projectRef)
		if err != nil {
			return fmt.Errorf("remove the domain %s of %s: %w", host, projectRef, err)
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("%w: %s is not a domain of %s", ErrNotFound, host, projectRef)
		}
		return writeAudit(ctx, tx, auditEvent{
			actor:        actor,
			organization: &project.OrganizationID,
			projectRef:   &project.Ref,
			action:       "site.domain_removed",
			details:      map[string]any{"host": host},
		})
	})
}

// SiteDomainProject is the project whose site a custom host serves. A host no
// project has is ErrNotFound.
func (s *Store) SiteDomainProject(ctx context.Context, host string) (string, error) {
	var ref string
	err := s.pool.QueryRow(ctx, "select project_ref from site_domains where host = $1", host).Scan(&ref)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("%w: no project has the domain %s", ErrNotFound, host)
	}
	if err != nil {
		return "", fmt.Errorf("read the domain %s: %w", host, err)
	}
	return ref, nil
}

package store

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

// ImageDeployInput is what an image deploy stores: the reference as it was
// named, the same image pinned by digest, its port and its memory.
type ImageDeployInput struct {
	Image       string
	ImageDigest string
	Port        int
	MemoryMiB   int
}

// DeploySiteImage stores an image deploy as the project's pending deploy. The
// live pointer does not move: MarkAppReady moves it once the app is ready. A
// deploy that was still pending is replaced and fails with that reason.
func (s *Store) DeploySiteImage(ctx context.Context, actor Actor, projectRef string, input ImageDeployInput) (SiteDeploy, error) {
	if err := actor.validate(); err != nil {
		return SiteDeploy{}, err
	}
	if input.Image == "" || input.ImageDigest == "" || input.Port < 1 || input.MemoryMiB < 1 {
		return SiteDeploy{}, fmt.Errorf("%w: an image deploy needs an image, its digest, a port and its memory", ErrInvalidInput)
	}

	var deploy SiteDeploy
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var project Project
		if err := lockProject(ctx, tx, projectRef, &project); err != nil {
			return err
		}
		if err := requireMember(ctx, tx, actor, project.OrganizationID); err != nil {
			return err
		}
		if project.Status.GoingAway() {
			return fmt.Errorf("%w: %s is %s", ErrProjectGoingAway, projectRef, project.Status)
		}

		var number int
		if err := tx.QueryRow(ctx,
			"select coalesce(max(number), 0) + 1 from site_deploys where project_ref = $1",
			projectRef).Scan(&number); err != nil {
			return fmt.Errorf("draw the number of the next deploy of %s: %w", projectRef, err)
		}
		var err error
		deploy, err = scanSiteDeploy(tx.QueryRow(ctx,
			`insert into site_deploys (project_ref, number, created_by, files, bytes, kind, image, image_digest, port, memory_mib, state)
			 values ($1, $2, $3, 0, 0, $4, $5, $6, $7, $8, $9)
			 returning `+insertedDeployColumns,
			projectRef, number, actor.userID(), DeployImage, input.Image, input.ImageDigest, input.Port, input.MemoryMiB, DeployPending))
		if err != nil {
			return describe(err)
		}
		if err := cancelPending(ctx, tx, projectRef, number); err != nil {
			return err
		}
		if err := makePending(ctx, tx, projectRef, number); err != nil {
			return err
		}
		return writeAudit(ctx, tx, auditEvent{
			actor:        actor,
			organization: &project.OrganizationID,
			projectRef:   &projectRef,
			action:       "site.deployed",
			details: map[string]any{"number": number, "kind": DeployImage, "image": input.Image,
				"digest": input.ImageDigest, "port": input.Port, "memory_mib": input.MemoryMiB},
		})
	})
	if err != nil {
		return SiteDeploy{}, err
	}
	return deploy, nil
}

// SiteDeployByNumber reads one deploy of a project. A number the project does
// not have is ErrNotFound.
func (s *Store) SiteDeployByNumber(ctx context.Context, projectRef string, number int) (SiteDeploy, error) {
	deploy, err := scanSiteDeploy(s.pool.QueryRow(ctx,
		`select `+siteDeployColumns+`
		 from site_deploys d left join users u on u.id = d.created_by
		 where d.project_ref = $1 and d.number = $2`, projectRef, number))
	if errors.Is(err, pgx.ErrNoRows) {
		return SiteDeploy{}, fmt.Errorf("%w: deploy %d of %s", ErrNotFound, number, projectRef)
	}
	if err != nil {
		return SiteDeploy{}, fmt.Errorf("read deploy %d of %s: %w", number, projectRef, err)
	}
	return deploy, nil
}

// AppTarget is a project whose app has to run: the deploy it runs, which is the
// pending one while there is one and the live image deploy otherwise.
type AppTarget struct {
	Ref    string
	Deploy SiteDeploy
	// Pending says the deploy is waiting to go live, since PendingSince.
	Pending      bool
	PendingSince time.Time
}

// AppTargets lists every project that is not going away and has an app to run.
// A project missing from it has no app.
func (s *Store) AppTargets(ctx context.Context) ([]AppTarget, error) {
	rows, err := s.pool.Query(ctx,
		`select s.project_ref, s.pending_deploy is not null, coalesce(s.pending_since, now()), `+siteDeployColumns+`
		 from project_sites s
		 join projects p on p.ref = s.project_ref
		 join site_deploys d on d.project_ref = s.project_ref and d.number = coalesce(s.pending_deploy, s.live_deploy)
		 left join users u on u.id = d.created_by
		 where p.status not in ('deleting', 'deleted') and d.kind = $1
		 order by s.project_ref`, DeployImage)
	if err != nil {
		return nil, fmt.Errorf("list the apps: %w", err)
	}
	defer rows.Close()
	targets := []AppTarget{}
	for rows.Next() {
		var target AppTarget
		var d SiteDeploy
		if err := rows.Scan(&target.Ref, &target.Pending, &target.PendingSince,
			&d.ProjectRef, &d.Number, &d.CreatedAt, &d.CreatedBy, &d.CreatedByEmail, &d.Files, &d.Bytes,
			&d.Kind, &d.Image, &d.ImageDigest, &d.Port, &d.MemoryMiB, &d.State, &d.Reason); err != nil {
			return nil, fmt.Errorf("list the apps: %w", err)
		}
		target.Deploy = d
		targets = append(targets, target)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list the apps: %w", err)
	}
	return targets, nil
}

// MarkAppReady makes a pending deploy the live one, in one transaction. A
// deploy that is not the pending one (replaced, rolled back over) is left alone.
func (s *Store) MarkAppReady(ctx context.Context, projectRef string, number int) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		if pending, err := lockPending(ctx, tx, projectRef); err != nil || pending != number {
			return err
		}
		if _, err := tx.Exec(ctx,
			"update site_deploys set state = $3, reason = '' where project_ref = $1 and number = $2",
			projectRef, number, DeployReady); err != nil {
			return describe(err)
		}
		if _, err := tx.Exec(ctx,
			`update project_sites set live_deploy = $2, pending_deploy = null, pending_since = null
			 where project_ref = $1`, projectRef, number); err != nil {
			return describe(err)
		}
		return nil
	})
}

// FailAppDeploy fails a pending deploy with the reason, and the live deploy
// keeps serving. A deploy that is not the pending one is left alone.
func (s *Store) FailAppDeploy(ctx context.Context, projectRef string, number int, reason string) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		if pending, err := lockPending(ctx, tx, projectRef); err != nil || pending != number {
			return err
		}
		if _, err := tx.Exec(ctx,
			"update site_deploys set state = $3, reason = $4 where project_ref = $1 and number = $2",
			projectRef, number, DeployFailed, reason); err != nil {
			return describe(err)
		}
		if _, err := tx.Exec(ctx,
			"update project_sites set pending_deploy = null, pending_since = null where project_ref = $1",
			projectRef); err != nil {
			return describe(err)
		}
		return nil
	})
}

// lockPending takes the project's lock, which every deploy and rollback takes
// too, and answers its pending deploy, 0 for none.
func lockPending(ctx context.Context, tx pgx.Tx, projectRef string) (int, error) {
	var project Project
	if err := lockProject(ctx, tx, projectRef, &project); err != nil {
		return 0, err
	}
	var pending *int
	err := tx.QueryRow(ctx, "select pending_deploy from project_sites where project_ref = $1", projectRef).Scan(&pending)
	if errors.Is(err, pgx.ErrNoRows) || pending == nil {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read the pending deploy of %s: %w", projectRef, err)
	}
	return *pending, nil
}

// AppVariable is one of an app's variables. Its value never leaves the
// platform but for the app's own Secret.
type AppVariable struct {
	Name      string
	Value     string
	UpdatedAt time.Time
}

// AppVariablesMaxBytes bounds the names and values of one app's variables
// together.
const AppVariablesMaxBytes = 64 << 10

// ReservedAppVariable is the variable the platform sets itself: the port the
// deploy named.
const ReservedAppVariable = "PORT"

var appVariableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,255}$`)

// CheckAppVariableName refuses a name a shell could not take, and the one the
// platform keeps.
func CheckAppVariableName(name string) error {
	if !appVariableName.MatchString(name) {
		return fmt.Errorf("%w: %q is not a variable name: letters, digits and _, not starting with a digit, at most 256",
			ErrInvalidInput, name)
	}
	if name == ReservedAppVariable {
		return fmt.Errorf("%w: %s is set by the platform to the deploy's port", ErrInvalidInput, name)
	}
	return nil
}

// AppVariables lists an app's variables by name.
func (s *Store) AppVariables(ctx context.Context, projectRef string) ([]AppVariable, error) {
	rows, err := s.pool.Query(ctx,
		"select name, value, updated_at from app_variables where project_ref = $1 order by name", projectRef)
	if err != nil {
		return nil, fmt.Errorf("list the variables of %s: %w", projectRef, err)
	}
	variables, err := pgx.CollectRows(rows, pgx.RowToStructByPos[AppVariable])
	if err != nil {
		return nil, fmt.Errorf("list the variables of %s: %w", projectRef, err)
	}
	if variables == nil {
		variables = []AppVariable{}
	}
	return variables, nil
}

// SetAppVariables sets and removes variables in one transaction, and refuses
// the whole change when the result is over AppVariablesMaxBytes. A name both
// set and unset is refused.
func (s *Store) SetAppVariables(ctx context.Context, actor Actor, projectRef string, set map[string]string, unset []string) ([]AppVariable, error) {
	if err := actor.validate(); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(set))
	for name := range set {
		if err := CheckAppVariableName(name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range unset {
		if err := CheckAppVariableName(name); err != nil {
			return nil, err
		}
		if _, ok := set[name]; ok {
			return nil, fmt.Errorf("%w: %s is both set and unset", ErrInvalidInput, name)
		}
	}

	err := s.inTx(ctx, func(tx pgx.Tx) error {
		project, err := lockForApp(ctx, tx, actor, projectRef)
		if err != nil {
			return err
		}
		for _, name := range names {
			if _, err := tx.Exec(ctx,
				`insert into app_variables (project_ref, name, value) values ($1, $2, $3)
				 on conflict (project_ref, name) do update set value = excluded.value, updated_at = now()`,
				projectRef, name, set[name]); err != nil {
				return describe(err)
			}
		}
		if _, err := tx.Exec(ctx,
			"delete from app_variables where project_ref = $1 and name = any($2)", projectRef, unset); err != nil {
			return describe(err)
		}
		var total int64
		if err := tx.QueryRow(ctx,
			"select coalesce(sum(octet_length(name) + octet_length(value)), 0) from app_variables where project_ref = $1",
			projectRef).Scan(&total); err != nil {
			return fmt.Errorf("measure the variables of %s: %w", projectRef, err)
		}
		if total > AppVariablesMaxBytes {
			return fmt.Errorf("%w: the variables would hold %d bytes, over the %d KiB limit",
				ErrInvalidInput, total, AppVariablesMaxBytes>>10)
		}
		removed := append([]string{}, unset...)
		slices.Sort(removed)
		return writeAudit(ctx, tx, auditEvent{
			actor:        actor,
			organization: &project.OrganizationID,
			projectRef:   &projectRef,
			action:       "app.env_changed",
			details:      map[string]any{"set": names, "unset": removed},
		})
	})
	if err != nil {
		return nil, err
	}
	return s.AppVariables(ctx, projectRef)
}

// lockForApp takes a project's lock for a change to its app by actor: a member,
// on a project that is not going away.
func lockForApp(ctx context.Context, tx pgx.Tx, actor Actor, projectRef string) (Project, error) {
	var project Project
	if err := lockProject(ctx, tx, projectRef, &project); err != nil {
		return Project{}, err
	}
	if err := requireMember(ctx, tx, actor, project.OrganizationID); err != nil {
		return Project{}, err
	}
	if project.Status.GoingAway() {
		return Project{}, fmt.Errorf("%w: %s is %s", ErrProjectGoingAway, projectRef, project.Status)
	}
	return project, nil
}

// AppRegistry is the pull credentials of a project's private image: the
// registry host they are for, the user and the password or token.
type AppRegistry struct {
	Registry  string
	Username  string
	Password  string
	UpdatedAt time.Time
}

// AppRegistryOf reads a project's pull credentials, ErrNotFound for none.
func (s *Store) AppRegistryOf(ctx context.Context, projectRef string) (AppRegistry, error) {
	var registry AppRegistry
	err := s.pool.QueryRow(ctx,
		"select registry, username, password, updated_at from app_registries where project_ref = $1",
		projectRef).Scan(&registry.Registry, &registry.Username, &registry.Password, &registry.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return AppRegistry{}, fmt.Errorf("%w: %s has no pull credentials", ErrNotFound, projectRef)
	}
	if err != nil {
		return AppRegistry{}, fmt.Errorf("read the pull credentials of %s: %w", projectRef, err)
	}
	return registry, nil
}

// SetAppRegistry replaces a project's pull credentials.
func (s *Store) SetAppRegistry(ctx context.Context, actor Actor, projectRef string, registry AppRegistry) (AppRegistry, error) {
	if err := actor.validate(); err != nil {
		return AppRegistry{}, err
	}
	if registry.Registry == "" || registry.Username == "" || registry.Password == "" {
		return AppRegistry{}, fmt.Errorf("%w: pull credentials need a registry, a username and a password", ErrInvalidInput)
	}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		project, err := lockForApp(ctx, tx, actor, projectRef)
		if err != nil {
			return err
		}
		if err := tx.QueryRow(ctx,
			`insert into app_registries (project_ref, registry, username, password) values ($1, $2, $3, $4)
			 on conflict (project_ref) do update set registry = excluded.registry, username = excluded.username,
			   password = excluded.password, updated_at = now()
			 returning updated_at`,
			projectRef, registry.Registry, registry.Username, registry.Password).Scan(&registry.UpdatedAt); err != nil {
			return describe(err)
		}
		return writeAudit(ctx, tx, auditEvent{
			actor:        actor,
			organization: &project.OrganizationID,
			projectRef:   &projectRef,
			action:       "app.registry_changed",
			details:      map[string]any{"registry": registry.Registry, "username": registry.Username},
		})
	})
	if err != nil {
		return AppRegistry{}, err
	}
	return registry, nil
}

// DeleteAppRegistry removes a project's pull credentials; ErrNotFound when it
// has none.
func (s *Store) DeleteAppRegistry(ctx context.Context, actor Actor, projectRef string) error {
	if err := actor.validate(); err != nil {
		return err
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		project, err := lockForApp(ctx, tx, actor, projectRef)
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, "delete from app_registries where project_ref = $1", projectRef)
		if err != nil {
			return describe(err)
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("%w: %s has no pull credentials", ErrNotFound, projectRef)
		}
		return writeAudit(ctx, tx, auditEvent{
			actor:        actor,
			organization: &project.OrganizationID,
			projectRef:   &projectRef,
			action:       "app.registry_changed",
			details:      map[string]any{"removed": true},
		})
	})
}

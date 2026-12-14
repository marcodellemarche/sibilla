package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// SiteDeploy is one deploy of a project's site: who made it, when, how much it
// holds. The files are read on their own, so listing deploys never carries a
// site.
type SiteDeploy struct {
	ProjectRef string
	Number     int
	CreatedAt  time.Time
	// CreatedBy is the user who uploaded it; nil when nobody was behind it.
	CreatedBy *uuid.UUID
	// CreatedByEmail is the email of CreatedBy, empty when there is none.
	CreatedByEmail string
	Files          int
	Bytes          int64
	// Kind is DeployFiles or DeployImage. An image deploy has no files: it
	// names an image, pinned by digest, the port it listens on and its memory.
	Kind        string
	Image       string
	ImageDigest string
	Port        int
	MemoryMiB   int
	// State is DeployPending until an image's app is ready, then DeployReady;
	// DeployFailed keeps the reason. A file deploy is ready when stored.
	State  string
	Reason string
}

// The kinds and the states of a deploy.
const (
	DeployFiles   = "files"
	DeployImage   = "image"
	DeployPending = "pending"
	DeployReady   = "ready"
	DeployFailed  = "failed"
)

// insertedDeployColumns is what scanSiteDeploy reads of a row of site_deploys
// just written, which has no email to join.
const insertedDeployColumns = `project_ref, number, created_at, created_by, '', files, bytes,
	kind, coalesce(image, ''), coalesce(image_digest, ''), coalesce(port, 0), coalesce(memory_mib, 0), state, reason`

// siteDeployColumns is insertedDeployColumns read through a join with users.
const siteDeployColumns = `d.project_ref, d.number, d.created_at, d.created_by, coalesce(u.email, ''), d.files, d.bytes,
	d.kind, coalesce(d.image, ''), coalesce(d.image_digest, ''), coalesce(d.port, 0), coalesce(d.memory_mib, 0), d.state, d.reason`

// SiteFile is one file of a deploy: its path under the site's root, the SHA-256
// of its content and its size. The content itself is a body, shared by every
// deploy of the project that ships the same bytes.
type SiteFile struct {
	Path   string
	SHA256 string
	Size   int64
}

// SiteDeployInput is what an upload stores: the files, and the bodies the
// project does not hold yet. Bodies is called once, after the transaction has
// taken the project's lock, and hands each missing content over with Yield, in
// the order the archive holds them: one body is read at a time, and nothing
// keeps them all.
type SiteDeployInput struct {
	Files []SiteFile
	// Bodies yields the content of every file whose digest the project does not
	// hold, in archive order.
	Bodies func(yield func(sha string, size int64, body []byte) error) error
}

// ProjectSite is where a project's site is: its latest deploys, newest first,
// and which one is live.
type ProjectSite struct {
	LiveDeploy *int
	// PendingDeploy is the image deploy waiting for its app to be ready.
	PendingDeploy *int
	Deploys       []SiteDeploy
}

// SiteDeployLimit is how many deploys a project's site answer carries.
const SiteDeployLimit = 100

// ProjectSite reads a project's site: the live deploy and its latest deploys,
// newest first, from the same moment.
func (s *Store) ProjectSite(ctx context.Context, projectRef string) (ProjectSite, error) {
	var site ProjectSite
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		site, err = siteIn(ctx, tx, projectRef)
		return err
	})
	if err != nil {
		return ProjectSite{}, err
	}
	return site, nil
}

// siteIn reads the live deploy and the latest deploys of a project.
func siteIn(ctx context.Context, tx pgx.Tx, projectRef string) (ProjectSite, error) {
	var site ProjectSite
	err := tx.QueryRow(ctx,
		"select live_deploy, pending_deploy from project_sites where project_ref = $1", projectRef).Scan(&site.LiveDeploy, &site.PendingDeploy)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return ProjectSite{}, fmt.Errorf("read the site of %s: %w", projectRef, err)
	}

	rows, err := tx.Query(ctx,
		`select `+siteDeployColumns+`
		 from site_deploys d left join users u on u.id = d.created_by
		 where d.project_ref = $1
		 order by d.number desc
		 limit $2`, projectRef, SiteDeployLimit)
	if err != nil {
		return ProjectSite{}, fmt.Errorf("list the deploys of %s: %w", projectRef, err)
	}
	defer rows.Close()

	for rows.Next() {
		d, err := scanSiteDeploy(rows)
		if err != nil {
			return ProjectSite{}, fmt.Errorf("list the deploys of %s: %w", projectRef, err)
		}
		site.Deploys = append(site.Deploys, d)
	}
	if err := rows.Err(); err != nil {
		return ProjectSite{}, fmt.Errorf("list the deploys of %s: %w", projectRef, err)
	}
	return site, nil
}

// DeploySite stores a deploy and makes it live, in one transaction: a visitor
// sees all of one deploy or all of the other, and an upload that fails halfway
// leaves nothing. Numbers start at 1 and never repeat.
func (s *Store) DeploySite(ctx context.Context, actor Actor, projectRef string, input SiteDeployInput) (SiteDeploy, error) {
	if err := actor.validate(); err != nil {
		return SiteDeploy{}, err
	}
	if err := checkSiteFiles(input.Files); err != nil {
		return SiteDeploy{}, err
	}

	var deploy SiteDeploy
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		// The project's row is held for the whole deploy, so two uploads queue
		// and take one number each.
		var project Project
		if err := lockProject(ctx, tx, projectRef, &project); err != nil {
			return err
		}
		if err := requireMember(ctx, tx, actor, project.OrganizationID); err != nil {
			return err
		}
		// The route checked this before the upload, which can take minutes: the
		// row under the lock is the one that counts, or a deploy lands on a
		// project that is going away and leaves bodies nobody removes.
		if project.Status.GoingAway() {
			return fmt.Errorf("%w: %s is %s", ErrProjectGoingAway, projectRef, project.Status)
		}

		var number int
		if err := tx.QueryRow(ctx,
			"select coalesce(max(number), 0) + 1 from site_deploys where project_ref = $1",
			projectRef).Scan(&number); err != nil {
			return fmt.Errorf("draw the number of the next deploy of %s: %w", projectRef, err)
		}

		if err := writeSiteBodies(ctx, tx, projectRef, input); err != nil {
			return err
		}

		var files, total int64
		for _, file := range input.Files {
			files++
			total += file.Size
		}

		var err error
		deploy, err = scanSiteDeploy(tx.QueryRow(ctx,
			`insert into site_deploys (project_ref, number, created_by, files, bytes)
			 values ($1, $2, $3, $4, $5)
			 returning `+insertedDeployColumns,
			projectRef, number, actor.userID(), files, total))
		if err != nil {
			return describe(err)
		}

		for _, file := range input.Files {
			if _, err := tx.Exec(ctx,
				`insert into site_files (project_ref, deploy_number, path, sha256, size)
				 values ($1, $2, $3, $4, $5)`,
				projectRef, number, file.Path, file.SHA256, file.Size); err != nil {
				return describe(err)
			}
		}

		if err := cancelPending(ctx, tx, projectRef, number); err != nil {
			return err
		}
		// The pointer moves inside the same transaction and after the files: a
		// reader never finds a live deploy without its content.
		if _, err := tx.Exec(ctx,
			`insert into project_sites (project_ref, live_deploy) values ($1, $2)
			 on conflict (project_ref) do update set live_deploy = excluded.live_deploy`,
			projectRef, number); err != nil {
			return describe(err)
		}

		return writeAudit(ctx, tx, auditEvent{
			actor:        actor,
			organization: &project.OrganizationID,
			projectRef:   &projectRef,
			action:       "site.deployed",
			details:      map[string]any{"number": number, "files": files, "bytes": total},
		})
	})
	if err != nil {
		return SiteDeploy{}, err
	}
	return deploy, nil
}

// checkSiteFiles refuses a deploy the store cannot hold, before it writes
// anything: a path that appears twice would make the deploy ambiguous.
func checkSiteFiles(files []SiteFile) error {
	if len(files) == 0 {
		return fmt.Errorf("%w: a deploy needs at least one file", ErrInvalidInput)
	}
	seen := make(map[string]bool, len(files))
	for _, file := range files {
		if seen[file.Path] {
			return fmt.Errorf("%w: the path %q appears twice in the deploy", ErrInvalidInput, file.Path)
		}
		seen[file.Path] = true
	}
	return nil
}

// writeSiteBodies stores the content of every file the project does not hold
// yet, once each. A body already there is left as it is: two deploys shipping
// the same file keep one copy.
func writeSiteBodies(ctx context.Context, tx pgx.Tx, projectRef string, input SiteDeployInput) error {
	missing, err := missingSiteBodies(ctx, tx, projectRef, input.Files)
	if err != nil || len(missing) == 0 {
		return err
	}
	if input.Bodies == nil {
		return fmt.Errorf("%w: the deploy of %s is missing its bodies", ErrInvalidInput, projectRef)
	}
	return input.Bodies(func(sha string, size int64, body []byte) error {
		if !missing[sha] {
			return nil
		}
		delete(missing, sha)
		if int64(len(body)) != size {
			return fmt.Errorf("%w: the body %s of %s holds %d bytes, not %d",
				ErrInvalidInput, sha, projectRef, len(body), size)
		}
		if _, err := tx.Exec(ctx,
			"insert into site_bodies (project_ref, sha256, size, body) values ($1, $2, $3, $4)",
			projectRef, sha, size, body); err != nil {
			return describe(err)
		}
		return nil
	})
}

// missingSiteBodies names the digests of a deploy the project does not hold
// yet, so the bodies are read once each and never for a content already there.
func missingSiteBodies(ctx context.Context, tx pgx.Tx, projectRef string, files []SiteFile) (map[string]bool, error) {
	digests := make([]string, 0, len(files))
	missing := make(map[string]bool, len(files))
	for _, file := range files {
		if missing[file.SHA256] {
			continue
		}
		digests = append(digests, file.SHA256)
		missing[file.SHA256] = true
	}
	rows, err := tx.Query(ctx,
		`select sha256 from site_bodies where project_ref = $1 and sha256 = any($2)`,
		projectRef, digests)
	if err != nil {
		return nil, fmt.Errorf("look for the bodies of %s: %w", projectRef, err)
	}
	defer rows.Close()
	for rows.Next() {
		var sha string
		if err := rows.Scan(&sha); err != nil {
			return nil, fmt.Errorf("look for the bodies of %s: %w", projectRef, err)
		}
		delete(missing, sha)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("look for the bodies of %s: %w", projectRef, err)
	}
	return missing, nil
}

// RollbackSite makes an earlier deploy live, 0 being the highest ready one below
// the live one. Files go live at once; an image goes pending until its app is ready.
func (s *Store) RollbackSite(ctx context.Context, actor Actor, projectRef string, number int) (SiteDeploy, error) {
	if err := actor.validate(); err != nil {
		return SiteDeploy{}, err
	}
	if number < 0 {
		return SiteDeploy{}, fmt.Errorf("%w: a deploy number is at least 1", ErrInvalidInput)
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

		var live, pending *int
		err := tx.QueryRow(ctx,
			"select live_deploy, pending_deploy from project_sites where project_ref = $1 for update",
			projectRef).Scan(&live, &pending)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("read the site of %s: %w", projectRef, err)
		}
		if project.Status.GoingAway() {
			return fmt.Errorf("%w: %s is %s", ErrProjectGoingAway, projectRef, project.Status)
		}
		if live == nil {
			return refuse(ErrNoLiveDeploy, "nothing is live yet")
		}

		target := number
		switch {
		case target == 0:
			if err := tx.QueryRow(ctx,
				`select coalesce(max(number), 0) from site_deploys
				 where project_ref = $1 and number < $2 and state = $3`, projectRef, *live, DeployReady).Scan(&target); err != nil {
				return fmt.Errorf("find the deploy before %d of %s: %w", *live, projectRef, err)
			}
			if target == 0 {
				return refuse(ErrDeployNotFound, "there is no deploy before %d", *live)
			}
		case target == *live:
			return refuse(ErrDeployLive, "deploy %d is live already", target)
		case pending != nil && target == *pending:
			return refuse(ErrDeployLive, "deploy %d is going live already", target)
		}

		deploy, err = scanSiteDeploy(tx.QueryRow(ctx,
			`select `+siteDeployColumns+`
			 from site_deploys d left join users u on u.id = d.created_by
			 where d.project_ref = $1 and d.number = $2`, projectRef, target))
		if errors.Is(err, pgx.ErrNoRows) {
			return refuse(ErrDeployNotFound, "deploy %d does not exist", target)
		}
		if err != nil {
			return fmt.Errorf("read deploy %d of %s: %w", target, projectRef, err)
		}

		if err := cancelPending(ctx, tx, projectRef, target); err != nil {
			return err
		}
		if deploy.Kind == DeployImage {
			if err := makePending(ctx, tx, projectRef, target); err != nil {
				return err
			}
			deploy.State, deploy.Reason = DeployPending, ""
		} else if _, err := tx.Exec(ctx,
			"update project_sites set live_deploy = $2 where project_ref = $1",
			projectRef, target); err != nil {
			return describe(err)
		}

		return writeAudit(ctx, tx, auditEvent{
			actor:        actor,
			organization: &project.OrganizationID,
			projectRef:   &projectRef,
			action:       "site.rolled_back",
			details:      map[string]any{"from": *live, "to": target, "kind": deploy.Kind},
		})
	})
	if err != nil {
		return SiteDeploy{}, err
	}
	return deploy, nil
}

// cancelPending fails the pending deploy, if there is one other than by: the
// deploy by replaces it before its app was ready.
func cancelPending(ctx context.Context, tx pgx.Tx, projectRef string, by int) error {
	if _, err := tx.Exec(ctx,
		`update site_deploys d set state = $3, reason = $4
		 from project_sites s
		 where s.project_ref = $1 and d.project_ref = $1 and d.number = s.pending_deploy and d.number <> $2`,
		projectRef, by, DeployFailed, fmt.Sprintf("deploy %d replaced it before it was ready", by)); err != nil {
		return fmt.Errorf("cancel the pending deploy of %s: %w", projectRef, err)
	}
	if _, err := tx.Exec(ctx,
		"update project_sites set pending_deploy = null, pending_since = null where project_ref = $1",
		projectRef); err != nil {
		return fmt.Errorf("cancel the pending deploy of %s: %w", projectRef, err)
	}
	return nil
}

// makePending makes an image deploy the one the app runs next, from now.
func makePending(ctx context.Context, tx pgx.Tx, projectRef string, number int) error {
	if _, err := tx.Exec(ctx,
		"update site_deploys set state = $3, reason = '' where project_ref = $1 and number = $2",
		projectRef, number, DeployPending); err != nil {
		return describe(err)
	}
	if _, err := tx.Exec(ctx,
		`insert into project_sites (project_ref, pending_deploy, pending_since) values ($1, $2, now())
		 on conflict (project_ref) do update set pending_deploy = excluded.pending_deploy, pending_since = excluded.pending_since`,
		projectRef, number); err != nil {
		return describe(err)
	}
	return nil
}

// LiveSite is what serving a site needs: the project it belongs to and the
// deploy to serve.
type LiveSite struct {
	ProjectRef string
	Deploy     int
	// Kind is DeployImage when the project's app serves the site.
	Kind string
}

// LiveSiteFor reads the deploy a host serves, in one read: one request reads one
// deploy, so a deploy that goes live halfway through it does not mix with it.
// A project that is going away, is gone or has no live deploy is ErrNotFound;
// every other status is served, so an upgrade does not take a site down.
func (s *Store) LiveSiteFor(ctx context.Context, projectRef string) (LiveSite, error) {
	var site LiveSite
	var status ProjectStatus
	var deploy *int
	var kind *string
	err := s.pool.QueryRow(ctx,
		`select p.ref, p.status, s.live_deploy, d.kind
		 from projects p join project_sites s on s.project_ref = p.ref
		 left join site_deploys d on d.project_ref = s.project_ref and d.number = s.live_deploy
		 where p.ref = $1`, projectRef).Scan(&site.ProjectRef, &status, &deploy, &kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return LiveSite{}, fmt.Errorf("%w: %s has no live site", ErrNotFound, projectRef)
	}
	if err != nil {
		return LiveSite{}, fmt.Errorf("read the live site of %s: %w", projectRef, err)
	}
	if status == ProjectDeleting || status == ProjectDeleted || deploy == nil {
		return LiveSite{}, fmt.Errorf("%w: %s has no live site", ErrNotFound, projectRef)
	}
	site.Deploy = *deploy
	if kind != nil {
		site.Kind = *kind
	}
	return site, nil
}

// SiteFileAt reads one file of one deploy: its digest and its size. A path the
// deploy does not hold is ErrNotFound.
func (s *Store) SiteFileAt(ctx context.Context, projectRef string, deploy int, path string) (SiteFile, error) {
	file := SiteFile{Path: path}
	err := s.pool.QueryRow(ctx,
		`select sha256, size from site_files
		 where project_ref = $1 and deploy_number = $2 and path = $3`,
		projectRef, deploy, path).Scan(&file.SHA256, &file.Size)
	if errors.Is(err, pgx.ErrNoRows) {
		return SiteFile{}, fmt.Errorf("%w: %q in deploy %d of %s", ErrNotFound, path, deploy, projectRef)
	}
	if err != nil {
		return SiteFile{}, fmt.Errorf("read %q in deploy %d of %s: %w", path, deploy, projectRef, err)
	}
	return file, nil
}

// SiteBodyAt reads a part of a body, at most length bytes from offset. The body
// is stored out of line, so Postgres reads only the part asked for.
func (s *Store) SiteBodyAt(ctx context.Context, projectRef, sha string, offset, length int64) ([]byte, error) {
	if offset < 0 || length <= 0 {
		return nil, fmt.Errorf("%w: offset %d and length %d name no range", ErrInvalidInput, offset, length)
	}
	var body []byte
	err := s.pool.QueryRow(ctx,
		"select substring(body from $3 for $4) from site_bodies where project_ref = $1 and sha256 = $2",
		projectRef, sha, offset+1, length).Scan(&body)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: the body %s of %s", ErrNotFound, sha, projectRef)
	}
	if err != nil {
		return nil, fmt.Errorf("read the body %s of %s: %w", sha, projectRef, err)
	}
	return body, nil
}

// SiteServes says whether the platform database has every migration this
// binary knows. During an upgrade the new sites server comes up before the new
// API has migrated, and its queries need the new schema: it is ready only after,
// so the old one keeps serving until then.
func (s *Store) SiteServes(ctx context.Context) error {
	want, err := latestMigration()
	if err != nil {
		return err
	}
	var applied int
	err = s.pool.QueryRow(ctx, "select coalesce(max(version), 0) from schema_migrations").Scan(&applied)
	if err != nil {
		return fmt.Errorf("read the applied migrations: %w", err)
	}
	if applied < want {
		return fmt.Errorf("the platform database is at migration %04d and this server needs %04d", applied, want)
	}
	return nil
}

func scanSiteDeploy(row rowScanner) (SiteDeploy, error) {
	var d SiteDeploy
	err := row.Scan(&d.ProjectRef, &d.Number, &d.CreatedAt, &d.CreatedBy, &d.CreatedByEmail, &d.Files, &d.Bytes,
		&d.Kind, &d.Image, &d.ImageDigest, &d.Port, &d.MemoryMiB, &d.State, &d.Reason)
	return d, err
}

// SiteDigest is the hex SHA-256 of a file's content, which is how a body is
// named within a project.
func SiteDigest(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// ServedSite is a project whose site needs its Ingress, and whether that
// Ingress also answers the project's API host: with no backend, while one is
// removed, from its fence on (internal/engine/fence.go), and while one waits
// for a restore.
// BackendAdded is a backend added to a project that had none: its stack's
// Ingress takes the API host over only once it has its certificate.
type ServedSite struct {
	Ref          string
	NoBackend    bool
	BackendAdded bool
}

// ServedSites lists every project that is not going away, oldest first: each
// one's site needs its Ingress.
func (s *Store) ServedSites(ctx context.Context) ([]ServedSite, error) {
	rows, err := s.pool.Query(ctx,
		`select ref, status in ($1, $2, $3), status not in ($1, $2, $3) and backend_requested_at is not null
		 from projects where status not in ('deleting', 'deleted') order by created_at, ref`,
		ProjectNoBackend, ProjectRemovingBackend, ProjectAwaitingRestore)
	if err != nil {
		return nil, fmt.Errorf("list the served sites: %w", err)
	}
	sites, err := pgx.CollectRows(rows, pgx.RowToStructByPos[ServedSite])
	if err != nil {
		return nil, fmt.Errorf("list the served sites: %w", err)
	}
	return sites, nil
}

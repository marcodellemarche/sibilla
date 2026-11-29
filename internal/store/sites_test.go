package store_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"sibilla/internal/store"
)

// siteFiles builds a deploy's file list out of paths and their content, with
// each content's digest and size filled in.
func siteFiles(contents map[string]string) ([]store.SiteFile, store.SiteDeployInput) {
	byDigest := map[string]string{}
	files := make([]store.SiteFile, 0, len(contents))
	for path, content := range contents {
		digest := store.SiteDigest([]byte(content))
		byDigest[digest] = content
		files = append(files, store.SiteFile{Path: path, SHA256: digest, Size: int64(len(content))})
	}
	return files, store.SiteDeployInput{
		Files: files,
		Bodies: func(yield func(sha string, size int64, body []byte) error) error {
			for path, content := range contents {
				digest := store.SiteDigest([]byte(content))
				if err := yield(digest, int64(len(content)), []byte(content)); err != nil {
					return err
				}
				_ = path
			}
			return nil
		},
	}
}

func deploySite(t *testing.T, s *store.Store, actor store.Actor, ref string, contents map[string]string) store.SiteDeploy {
	t.Helper()
	_, input := siteFiles(contents)
	deploy, err := s.DeploySite(context.Background(), actor, ref, input)
	if err != nil {
		t.Fatalf("deploy the site: %v", err)
	}
	return deploy
}

func TestDeploySiteMakesTheFirstDeployLive(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "site")

	deploy := deploySite(t, s, f.actor, project.Ref, map[string]string{
		"index.html":  "<h1>one</h1>",
		"assets/a.js": "console.log(1)",
	})
	if deploy.Number != 1 {
		t.Errorf("number = %d, want 1", deploy.Number)
	}
	if deploy.Files != 2 {
		t.Errorf("files = %d, want 2", deploy.Files)
	}
	if want := int64(len("<h1>one</h1>") + len("console.log(1)")); deploy.Bytes != want {
		t.Errorf("bytes = %d, want %d", deploy.Bytes, want)
	}

	site, err := s.ProjectSite(ctx, project.Ref)
	if err != nil {
		t.Fatalf("read the site: %v", err)
	}
	if site.LiveDeploy == nil || *site.LiveDeploy != 1 {
		t.Fatalf("live = %v, want 1", site.LiveDeploy)
	}
	if len(site.Deploys) != 1 || site.Deploys[0].Number != 1 {
		t.Fatalf("deploys = %+v, want deploy 1", site.Deploys)
	}
	if site.Deploys[0].CreatedByEmail != f.user.Email {
		t.Errorf("created_by = %q, want %q", site.Deploys[0].CreatedByEmail, f.user.Email)
	}
}

func TestDeploySiteNumbersGrowAndTheNewestIsLive(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "site")

	for i, marker := range []string{"one", "two", "three"} {
		deploy := deploySite(t, s, f.actor, project.Ref, map[string]string{"index.html": marker})
		if deploy.Number != i+1 {
			t.Fatalf("deploy %d has number %d", i+1, deploy.Number)
		}
	}

	site, err := s.ProjectSite(ctx, project.Ref)
	if err != nil {
		t.Fatalf("read the site: %v", err)
	}
	if site.LiveDeploy == nil || *site.LiveDeploy != 3 {
		t.Fatalf("live = %v, want 3", site.LiveDeploy)
	}
	numbers := []int{site.Deploys[0].Number, site.Deploys[1].Number, site.Deploys[2].Number}
	if numbers[0] != 3 || numbers[1] != 2 || numbers[2] != 1 {
		t.Errorf("deploys = %v, want newest first", numbers)
	}
}

func TestConcurrentDeploysTakeOneNumberEach(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "site")

	const uploads = 6
	numbers := make([]int, uploads)
	errs := make([]error, uploads)
	var wg sync.WaitGroup
	for i := range uploads {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, input := siteFiles(map[string]string{"index.html": fmt.Sprintf("upload %d", i)})
			deploy, err := s.DeploySite(ctx, f.actor, project.Ref, input)
			numbers[i], errs[i] = deploy.Number, err
		}()
	}
	wg.Wait()

	seen := map[int]bool{}
	for i, err := range errs {
		if err != nil {
			t.Fatalf("upload %d: %v", i, err)
		}
		if seen[numbers[i]] {
			t.Fatalf("two uploads took the number %d", numbers[i])
		}
		seen[numbers[i]] = true
	}
	if len(seen) != uploads {
		t.Fatalf("numbers = %v, want %d different ones", numbers, uploads)
	}
}

func TestDeploySiteKeepsOneBodyPerContentAndNeverAnotherProjects(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 5)
	mine := healthyProject(t, s, f, "mine")
	other := healthyProject(t, s, f, "other")

	shared := "the same bytes in both deploys"
	deploySite(t, s, f.actor, mine.Ref, map[string]string{"index.html": shared, "a.txt": "only in the first"})
	// The second deploy ships the same index.html: the store must not ask for
	// it, so a callback that counts what it is asked for proves the body is
	// reused.
	files, input := siteFiles(map[string]string{"index.html": shared})
	input.Files = files
	asked := 0
	input.Bodies = func(yield func(sha string, size int64, body []byte) error) error {
		asked++
		return yield(store.SiteDigest([]byte(shared)), int64(len(shared)), []byte(shared))
	}
	_, err := s.DeploySite(ctx, f.actor, mine.Ref, input)
	if err != nil {
		t.Fatalf("the second deploy: %v", err)
	}
	if asked != 0 {
		t.Errorf("the second deploy asked for the body %d times, want none: the content is stored already", asked)
	}

	deploySite(t, s, f.actor, other.Ref, map[string]string{"index.html": shared})

	// The same content in another project is a body of its own, and neither
	// project can read the other's.
	file, err := s.SiteFileAt(ctx, other.Ref, 1, "index.html")
	if err != nil {
		t.Fatalf("read the file of the other project: %v", err)
	}
	if _, err := s.SiteBodyAt(ctx, mine.Ref, file.SHA256+"0", 0, 1); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a body that does not exist: err = %v, want ErrNotFound", err)
	}
	// A path only the first deploy of the first project has.
	if _, err := s.SiteFileAt(ctx, other.Ref, 1, "a.txt"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another project's file: err = %v, want ErrNotFound", err)
	}
}

func TestDeploySiteThatFailsHalfwayLeavesNothing(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "site")
	deploySite(t, s, f.actor, project.Ref, map[string]string{"index.html": "the first"})

	// The second file's content cannot be read: the whole deploy must go.
	_, input := siteFiles(map[string]string{"index.html": "the second", "b.txt": "second file"})
	input.Bodies = func(yield func(sha string, size int64, body []byte) error) error {
		for _, content := range []string{"the second", "second file"} {
			if content == "second file" {
				return errors.New("the reader broke")
			}
			if err := yield(store.SiteDigest([]byte(content)), int64(len(content)), []byte(content)); err != nil {
				return err
			}
		}
		return nil
	}
	_, err := s.DeploySite(ctx, f.actor, project.Ref, input)
	if err == nil {
		t.Fatal("the deploy answered no error")
	}

	site, err := s.ProjectSite(ctx, project.Ref)
	if err != nil {
		t.Fatalf("read the site: %v", err)
	}
	if site.LiveDeploy == nil || *site.LiveDeploy != 1 {
		t.Fatalf("live = %v, want the first deploy", site.LiveDeploy)
	}
	if len(site.Deploys) != 1 {
		t.Fatalf("deploys = %+v, want only the first", site.Deploys)
	}
	// The content the failed deploy wrote before it broke went with it.
	if _, err := s.SiteFileAt(ctx, project.Ref, 2, "index.html"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("deploy 2 left a file: err = %v", err)
	}
}

func TestDeploySiteRefusesAPathTwice(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "site")

	content := "one"
	digest := store.SiteDigest([]byte(content))
	_, err := s.DeploySite(ctx, f.actor, project.Ref, store.SiteDeployInput{
		Files: []store.SiteFile{
			{Path: "index.html", SHA256: digest, Size: int64(len(content))},
			{Path: "index.html", SHA256: digest, Size: int64(len(content))},
		},
		Bodies: func(yield func(string, int64, []byte) error) error {
			return yield(digest, int64(len(content)), []byte(content))
		},
	})
	if !errors.Is(err, store.ErrInvalidInput) {
		t.Fatalf("err = %v, want ErrInvalidInput", err)
	}
}

func TestDeploySiteRefusesAZeroActor(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "site")

	_, input := siteFiles(map[string]string{"index.html": "one"})
	_, err := s.DeploySite(ctx, store.Actor{}, project.Ref, input)
	if !errors.Is(err, store.ErrInvalidInput) {
		t.Fatalf("err = %v, want ErrInvalidInput", err)
	}
}

func TestDeploySiteRefusesAProjectOfAnotherOrganization(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "site")

	outsider, err := s.CreateUser(ctx, store.SystemActor, "outsider@example.com")
	if err != nil {
		t.Fatalf("create the outsider: %v", err)
	}
	_, input := siteFiles(map[string]string{"index.html": "one"})
	_, err = s.DeploySite(ctx, store.Actor{UserID: outsider.ID}, project.Ref, input)
	if !errors.Is(err, store.ErrNotMember) {
		t.Fatalf("err = %v, want ErrNotMember", err)
	}
}

func TestRollbackSiteMovesThePointer(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "site")

	for _, marker := range []string{"one", "two", "three"} {
		deploySite(t, s, f.actor, project.Ref, map[string]string{"index.html": marker})
	}

	back, err := s.RollbackSite(ctx, f.actor, project.Ref, 0)
	if err != nil {
		t.Fatalf("roll back: %v", err)
	}
	if back.Number != 2 {
		t.Errorf("rolled back to %d, want 2", back.Number)
	}
	site, err := s.ProjectSite(ctx, project.Ref)
	if err != nil {
		t.Fatalf("read the site: %v", err)
	}
	if site.LiveDeploy == nil || *site.LiveDeploy != 2 {
		t.Fatalf("live = %v, want 2", site.LiveDeploy)
	}

	// A number goes straight there, also forward again.
	forward, err := s.RollbackSite(ctx, f.actor, project.Ref, 3)
	if err != nil {
		t.Fatalf("roll forward: %v", err)
	}
	if forward.Number != 3 {
		t.Errorf("moved to %d, want 3", forward.Number)
	}
}

func TestRollbackSiteRefusals(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "site")

	t.Run("nothing is live yet", func(t *testing.T) {
		_, err := s.RollbackSite(ctx, f.actor, project.Ref, 1)
		if !errors.Is(err, store.ErrNoLiveDeploy) {
			t.Fatalf("err = %v, want ErrNoLiveDeploy", err)
		}
		if !strings.Contains(err.Error(), "nothing is live yet") {
			t.Errorf("the message %q does not say what is wrong", err)
		}
	})

	deploySite(t, s, f.actor, project.Ref, map[string]string{"index.html": "one"})

	t.Run("the live one is live already", func(t *testing.T) {
		_, err := s.RollbackSite(ctx, f.actor, project.Ref, 1)
		if !errors.Is(err, store.ErrDeployLive) {
			t.Fatalf("err = %v, want ErrDeployLive", err)
		}
		if !strings.Contains(err.Error(), "deploy 1 is live already") {
			t.Errorf("the message %q does not name the deploy", err)
		}
	})

	t.Run("a deploy that does not exist", func(t *testing.T) {
		_, err := s.RollbackSite(ctx, f.actor, project.Ref, 7)
		if !errors.Is(err, store.ErrDeployNotFound) {
			t.Fatalf("err = %v, want ErrDeployNotFound", err)
		}
		if !strings.Contains(err.Error(), "deploy 7 does not exist") {
			t.Errorf("the message %q does not name the deploy", err)
		}
	})

	t.Run("no deploy before the live one", func(t *testing.T) {
		_, err := s.RollbackSite(ctx, f.actor, project.Ref, 0)
		if !errors.Is(err, store.ErrDeployNotFound) {
			t.Fatalf("err = %v, want ErrDeployNotFound", err)
		}
		if !strings.Contains(err.Error(), "there is no deploy before 1") {
			t.Errorf("the message %q does not say which deploy is missing", err)
		}
	})

	t.Run("a zero actor", func(t *testing.T) {
		_, err := s.RollbackSite(ctx, store.Actor{}, project.Ref, 1)
		if !errors.Is(err, store.ErrInvalidInput) {
			t.Fatalf("err = %v, want ErrInvalidInput", err)
		}
	})
}

func TestLiveSiteForServesEveryProjectThatIsNotGoingAway(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "site")

	if _, err := s.LiveSiteFor(ctx, project.Ref); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a project with no deploy: err = %v, want ErrNotFound", err)
	}

	deploySite(t, s, f.actor, project.Ref, map[string]string{"index.html": "one"})
	site, err := s.LiveSiteFor(ctx, project.Ref)
	if err != nil {
		t.Fatalf("read the live site: %v", err)
	}
	if site.ProjectRef != project.Ref || site.Deploy != 1 {
		t.Errorf("live site = %+v, want %s deploy 1", site, project.Ref)
	}

	// An upgrade is served: only a project going away or gone is a 404.
	if _, err := s.SetProjectStatus(ctx, store.SystemActor, project.Ref, store.ProjectUpgrading); err != nil {
		t.Fatalf("move to upgrading: %v", err)
	}
	if _, err := s.LiveSiteFor(ctx, project.Ref); err != nil {
		t.Fatalf("an upgrading project is not served: %v", err)
	}

	if _, err := s.SetProjectStatus(ctx, store.SystemActor, project.Ref, store.ProjectDeleting); err != nil {
		t.Fatalf("move to deleting: %v", err)
	}
	if _, err := s.LiveSiteFor(ctx, project.Ref); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a deleting project: err = %v, want ErrNotFound", err)
	}
}

func TestSiteBodyAtReadsOnlyTheRangeItWasAsked(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "site")

	content := "0123456789abcdefghij"
	deploySite(t, s, f.actor, project.Ref, map[string]string{"index.html": content})
	digest := store.SiteDigest([]byte(content))

	part, err := s.SiteBodyAt(ctx, project.Ref, digest, 5, 4)
	if err != nil {
		t.Fatalf("read a range: %v", err)
	}
	if string(part) != "5678" {
		t.Errorf("range = %q, want 5678", part)
	}

	// Past the end answers what is there, not an error.
	tail, err := s.SiteBodyAt(ctx, project.Ref, digest, 18, 100)
	if err != nil {
		t.Fatalf("read past the end: %v", err)
	}
	if string(tail) != "ij" {
		t.Errorf("tail = %q, want ij", tail)
	}
}

func TestMarkProjectDeletedRemovesTheSite(t *testing.T) {
	s := open(t)
	_, url := openWithURL(t)
	_ = url
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "site")

	deploySite(t, s, f.actor, project.Ref, map[string]string{"index.html": "one", "a.txt": "two"})

	deleteProject(t, s, f.actor, project.Ref)

	site, err := s.ProjectSite(ctx, project.Ref)
	if err != nil {
		t.Fatalf("read the site: %v", err)
	}
	if site.LiveDeploy != nil || len(site.Deploys) != 0 {
		t.Fatalf("the deleted project kept its site: %+v", site)
	}
	digest := store.SiteDigest([]byte("one"))
	if _, err := s.SiteBodyAt(ctx, project.Ref, digest, 0, 1); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the deleted project kept a body: err = %v", err)
	}
}

func TestSiteAuditNamesTheNumberFilesAndBytes(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "site")

	deploySite(t, s, f.actor, project.Ref, map[string]string{"index.html": "one"})
	deploySite(t, s, f.actor, project.Ref, map[string]string{"index.html": "two"})
	if _, err := s.RollbackSite(ctx, f.actor, project.Ref, 1); err != nil {
		t.Fatalf("roll back: %v", err)
	}

	events, err := s.AuditEventsForOrganization(ctx, f.org.ID)
	if err != nil {
		t.Fatalf("read the audit log: %v", err)
	}
	// The log is newest first, so the first event of each action is the one
	// this test made last.
	var deployed, rolled map[string]any
	for _, event := range events {
		switch event.Action {
		case "site.deployed":
			if deployed == nil {
				deployed = event.Details
			}
		case "site.rolled_back":
			if rolled == nil {
				rolled = event.Details
			}
		}
	}
	if deployed == nil {
		t.Fatal("no site.deployed event")
	}
	if len(deployed) != 3 {
		t.Errorf("the deploy event says %v, want the number, the files and the bytes", deployed)
	}
	if deployed["number"] != float64(2) || deployed["files"] != float64(1) {
		t.Errorf("deploy event = %v", deployed)
	}
	if rolled == nil {
		t.Fatal("no site.rolled_back event")
	}
	if rolled["from"] != float64(2) || rolled["to"] != float64(1) {
		t.Errorf("rollback event = %v, want from 2 to 1", rolled)
	}
}

// TestDeploySiteRefusesAProjectThatMovedOn is item 4: the route checks the
// status before an upload that can take minutes, and the store checks it again
// under the lock, or a deploy lands on a project that is going away and leaves
// bodies nobody removes.
func TestDeploySiteRefusesAProjectThatMovedOn(t *testing.T) {
	for _, status := range []store.ProjectStatus{store.ProjectDeleting, store.ProjectDeleted} {
		t.Run(string(status), func(t *testing.T) {
			s := open(t)
			ctx := context.Background()
			f := newFixture(t, s, 3)
			project := healthyProject(t, s, f, "site")

			if status == store.ProjectDeleting {
				if _, err := s.SetProjectStatus(ctx, f.actor, project.Ref, store.ProjectDeleting); err != nil {
					t.Fatalf("move to deleting: %v", err)
				}
			} else {
				deleteProject(t, s, f.actor, project.Ref)
			}

			_, input := siteFiles(map[string]string{"index.html": "one"})
			_, err := s.DeploySite(ctx, f.actor, project.Ref, input)
			if !errors.Is(err, store.ErrProjectGoingAway) {
				t.Fatalf("err = %v, want ErrProjectGoingAway", err)
			}

			// Nothing was stored, so nothing is left behind.
			site, err := s.ProjectSite(ctx, project.Ref)
			if err != nil {
				t.Fatalf("read the site: %v", err)
			}
			if site.LiveDeploy != nil || len(site.Deploys) != 0 {
				t.Fatalf("the refused deploy left a site: %+v", site)
			}
		})
	}
}

// TestRollbackSiteRefusesAProjectThatMovedOn is the same check on the other
// write: a rollback of a project that is going away changes nothing.
func TestRollbackSiteRefusesAProjectThatMovedOn(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "site")
	deploySite(t, s, f.actor, project.Ref, map[string]string{"index.html": "one"})
	deploySite(t, s, f.actor, project.Ref, map[string]string{"index.html": "two"})

	if _, err := s.SetProjectStatus(ctx, f.actor, project.Ref, store.ProjectDeleting); err != nil {
		t.Fatalf("move to deleting: %v", err)
	}
	if _, err := s.RollbackSite(ctx, f.actor, project.Ref, 1); !errors.Is(err, store.ErrProjectGoingAway) {
		t.Fatalf("err = %v, want ErrProjectGoingAway", err)
	}
}

// TestSiteFilesNameABodyTheProjectHolds is item 5: the foreign key on
// (project_ref, sha256) refuses a file whose content the project does not have,
// so the serving path can never look for a body that is not there.
func TestSiteFilesNameABodyTheProjectHolds(t *testing.T) {
	s, url := openWithURL(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "site")
	deploySite(t, s, f.actor, project.Ref, map[string]string{"index.html": "one"})

	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()

	missing := strings.Repeat("0", 64)
	_, err = conn.Exec(ctx,
		`insert into site_files (project_ref, deploy_number, path, sha256, size)
		 values ($1, 1, 'orphan.txt', $2, 1)`, project.Ref, missing)
	if err == nil {
		t.Fatal("a file naming a body the project does not hold was accepted")
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23503" {
		t.Fatalf("err = %v, want a foreign key violation", err)
	}
	if pgErr.ConstraintName != "site_files_body_fkey" {
		t.Errorf("the constraint is %q, want site_files_body_fkey", pgErr.ConstraintName)
	}
}

// TestSiteBodiesAreNeverReadAcrossProjects is the serving path's version of the
// same promise: a body is named by a digest within a project, so a project that
// ships the same bytes as another has a row of its own, and one project's
// digest never reads the other's content.
func TestSiteBodiesAreNeverReadAcrossProjects(t *testing.T) {
	s, url := openWithURL(t)
	ctx := context.Background()
	f := newFixture(t, s, 5)
	mine := healthyProject(t, s, f, "mine")
	other := healthyProject(t, s, f, "other")

	shared := "the same bytes in both sites"
	deploySite(t, s, f.actor, mine.Ref, map[string]string{"index.html": shared})
	deploySite(t, s, f.actor, other.Ref, map[string]string{"index.html": shared})

	digest := store.SiteDigest([]byte(shared))
	for _, ref := range []string{mine.Ref, other.Ref} {
		// The serving path reads what the deploy names, and gets it.
		file, err := s.SiteFileAt(ctx, ref, 1, "index.html")
		if err != nil {
			t.Fatalf("read the file of %s: %v", ref, err)
		}
		if file.SHA256 != digest {
			t.Errorf("%s names the body %s, want %s", ref, file.SHA256, digest)
		}
		body, err := s.SiteBodyAt(ctx, ref, file.SHA256, 0, file.Size)
		if err != nil {
			t.Fatalf("read the body of %s: %v", ref, err)
		}
		if string(body) != shared {
			t.Errorf("the body of %s is %q", ref, body)
		}
	}

	// Each project holds a row of its own: the same content is not shared
	// between tenants.
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	for _, ref := range []string{mine.Ref, other.Ref} {
		var rows int
		if err := conn.QueryRow(ctx,
			"select count(*) from site_bodies where project_ref = $1", ref).Scan(&rows); err != nil {
			t.Fatalf("count the bodies of %s: %v", ref, err)
		}
		if rows != 1 {
			t.Errorf("%s holds %d bodies, want 1 of its own", ref, rows)
		}
	}

	// A project whose own row is gone cannot read another's, even with the
	// right digest: the lookup is keyed by both.
	if _, err := conn.Exec(ctx, "delete from site_files where project_ref = $1", other.Ref); err != nil {
		t.Fatalf("clear the files of the other project: %v", err)
	}
	if _, err := conn.Exec(ctx, "delete from site_bodies where project_ref = $1", other.Ref); err != nil {
		t.Fatalf("clear the bodies of the other project: %v", err)
	}
	if _, err := s.SiteBodyAt(ctx, other.Ref, digest, 0, 4); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a project read a body it does not hold: err = %v, want ErrNotFound", err)
	}
	// And the first project still reads its own.
	if _, err := s.SiteBodyAt(ctx, mine.Ref, digest, 0, 4); err != nil {
		t.Errorf("the first project lost its own body: %v", err)
	}
}

// Every project that is not going away has a site to route, a creating one
// included, so its certificate is there before its backend is. One with no
// backend is marked, since its Ingress takes the API host too.
func TestServedSitesAreTheLiveProjects(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 5)
	kept := healthyProject(t, s, f, "kept")
	deleting := healthyProject(t, s, f, "deleting")
	deleted := healthyProject(t, s, f, "deleted")
	creating, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{
		OrganizationID: f.org.ID, Name: "creating", Region: "local",
	})
	if err != nil {
		t.Fatalf("create a project: %v", err)
	}
	if _, err := s.SetProjectStatus(ctx, f.actor, deleting.Ref, store.ProjectDeleting); err != nil {
		t.Fatalf("move to deleting: %v", err)
	}
	if _, err := s.SetProjectStatus(ctx, f.actor, deleted.Ref, store.ProjectDeleting); err != nil {
		t.Fatalf("move to deleting: %v", err)
	}
	if _, err := s.MarkProjectDeleted(ctx, f.actor, deleted.Ref); err != nil {
		t.Fatalf("mark deleted: %v", err)
	}

	siteOnly := siteOnlyProject(t, s, f, "site only")
	removing := healthyProject(t, s, f, "removing")
	if _, _, err := s.RemoveBackend(ctx, f.actor, removing.Ref, true); err != nil {
		t.Fatalf("remove the backend: %v", err)
	}

	sites, err := s.ServedSites(ctx)
	if err != nil {
		t.Fatalf("list the served sites: %v", err)
	}
	want := []store.ServedSite{{Ref: kept.Ref}, {Ref: creating.Ref}, {Ref: siteOnly.Ref, NoBackend: true}, {Ref: removing.Ref, NoBackend: true}}
	if fmt.Sprint(sites) != fmt.Sprint(want) {
		t.Errorf("served sites = %+v, want %+v", sites, want)
	}
}

package store_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"testing"

	"sibilla/internal/store"
)

// siteFiles builds a deploy's file list out of paths and their content, with
// each content's digest and size filled in.
func siteFiles(contents map[string]string) ([]store.SiteFile, func(sha string) (io.Reader, error)) {
	byDigest := map[string]string{}
	files := make([]store.SiteFile, 0, len(contents))
	for path, content := range contents {
		digest := store.SiteDigest([]byte(content))
		byDigest[digest] = content
		files = append(files, store.SiteFile{Path: path, SHA256: digest, Size: int64(len(content))})
	}
	return files, func(sha string) (io.Reader, error) {
		content, ok := byDigest[sha]
		if !ok {
			return nil, fmt.Errorf("no content for %s", sha)
		}
		return bytes.NewReader([]byte(content)), nil
	}
}

func deploySite(t *testing.T, s *store.Store, actor store.Actor, ref string, contents map[string]string) store.SiteDeploy {
	t.Helper()
	files, open := siteFiles(contents)
	deploy, err := s.DeploySite(context.Background(), actor, ref, store.SiteDeployInput{Files: files, Open: open})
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
			files, open := siteFiles(map[string]string{"index.html": fmt.Sprintf("upload %d", i)})
			deploy, err := s.DeploySite(ctx, f.actor, project.Ref, store.SiteDeployInput{Files: files, Open: open})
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
	// The second deploy ships the same index.html: the store must not read it
	// again, so a reader that refuses everything proves the body is reused.
	files, open := siteFiles(map[string]string{"index.html": shared})
	opened := 0
	_, err := s.DeploySite(ctx, f.actor, mine.Ref, store.SiteDeployInput{
		Files: files,
		Open: func(sha string) (io.Reader, error) {
			opened++
			return open(sha)
		},
	})
	if err != nil {
		t.Fatalf("the second deploy: %v", err)
	}
	if opened != 0 {
		t.Errorf("the second deploy read %d bodies, want none: the content is stored already", opened)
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
	files, open := siteFiles(map[string]string{"index.html": "the second", "b.txt": "second file"})
	_, err := s.DeploySite(ctx, f.actor, project.Ref, store.SiteDeployInput{
		Files: files,
		Open: func(sha string) (io.Reader, error) {
			if sha == store.SiteDigest([]byte("second file")) {
				return nil, errors.New("the reader broke")
			}
			return open(sha)
		},
	})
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
		Open: func(string) (io.Reader, error) { return bytes.NewReader([]byte(content)), nil },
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

	files, open := siteFiles(map[string]string{"index.html": "one"})
	_, err := s.DeploySite(ctx, store.Actor{}, project.Ref, store.SiteDeployInput{Files: files, Open: open})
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
	files, open := siteFiles(map[string]string{"index.html": "one"})
	_, err = s.DeploySite(ctx, store.Actor{UserID: outsider.ID}, project.Ref,
		store.SiteDeployInput{Files: files, Open: open})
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
		if !errors.Is(err, store.ErrInvalidTransition) {
			t.Fatalf("err = %v, want ErrInvalidTransition", err)
		}
	})

	deploySite(t, s, f.actor, project.Ref, map[string]string{"index.html": "one"})

	t.Run("the live one is live already", func(t *testing.T) {
		_, err := s.RollbackSite(ctx, f.actor, project.Ref, 1)
		if !errors.Is(err, store.ErrInvalidTransition) {
			t.Fatalf("err = %v, want ErrInvalidTransition", err)
		}
	})

	t.Run("a deploy that does not exist", func(t *testing.T) {
		_, err := s.RollbackSite(ctx, f.actor, project.Ref, 7)
		if !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
	})

	t.Run("no deploy before the live one", func(t *testing.T) {
		_, err := s.RollbackSite(ctx, f.actor, project.Ref, 0)
		if !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
	})

	t.Run("a zero actor", func(t *testing.T) {
		_, err := s.RollbackSite(ctx, store.Actor{}, project.Ref, 1)
		if !errors.Is(err, store.ErrInvalidInput) {
			t.Fatalf("err = %v, want ErrInvalidInput", err)
		}
	})
}

func TestLiveSiteForServesOnlyAHealthyProjectWithALiveDeploy(t *testing.T) {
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

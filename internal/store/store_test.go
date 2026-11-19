package store_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"sibilla/internal/pgtest"
	"sibilla/internal/store"
)

func TestMain(m *testing.M) {
	os.Exit(pgtest.Main(m))
}

// open gives the test a store on a database of its own.
func open(t *testing.T) *store.Store {
	t.Helper()

	s, _ := openWithURL(t)
	return s
}

// openWithURL also hands back the database URL, for the tests that look at the
// raw rows instead of through the store.
func openWithURL(t *testing.T) (*store.Store, string) {
	t.Helper()

	ctx := context.Background()
	url := pgtest.New(t)
	s, err := store.Open(ctx, url)
	if err != nil {
		t.Fatalf("open the store: %v", err)
	}
	t.Cleanup(s.Close)
	return s, url
}

// deleteProject takes a project through deleting to deleted, the way the engine
// does: deleting is where the namespace goes.
func deleteProject(t *testing.T, s *store.Store, actor store.Actor, ref string) store.Project {
	t.Helper()

	ctx := context.Background()
	if _, err := s.SetProjectStatus(ctx, actor, ref, store.ProjectDeleting); err != nil {
		t.Fatalf("move %s to deleting: %v", ref, err)
	}
	deleted, err := s.MarkProjectDeleted(ctx, actor, ref)
	if err != nil {
		t.Fatalf("delete %s: %v", ref, err)
	}
	return deleted
}

// fixture is a user with an organization and its quota.
type fixture struct {
	user  store.User
	org   store.Organization
	actor store.Actor
}

func newFixture(t *testing.T, s *store.Store, maxProjects int) fixture {
	t.Helper()

	ctx := context.Background()
	user, err := s.CreateUser(ctx, store.SystemActor, "owner@example.com")
	if err != nil {
		t.Fatalf("create the user: %v", err)
	}
	org, err := s.CreateOrganization(ctx, store.Actor{UserID: user.ID}, store.CreateOrganizationParams{
		Slug:        "acme",
		Name:        "Acme",
		OwnerID:     user.ID,
		MaxProjects: maxProjects,
	})
	if err != nil {
		t.Fatalf("create the organization: %v", err)
	}
	return fixture{user: user, org: org, actor: store.Actor{UserID: user.ID}}
}

func TestCreateUser(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	user, err := s.CreateUser(ctx, store.SystemActor, "marco@example.com")
	if err != nil {
		t.Fatalf("create the user: %v", err)
	}
	if user.ID == uuid.Nil {
		t.Error("the user has no id")
	}
	if user.Email != "marco@example.com" {
		t.Errorf("email = %q, want marco@example.com", user.Email)
	}
	if user.CreatedAt.IsZero() {
		t.Error("created_at is zero")
	}
}

func TestCreateUserRefusesADuplicateEmailWhateverItsCase(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	if _, err := s.CreateUser(ctx, store.SystemActor, "Marco@Example.com"); err != nil {
		t.Fatalf("create the user: %v", err)
	}
	_, err := s.CreateUser(ctx, store.SystemActor, "marco@example.com")
	if !errors.Is(err, store.ErrAlreadyExists) {
		t.Fatalf("second create: err = %v, want ErrAlreadyExists", err)
	}
}

func TestCreateUserRefusesSomethingThatIsNotAnEmail(t *testing.T) {
	s := open(t)

	for _, email := range []string{"", "no-at-sign", "two@@example.com", "Name <marco@example.com>"} {
		if _, err := s.CreateUser(context.Background(), store.SystemActor, email); !errors.Is(err, store.ErrInvalidInput) {
			t.Errorf("create %q: err = %v, want ErrInvalidInput", email, err)
		}
	}
}

func TestUserByEmail(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	created, err := s.CreateUser(ctx, store.SystemActor, "marco@example.com")
	if err != nil {
		t.Fatalf("create the user: %v", err)
	}

	found, err := s.UserByEmail(ctx, "MARCO@example.COM")
	if err != nil {
		t.Fatalf("find the user: %v", err)
	}
	if found.ID != created.ID {
		t.Errorf("id = %s, want %s", found.ID, created.ID)
	}

	if _, err := s.UserByEmail(ctx, "nobody@example.com"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown email: err = %v, want ErrNotFound", err)
	}
}

func TestCreateOrganization(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	user, err := s.CreateUser(ctx, store.SystemActor, "owner@example.com")
	if err != nil {
		t.Fatalf("create the user: %v", err)
	}
	org, err := s.CreateOrganization(ctx, store.Actor{UserID: user.ID}, store.CreateOrganizationParams{
		Slug: "acme-corp", Name: "Acme Corp", OwnerID: user.ID, MaxProjects: 5,
	})
	if err != nil {
		t.Fatalf("create the organization: %v", err)
	}
	if org.Slug != "acme-corp" || org.MaxProjects != 5 {
		t.Errorf("org = %+v, want slug acme-corp and 5 projects", org)
	}

	found, err := s.OrganizationBySlug(ctx, "acme-corp")
	if err != nil {
		t.Fatalf("find the organization: %v", err)
	}
	if found.ID != org.ID {
		t.Errorf("id = %s, want %s", found.ID, org.ID)
	}

	memberships, err := s.OrganizationsForUser(ctx, user.ID)
	if err != nil {
		t.Fatalf("list the organizations: %v", err)
	}
	if len(memberships) != 1 {
		t.Fatalf("memberships = %d, want 1", len(memberships))
	}
	if memberships[0].Role != store.RoleOwner {
		t.Errorf("role = %q, want owner", memberships[0].Role)
	}
	if memberships[0].MaxProjects != 5 {
		t.Errorf("max_projects = %d, want 5", memberships[0].MaxProjects)
	}
}

func TestCreateOrganizationRefusesABadSlug(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	user, err := s.CreateUser(ctx, store.SystemActor, "owner@example.com")
	if err != nil {
		t.Fatalf("create the user: %v", err)
	}
	for _, slug := range []string{"", "A", "Upper-Case", "-leading", "trailing-", "with_underscore"} {
		_, err := s.CreateOrganization(ctx, store.Actor{UserID: user.ID}, store.CreateOrganizationParams{
			Slug: slug, Name: "Org", OwnerID: user.ID, MaxProjects: 1,
		})
		if !errors.Is(err, store.ErrInvalidInput) {
			t.Errorf("slug %q: err = %v, want ErrInvalidInput", slug, err)
		}
	}
}

func TestCreateOrganizationRefusesATakenSlug(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	user, err := s.CreateUser(ctx, store.SystemActor, "owner@example.com")
	if err != nil {
		t.Fatalf("create the user: %v", err)
	}
	params := store.CreateOrganizationParams{Slug: "acme", Name: "Acme", OwnerID: user.ID, MaxProjects: 1}
	if _, err := s.CreateOrganization(ctx, store.Actor{UserID: user.ID}, params); err != nil {
		t.Fatalf("create the organization: %v", err)
	}
	if _, err := s.CreateOrganization(ctx, store.Actor{UserID: user.ID}, params); !errors.Is(err, store.ErrAlreadyExists) {
		t.Errorf("second create: err = %v, want ErrAlreadyExists", err)
	}
}

func TestAddOrganizationMember(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	f := newFixture(t, s, 3)
	invitee, err := s.CreateUser(ctx, store.SystemActor, "member@example.com")
	if err != nil {
		t.Fatalf("create the invitee: %v", err)
	}

	if err := s.AddOrganizationMember(ctx, f.actor, f.org.ID, invitee.ID, store.RoleMember); err != nil {
		t.Fatalf("add the member: %v", err)
	}

	memberships, err := s.OrganizationsForUser(ctx, invitee.ID)
	if err != nil {
		t.Fatalf("list the organizations: %v", err)
	}
	if len(memberships) != 1 || memberships[0].ID != f.org.ID {
		t.Fatalf("memberships = %+v, want the one organization", memberships)
	}
	if memberships[0].Role != store.RoleMember {
		t.Errorf("role = %q, want member", memberships[0].Role)
	}

	if err := s.AddOrganizationMember(ctx, f.actor, f.org.ID, invitee.ID, store.RoleMember); !errors.Is(err, store.ErrAlreadyExists) {
		t.Errorf("adding twice: err = %v, want ErrAlreadyExists", err)
	}
}

func TestAddOrganizationMemberRefusesAnUnknownRole(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	f := newFixture(t, s, 3)
	if err := s.AddOrganizationMember(ctx, f.actor, f.org.ID, f.user.ID, "admin"); !errors.Is(err, store.ErrInvalidInput) {
		t.Errorf("err = %v, want ErrInvalidInput", err)
	}
}

func TestCreateProject(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	f := newFixture(t, s, 3)
	project, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{
		OrganizationID: f.org.ID, Name: "first", Region: "eu-west",
	})
	if err != nil {
		t.Fatalf("create the project: %v", err)
	}
	if len(project.Ref) != 20 {
		t.Fatalf("ref = %q, want 20 letters", project.Ref)
	}
	for _, r := range project.Ref {
		if r < 'a' || r > 'z' {
			t.Fatalf("ref = %q, want lowercase letters only", project.Ref)
		}
	}
	if project.Status != store.ProjectCreating {
		t.Errorf("status = %q, want creating", project.Status)
	}

	found, err := s.ProjectByRef(ctx, project.Ref)
	if err != nil {
		t.Fatalf("find the project: %v", err)
	}
	if found.Name != "first" || found.OrganizationID != f.org.ID {
		t.Errorf("project = %+v, want name first in the organization", found)
	}

	projects, err := s.ProjectsForUser(ctx, f.user.ID)
	if err != nil {
		t.Fatalf("list the projects: %v", err)
	}
	if len(projects) != 1 || projects[0].Ref != project.Ref {
		t.Errorf("projects = %+v, want the one project", projects)
	}
}

func TestCreateProjectRefusesAUserWhoIsNotAMember(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	f := newFixture(t, s, 3)
	outsider, err := s.CreateUser(ctx, store.SystemActor, "outsider@example.com")
	if err != nil {
		t.Fatalf("create the outsider: %v", err)
	}

	_, err = s.CreateProject(ctx, store.Actor{UserID: outsider.ID}, store.CreateProjectParams{
		OrganizationID: f.org.ID, Name: "nope", Region: "eu-west",
	})
	if !errors.Is(err, store.ErrNotMember) {
		t.Fatalf("err = %v, want ErrNotMember", err)
	}
}

func TestCreateProjectRefusesWhenTheQuotaIsFull(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	f := newFixture(t, s, 1)
	params := store.CreateProjectParams{OrganizationID: f.org.ID, Name: "one", Region: "eu-west"}
	if _, err := s.CreateProject(ctx, f.actor, params); err != nil {
		t.Fatalf("create the first project: %v", err)
	}

	params.Name = "two"
	if _, err := s.CreateProject(ctx, f.actor, params); !errors.Is(err, store.ErrQuotaExceeded) {
		t.Fatalf("second create: err = %v, want ErrQuotaExceeded", err)
	}
}

func TestCreateProjectRefusesABadNameOrRegion(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	f := newFixture(t, s, 3)
	cases := []store.CreateProjectParams{
		{OrganizationID: f.org.ID, Name: "  ", Region: "eu-west"},
		{OrganizationID: f.org.ID, Name: "ok", Region: ""},
	}
	for _, params := range cases {
		if _, err := s.CreateProject(ctx, f.actor, params); !errors.Is(err, store.ErrInvalidInput) {
			t.Errorf("params %+v: err = %v, want ErrInvalidInput", params, err)
		}
	}
}

func TestProjectsForUserLeavesOutDeletedProjects(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	f := newFixture(t, s, 3)
	kept, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{
		OrganizationID: f.org.ID, Name: "kept", Region: "eu-west",
	})
	if err != nil {
		t.Fatalf("create the first project: %v", err)
	}
	gone, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{
		OrganizationID: f.org.ID, Name: "gone", Region: "eu-west",
	})
	if err != nil {
		t.Fatalf("create the second project: %v", err)
	}
	deleteProject(t, s, f.actor, gone.Ref)

	projects, err := s.ProjectsForUser(ctx, f.user.ID)
	if err != nil {
		t.Fatalf("list the projects: %v", err)
	}
	if len(projects) != 1 || projects[0].Ref != kept.Ref {
		t.Fatalf("projects = %+v, want only %s", projects, kept.Ref)
	}
}

func TestSetProjectStatusFollowsTheLifecycle(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	f := newFixture(t, s, 3)
	project, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{
		OrganizationID: f.org.ID, Name: "first", Region: "eu-west",
	})
	if err != nil {
		t.Fatalf("create the project: %v", err)
	}

	steps := []store.ProjectStatus{store.ProjectHealthy, store.ProjectUpgrading, store.ProjectHealthy, store.ProjectDeleting}
	for _, status := range steps {
		updated, err := s.SetProjectStatus(ctx, f.actor, project.Ref, status)
		if err != nil {
			t.Fatalf("move to %s: %v", status, err)
		}
		if updated.Status != status {
			t.Fatalf("status = %q, want %q", updated.Status, status)
		}
	}
}

func TestSetProjectStatusRefusesATransitionOutsideTheLifecycle(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	f := newFixture(t, s, 3)
	project, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{
		OrganizationID: f.org.ID, Name: "first", Region: "eu-west",
	})
	if err != nil {
		t.Fatalf("create the project: %v", err)
	}

	// creating cannot jump to upgrading, and nothing goes back to creating.
	for _, status := range []store.ProjectStatus{store.ProjectUpgrading, store.ProjectCreating} {
		if _, err := s.SetProjectStatus(ctx, f.actor, project.Ref, status); !errors.Is(err, store.ErrInvalidTransition) {
			t.Errorf("creating -> %s: err = %v, want ErrInvalidTransition", status, err)
		}
	}

	if _, err := s.SetProjectStatus(ctx, f.actor, project.Ref, store.ProjectHealthy); err != nil {
		t.Fatalf("move to healthy: %v", err)
	}
	// A healthy project does not fail and does not go back to creating.
	for _, status := range []store.ProjectStatus{store.ProjectFailed, store.ProjectCreating, store.ProjectDeleted} {
		if _, err := s.SetProjectStatus(ctx, f.actor, project.Ref, status); !errors.Is(err, store.ErrInvalidTransition) {
			t.Errorf("healthy -> %s: err = %v, want ErrInvalidTransition", status, err)
		}
	}
}

func TestSetProjectStatusRefusesANonMember(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	f := newFixture(t, s, 3)
	project, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{
		OrganizationID: f.org.ID, Name: "first", Region: "eu-west",
	})
	if err != nil {
		t.Fatalf("create the project: %v", err)
	}
	outsider, err := s.CreateUser(ctx, store.SystemActor, "outsider@example.com")
	if err != nil {
		t.Fatalf("create the outsider: %v", err)
	}

	_, err = s.SetProjectStatus(ctx, store.Actor{UserID: outsider.ID}, project.Ref, store.ProjectHealthy)
	if !errors.Is(err, store.ErrNotMember) {
		t.Fatalf("err = %v, want ErrNotMember", err)
	}
}

func TestSetProjectStatusRefusesAnUnknownProject(t *testing.T) {
	s := open(t)

	_, err := s.SetProjectStatus(context.Background(), store.SystemActor, "aaaaaaaaaaaaaaaaaaaa", store.ProjectHealthy)
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestMarkProjectDeletedRefusesAProjectThatIsNotDeleting(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	f := newFixture(t, s, 3)
	for _, status := range []store.ProjectStatus{store.ProjectCreating, store.ProjectHealthy, store.ProjectFailed} {
		project, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{
			OrganizationID: f.org.ID, Name: "first", Region: "eu-west",
		})
		if err != nil {
			t.Fatalf("create the project: %v", err)
		}
		switch status {
		case store.ProjectHealthy:
			if _, err := s.SetProjectStatus(ctx, f.actor, project.Ref, store.ProjectHealthy); err != nil {
				t.Fatalf("move to healthy: %v", err)
			}
		case store.ProjectFailed:
			if _, err := s.SetProjectStatus(ctx, f.actor, project.Ref, store.ProjectFailed); err != nil {
				t.Fatalf("move to failed: %v", err)
			}
		}

		if _, err := s.MarkProjectDeleted(ctx, f.actor, project.Ref); !errors.Is(err, store.ErrInvalidTransition) {
			t.Errorf("%s -> deleted: err = %v, want ErrInvalidTransition", status, err)
		}
	}
}

func TestMarkProjectDeletedKeepsTheRowAndTheRef(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	f := newFixture(t, s, 1)
	project, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{
		OrganizationID: f.org.ID, Name: "first", Region: "eu-west",
	})
	if err != nil {
		t.Fatalf("create the project: %v", err)
	}

	deleted := deleteProject(t, s, f.actor, project.Ref)
	if deleted.Status != store.ProjectDeleted {
		t.Errorf("status = %q, want deleted", deleted.Status)
	}
	if deleted.DeletedAt == nil {
		t.Error("deleted_at is not set")
	}

	found, err := s.ProjectByRef(ctx, project.Ref)
	if err != nil {
		t.Fatalf("find the deleted project: %v", err)
	}
	if found.Ref != project.Ref || found.Status != store.ProjectDeleted {
		t.Errorf("project = %+v, want the deleted row still there", found)
	}

	// The quota counts live projects only, so a new one fits.
	if _, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{
		OrganizationID: f.org.ID, Name: "second", Region: "eu-west",
	}); err != nil {
		t.Fatalf("create a project after the delete: %v", err)
	}

	if _, err := s.MarkProjectDeleted(ctx, f.actor, project.Ref); !errors.Is(err, store.ErrInvalidTransition) {
		t.Errorf("deleting twice: err = %v, want ErrInvalidTransition", err)
	}
}

func TestConcurrentCreatesRespectTheQuota(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	const maxProjects = 3
	f := newFixture(t, s, maxProjects)

	const attempts = 10
	type result struct {
		ref string
		err error
	}
	results := make(chan result, attempts)
	start := make(chan struct{})
	for i := range attempts {
		go func(i int) {
			<-start
			project, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{
				OrganizationID: f.org.ID, Name: "concurrent", Region: "eu-west",
			})
			results <- result{ref: project.Ref, err: err}
		}(i)
	}
	close(start)

	var created []string
	var quotaErrors int
	for range attempts {
		r := <-results
		switch {
		case r.err == nil:
			created = append(created, r.ref)
		case errors.Is(r.err, store.ErrQuotaExceeded):
			quotaErrors++
		default:
			t.Fatalf("create: %v", r.err)
		}
	}

	if len(created) != maxProjects {
		t.Errorf("created = %d projects, want %d", len(created), maxProjects)
	}
	if quotaErrors != attempts-maxProjects {
		t.Errorf("quota errors = %d, want %d", quotaErrors, attempts-maxProjects)
	}

	projects, err := s.ProjectsForUser(ctx, f.user.ID)
	if err != nil {
		t.Fatalf("list the projects: %v", err)
	}
	if len(projects) != maxProjects {
		t.Errorf("projects in the database = %d, want %d", len(projects), maxProjects)
	}
}

func TestIssueTokenStoresOnlyTheHash(t *testing.T) {
	s, url := openWithURL(t)
	ctx := context.Background()

	f := newFixture(t, s, 1)
	token, plaintext, err := s.IssueToken(ctx, f.actor, store.IssueTokenParams{UserID: f.user.ID, Name: "cli"})
	if err != nil {
		t.Fatalf("issue the token: %v", err)
	}
	if len(plaintext) != len("sbp_")+40 {
		t.Fatalf("token = %q, want sbp_ and 40 hex digits", plaintext)
	}
	if plaintext[:4] != "sbp_" {
		t.Fatalf("token = %q, want the sbp_ prefix", plaintext)
	}

	// Every column of every table: the plaintext must be in none of them, and
	// the SHA-256 of it must be in token_hash.
	if where, found := findText(t, url, plaintext); found {
		t.Fatalf("the plaintext token appears in %s", where)
	}
	if !storedAsHash(t, url, plaintext) {
		t.Fatal("access_tokens.token_hash does not hold the SHA-256 of the token")
	}
	if token.ID == uuid.Nil {
		t.Error("the token has no id")
	}
}

func TestAuthenticate(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	f := newFixture(t, s, 1)
	token, plaintext, err := s.IssueToken(ctx, f.actor, store.IssueTokenParams{UserID: f.user.ID, Name: "cli"})
	if err != nil {
		t.Fatalf("issue the token: %v", err)
	}

	user, used, err := s.Authenticate(ctx, plaintext)
	if err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	if user.ID != f.user.ID {
		t.Errorf("user = %s, want %s", user.ID, f.user.ID)
	}
	if used.ID != token.ID {
		t.Errorf("token = %s, want %s", used.ID, token.ID)
	}
	if used.LastUsedAt == nil {
		t.Error("last_used_at was not recorded")
	}

	if _, _, err := s.Authenticate(ctx, "sbp_"+strings.Repeat("0", 40)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown token: err = %v, want ErrNotFound", err)
	}
	if _, _, err := s.Authenticate(ctx, "not-a-token"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("malformed token: err = %v, want ErrNotFound", err)
	}
}

func TestAuthenticateRefusesARevokedToken(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	f := newFixture(t, s, 1)
	token, plaintext, err := s.IssueToken(ctx, f.actor, store.IssueTokenParams{UserID: f.user.ID, Name: "cli"})
	if err != nil {
		t.Fatalf("issue the token: %v", err)
	}
	if err := s.RevokeToken(ctx, f.actor, token.ID); err != nil {
		t.Fatalf("revoke the token: %v", err)
	}

	if _, _, err := s.Authenticate(ctx, plaintext); !errors.Is(err, store.ErrTokenRevoked) {
		t.Errorf("err = %v, want ErrTokenRevoked", err)
	}
}

func TestAuthenticateRefusesAnExpiredToken(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	f := newFixture(t, s, 1)
	past := time.Now().Add(-time.Minute)
	_, plaintext, err := s.IssueToken(ctx, f.actor, store.IssueTokenParams{
		UserID: f.user.ID, Name: "old", ExpiresAt: &past,
	})
	if err != nil {
		t.Fatalf("issue the token: %v", err)
	}

	if _, _, err := s.Authenticate(ctx, plaintext); !errors.Is(err, store.ErrTokenExpired) {
		t.Errorf("err = %v, want ErrTokenExpired", err)
	}
}

func TestRevokeTokenRefusesAnUnknownToken(t *testing.T) {
	s := open(t)

	if err := s.RevokeToken(context.Background(), store.SystemActor, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestRevokeTokenRefusesSomeoneElsesToken(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	f := newFixture(t, s, 1)
	other, err := s.CreateUser(ctx, store.SystemActor, "other@example.com")
	if err != nil {
		t.Fatalf("create the other user: %v", err)
	}
	token, plaintext, err := s.IssueToken(ctx, f.actor, store.IssueTokenParams{UserID: f.user.ID, Name: "cli"})
	if err != nil {
		t.Fatalf("issue the token: %v", err)
	}

	if err := s.RevokeToken(ctx, store.Actor{UserID: other.ID}, token.ID); !errors.Is(err, store.ErrNotAllowed) {
		t.Fatalf("err = %v, want ErrNotAllowed", err)
	}
	// Still usable: the refused revoke changed nothing.
	if _, _, err := s.Authenticate(ctx, plaintext); err != nil {
		t.Fatalf("the token stopped working: %v", err)
	}

	// The system may revoke it, and so may its own user.
	if err := s.RevokeToken(ctx, store.SystemActor, token.ID); err != nil {
		t.Fatalf("the system revokes the token: %v", err)
	}
	if _, _, err := s.Authenticate(ctx, plaintext); !errors.Is(err, store.ErrTokenRevoked) {
		t.Errorf("err = %v, want ErrTokenRevoked", err)
	}
}

func TestIssueTokenRefusesAnotherUsersToken(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	f := newFixture(t, s, 1)
	other, err := s.CreateUser(ctx, store.SystemActor, "other@example.com")
	if err != nil {
		t.Fatalf("create the other user: %v", err)
	}

	_, _, err = s.IssueToken(ctx, f.actor, store.IssueTokenParams{UserID: other.ID, Name: "cli"})
	if !errors.Is(err, store.ErrNotAllowed) {
		t.Fatalf("err = %v, want ErrNotAllowed", err)
	}
}

func TestAuditLogRecordsEachChangeOnce(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	f := newFixture(t, s, 3)
	project, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{
		OrganizationID: f.org.ID, Name: "first", Region: "eu-west",
	})
	if err != nil {
		t.Fatalf("create the project: %v", err)
	}
	if _, err := s.SetProjectStatus(ctx, f.actor, project.Ref, store.ProjectHealthy); err != nil {
		t.Fatalf("move to healthy: %v", err)
	}

	events, err := s.AuditEventsForOrganization(ctx, f.org.ID)
	if err != nil {
		t.Fatalf("list the audit events: %v", err)
	}

	want := []struct {
		action string
		from   string
		to     string
	}{
		{action: "project.status_changed", from: "creating", to: "healthy"},
		{action: "project.created"},
		{action: "organization.created"},
	}
	if len(events) != len(want) {
		t.Fatalf("events = %d (%v), want %d", len(events), actions(events), len(want))
	}
	for i, w := range want {
		e := events[i]
		if e.Action != w.action {
			t.Errorf("event %d action = %q, want %q", i, e.Action, w.action)
		}
		if e.ActorUserID == nil || *e.ActorUserID != f.user.ID {
			t.Errorf("event %d actor = %v, want %s", i, e.ActorUserID, f.user.ID)
		}
		if w.from != "" && (e.Details["from"] != w.from || e.Details["to"] != w.to) {
			t.Errorf("event %d details = %v, want from %s to %s", i, e.Details, w.from, w.to)
		}
	}
	// Newest first.
	if !events[0].At.After(events[1].At) && !events[0].At.Equal(events[1].At) {
		t.Error("the events are not newest first")
	}
}

func TestAuditLogRecordsNothingForAFailedChange(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	f := newFixture(t, s, 1)
	project, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{
		OrganizationID: f.org.ID, Name: "first", Region: "eu-west",
	})
	if err != nil {
		t.Fatalf("create the project: %v", err)
	}
	before, err := s.AuditEventsForOrganization(ctx, f.org.ID)
	if err != nil {
		t.Fatalf("list the audit events: %v", err)
	}

	// A refused transition, a refused create and a refused delete.
	if _, err := s.SetProjectStatus(ctx, f.actor, project.Ref, store.ProjectUpgrading); !errors.Is(err, store.ErrInvalidTransition) {
		t.Fatalf("creating -> upgrading: err = %v, want ErrInvalidTransition", err)
	}
	if _, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{
		OrganizationID: f.org.ID, Name: "over quota", Region: "eu-west",
	}); !errors.Is(err, store.ErrQuotaExceeded) {
		t.Fatalf("over quota: err = %v, want ErrQuotaExceeded", err)
	}
	if err := s.AddOrganizationMember(ctx, f.actor, f.org.ID, uuid.New(), store.RoleMember); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown member: err = %v, want ErrNotFound", err)
	}

	after, err := s.AuditEventsForOrganization(ctx, f.org.ID)
	if err != nil {
		t.Fatalf("list the audit events: %v", err)
	}
	if len(after) != len(before) {
		t.Errorf("events went from %d to %d: a refused change wrote one", len(before), len(after))
	}
}

func actions(events []store.AuditEvent) []string {
	out := make([]string, len(events))
	for i, e := range events {
		out[i] = e.Action
	}
	return out
}

// storedAsHash reports whether token_hash holds the SHA-256 of plaintext.
func storedAsHash(t *testing.T, url, plaintext string) bool {
	t.Helper()

	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect to the test database: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()

	sum := sha256.Sum256([]byte(plaintext))
	var match bool
	if err := conn.QueryRow(ctx,
		"select exists (select 1 from access_tokens where token_hash = $1)", sum[:]).Scan(&match); err != nil {
		t.Fatalf("read token_hash: %v", err)
	}
	return match
}

// findText looks for needle in every text, json and byte column of every table
// and names the first place it finds it.
func findText(t *testing.T, url, needle string) (string, bool) {
	t.Helper()

	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect to the test database: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })

	rows, err := conn.Query(ctx,
		`select table_name, column_name, data_type from information_schema.columns
		 where table_schema = 'public' and data_type in ('text', 'character varying', 'jsonb', 'uuid', 'bytea')
		 order by table_name, column_name`)
	if err != nil {
		t.Fatalf("list the columns: %v", err)
	}
	type column struct{ table, name, dataType string }
	var columns []column
	for rows.Next() {
		var c column
		if err := rows.Scan(&c.table, &c.name, &c.dataType); err != nil {
			t.Fatalf("list the columns: %v", err)
		}
		columns = append(columns, c)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("list the columns: %v", err)
	}
	rows.Close()

	for _, c := range columns {
		var count int
		value := quoteIdentifier(c.name) + "::text"
		if c.dataType == "bytea" {
			// encode(..., 'escape') renders the bytes as they are stored.
			value = fmt.Sprintf("encode(%s, 'escape')", quoteIdentifier(c.name))
		}
		query := fmt.Sprintf("select count(*) from %s where strpos(%s, $1) > 0",
			quoteIdentifier(c.table), value)
		if err := conn.QueryRow(ctx, query, needle).Scan(&count); err != nil {
			t.Fatalf("search %s.%s: %v", c.table, c.name, err)
		}
		if count > 0 {
			return fmt.Sprintf("%s.%s (%d rows)", c.table, c.name, count), true
		}
	}
	return "", false
}

func quoteIdentifier(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// TestEveryOperationRefusesAZeroActor keeps a caller from acting as the system
// without saying so.
func TestEveryOperationRefusesAZeroActor(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	f := newFixture(t, s, 3)
	project, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{
		OrganizationID: f.org.ID, Name: "first", Region: "eu-west",
	})
	if err != nil {
		t.Fatalf("create the project: %v", err)
	}
	token, _, err := s.IssueToken(ctx, f.actor, store.IssueTokenParams{UserID: f.user.ID, Name: "cli"})
	if err != nil {
		t.Fatalf("issue the token: %v", err)
	}

	calls := map[string]func() error{
		"CreateUser": func() error {
			_, err := s.CreateUser(ctx, store.Actor{}, "zero@example.com")
			return err
		},
		"CreateOrganization": func() error {
			_, err := s.CreateOrganization(ctx, store.Actor{}, store.CreateOrganizationParams{
				Slug: "zero", Name: "Zero", OwnerID: f.user.ID, MaxProjects: 1,
			})
			return err
		},
		"AddOrganizationMember": func() error {
			return s.AddOrganizationMember(ctx, store.Actor{}, f.org.ID, f.user.ID, store.RoleMember)
		},
		"IssueToken": func() error {
			_, _, err := s.IssueToken(ctx, store.Actor{}, store.IssueTokenParams{UserID: f.user.ID, Name: "cli"})
			return err
		},
		"RevokeToken": func() error {
			return s.RevokeToken(ctx, store.Actor{}, token.ID)
		},
		"CreateProject": func() error {
			_, err := s.CreateProject(ctx, store.Actor{}, store.CreateProjectParams{
				OrganizationID: f.org.ID, Name: "second", Region: "eu-west",
			})
			return err
		},
		"SetProjectStatus": func() error {
			_, err := s.SetProjectStatus(ctx, store.Actor{}, project.Ref, store.ProjectHealthy)
			return err
		},
		"MarkProjectDeleted": func() error {
			_, err := s.MarkProjectDeleted(ctx, store.Actor{}, project.Ref)
			return err
		},
	}
	for name, call := range calls {
		if err := call(); !errors.Is(err, store.ErrInvalidInput) {
			t.Errorf("%s with a zero actor: err = %v, want ErrInvalidInput", name, err)
		}
	}

	// Nothing the refusals touched changed.
	found, err := s.ProjectByRef(ctx, project.Ref)
	if err != nil {
		t.Fatalf("find the project: %v", err)
	}
	if found.Status != store.ProjectCreating {
		t.Errorf("status = %q, want creating", found.Status)
	}
}

// TestSystemActorIsAuditedAsSystem is the other half: when nobody is behind a
// change, the audit log says so.
func TestSystemActorIsAuditedAsSystem(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	f := newFixture(t, s, 3)
	if _, err := s.CreateProject(ctx, store.SystemActor, store.CreateProjectParams{
		OrganizationID: f.org.ID, Name: "from the engine", Region: "eu-west",
	}); err != nil {
		t.Fatalf("create the project: %v", err)
	}

	events, err := s.AuditEventsForOrganization(ctx, f.org.ID)
	if err != nil {
		t.Fatalf("list the audit events: %v", err)
	}
	if len(events) == 0 {
		t.Fatal("no audit events")
	}
	event := events[0]
	if event.ActorUserID != nil {
		t.Errorf("actor user = %s, want none for the system", *event.ActorUserID)
	}
	if event.Details["actor"] != "system" {
		t.Errorf("details = %v, want actor system", event.Details)
	}

	// A user's event does not claim to be the system's.
	for _, e := range events[1:] {
		if e.Details["actor"] == "system" {
			t.Errorf("event %s of a user says actor system", e.Action)
		}
	}
}

func TestProjectsByStatus(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	f := newFixture(t, s, 5)
	newProject := func(name string) store.Project {
		t.Helper()
		project, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{
			OrganizationID: f.org.ID, Name: name, Region: "eu-west",
		})
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		return project
	}

	creating := newProject("creating")
	healthy := newProject("healthy")
	deleting := newProject("deleting")
	gone := newProject("gone")
	if _, err := s.SetProjectStatus(ctx, f.actor, healthy.Ref, store.ProjectHealthy); err != nil {
		t.Fatalf("move to healthy: %v", err)
	}
	if _, err := s.SetProjectStatus(ctx, f.actor, deleting.Ref, store.ProjectDeleting); err != nil {
		t.Fatalf("move to deleting: %v", err)
	}
	deleteProject(t, s, f.actor, gone.Ref)

	projects, err := s.ProjectsByStatus(ctx, store.ProjectCreating, store.ProjectDeleting)
	if err != nil {
		t.Fatalf("list by status: %v", err)
	}
	refs := make(map[string]bool, len(projects))
	for _, project := range projects {
		refs[project.Ref] = true
	}
	if len(projects) != 2 || !refs[creating.Ref] || !refs[deleting.Ref] {
		t.Fatalf("projects = %+v, want %s and %s", projects, creating.Ref, deleting.Ref)
	}

	// No status means no rows, not an error.
	none, err := s.ProjectsByStatus(ctx)
	if err != nil || len(none) != 0 {
		t.Fatalf("ProjectsByStatus() = %+v, %v", none, err)
	}
}

func TestSetProjectStatusWithReasonRecordsIt(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	f := newFixture(t, s, 3)
	project, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{
		OrganizationID: f.org.ID, Name: "first", Region: "eu-west",
	})
	if err != nil {
		t.Fatalf("create the project: %v", err)
	}
	if _, err := s.SetProjectStatusWithReason(ctx, store.SystemActor, project.Ref,
		store.ProjectFailed, "not ready after 15m0s: job migrate failed"); err != nil {
		t.Fatalf("move to failed: %v", err)
	}

	events, err := s.AuditEventsForOrganization(ctx, f.org.ID)
	if err != nil {
		t.Fatalf("read the audit log: %v", err)
	}
	var found bool
	for _, event := range events {
		if event.Action != "project.status_changed" {
			continue
		}
		found = true
		if event.Details["reason"] != "not ready after 15m0s: job migrate failed" {
			t.Errorf("reason = %v", event.Details["reason"])
		}
		if event.Details["actor"] != "system" || event.ActorUserID != nil {
			t.Errorf("the change is not attributed to the system: %+v", event)
		}
	}
	if !found {
		t.Fatalf("no status change in %+v", events)
	}
}

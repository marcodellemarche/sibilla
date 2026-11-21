package store_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"sibilla/internal/store"
)

// eszipBody is a body shaped like the CLI's bundled upload: the EZBR magic and
// some bytes after it. The platform keeps it whole, so the content does not
// matter beyond being recognisable.
func eszipBody(marker string) []byte {
	return append([]byte("EZBR"), []byte(marker)...)
}

func shaOf(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// healthyProject is a project of the fixture's organization in the status a
// functions route needs.
func healthyProject(t *testing.T, s *store.Store, f fixture, name string) store.Project {
	t.Helper()
	ctx := context.Background()
	project, err := s.CreateProject(ctx, f.actor, store.CreateProjectParams{
		OrganizationID: f.org.ID, Name: name, Region: "eu-west",
	})
	if err != nil {
		t.Fatalf("create the project: %v", err)
	}
	if _, err := s.SetProjectStatus(ctx, f.actor, project.Ref, store.ProjectHealthy); err != nil {
		t.Fatalf("move %s to healthy: %v", project.Ref, err)
	}
	return project
}

func TestCreateFunctionBundleKeepsTheBodyWhole(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "functions")

	body := eszipBody("a bundled function")
	created, err := s.CreateFunctionBundle(ctx, f.actor, project.Ref, store.FunctionBundle{
		Slug:           "hello",
		Name:           "hello",
		VerifyJWT:      boolPointer(true),
		EntrypointPath: "file:///home/user/supabase/functions/hello/index.ts",
		Body:           body,
	})
	if err != nil {
		t.Fatalf("create the function: %v", err)
	}
	if created.Version != 1 {
		t.Errorf("version = %d, want 1", created.Version)
	}
	if created.Status != store.FunctionActive {
		t.Errorf("status = %q, want ACTIVE", created.Status)
	}
	if created.EzbrSha256 != shaOf(body) {
		t.Errorf("ezbr_sha256 = %q, want the SHA-256 of the body %q", created.EzbrSha256, shaOf(body))
	}

	stored, err := s.FunctionBody(ctx, project.Ref, "hello")
	if err != nil {
		t.Fatalf("read the body: %v", err)
	}
	if string(stored) != string(body) {
		t.Errorf("the stored body is %q, want %q", stored, body)
	}
}

func TestUpdateFunctionBundleBumpsTheVersion(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "functions")

	if _, err := s.CreateFunctionBundle(ctx, f.actor, project.Ref, store.FunctionBundle{
		Slug: "hello", Name: "hello", Body: eszipBody("one"),
	}); err != nil {
		t.Fatalf("create the function: %v", err)
	}
	updated, err := s.UpdateFunctionBundle(ctx, f.actor, project.Ref, "hello", store.FunctionBundle{
		Slug: "hello", Name: "hello", Body: eszipBody("two"),
	})
	if err != nil {
		t.Fatalf("update the function: %v", err)
	}
	if updated.Version != 2 {
		t.Errorf("version = %d after one update, want 2", updated.Version)
	}
	if updated.EzbrSha256 != shaOf(eszipBody("two")) {
		t.Errorf("ezbr_sha256 = %q, want the digest of the new body", updated.EzbrSha256)
	}
}

func TestCreateFunctionBundleRefusesATakenSlug(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "functions")

	bundle := store.FunctionBundle{Slug: "hello", Name: "hello", Body: eszipBody("one")}
	if _, err := s.CreateFunctionBundle(ctx, f.actor, project.Ref, bundle); err != nil {
		t.Fatalf("create the function: %v", err)
	}
	_, err := s.CreateFunctionBundle(ctx, f.actor, project.Ref, bundle)
	if !errors.Is(err, store.ErrAlreadyExists) {
		t.Fatalf("second create: err = %v, want ErrAlreadyExists", err)
	}
}

func TestDeployFunctionSourcesKeepsTheFilesUnderTheirUploadedPaths(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "functions")

	files := map[string][]byte{
		"supabase/functions/withlib/index.ts":  []byte(`import { answer } from "../_shared/answer.ts"`),
		"supabase/functions/_shared/answer.ts": []byte(`export const answer = () => "hi"`),
	}
	deployed, err := s.DeployFunctionSources(ctx, f.actor, project.Ref, store.FunctionSources{
		Slug:           "withlib",
		Name:           "withlib",
		EntrypointPath: "supabase/functions/withlib/index.ts",
		StaticPatterns: []string{"supabase/functions/withlib/index.html"},
		Files:          files,
	})
	if err != nil {
		t.Fatalf("deploy the sources: %v", err)
	}
	if deployed.EzbrSha256 != "" {
		t.Errorf("ezbr_sha256 = %q for a sources deploy, want empty", deployed.EzbrSha256)
	}
	if len(deployed.StaticPatterns) != 1 {
		t.Errorf("static patterns = %v, want the one uploaded", deployed.StaticPatterns)
	}

	stored, err := s.FunctionFiles(ctx, project.Ref, "withlib")
	if err != nil {
		t.Fatalf("read the files: %v", err)
	}
	if len(stored) != len(files) {
		t.Fatalf("stored %d files, want %d: %v", len(stored), len(files), stored)
	}
	for path, body := range files {
		if string(stored[path]) != string(body) {
			t.Errorf("%s = %q, want %q", path, stored[path], body)
		}
	}

	// A bundled redeploy replaces the sources: a function is served one way.
	if _, err := s.UpdateFunctionBundle(ctx, f.actor, project.Ref, "withlib", store.FunctionBundle{
		Slug: "withlib", Name: "withlib", Body: eszipBody("bundled now"),
	}); err != nil {
		t.Fatalf("redeploy as a bundle: %v", err)
	}
	after, err := s.FunctionFiles(ctx, project.Ref, "withlib")
	if err != nil {
		t.Fatalf("read the files after the bundled deploy: %v", err)
	}
	if len(after) != 0 {
		t.Errorf("the bundled deploy left %d source files behind: %v", len(after), after)
	}
	if _, err := s.FunctionBody(ctx, project.Ref, "withlib"); err != nil {
		t.Errorf("the bundled body is not there: %v", err)
	}
}

func TestFunctionBySlugAndTheListLeaveOutARemovedFunction(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "functions")

	for _, slug := range []string{"one", "two"} {
		if _, err := s.CreateFunctionBundle(ctx, f.actor, project.Ref, store.FunctionBundle{
			Slug: slug, Name: slug, Body: eszipBody(slug),
		}); err != nil {
			t.Fatalf("create %s: %v", slug, err)
		}
	}

	removed, err := s.DeleteFunction(ctx, f.actor, project.Ref, "one")
	if err != nil {
		t.Fatalf("delete one: %v", err)
	}
	if removed.Status != store.FunctionRemoved {
		t.Errorf("status = %q, want REMOVED", removed.Status)
	}
	if removed.Version != 1 {
		t.Errorf("version = %d, want the version it had", removed.Version)
	}

	functions, err := s.FunctionsForProject(ctx, project.Ref)
	if err != nil {
		t.Fatalf("list the functions: %v", err)
	}
	if len(functions) != 1 || functions[0].Slug != "two" {
		t.Fatalf("list = %+v, want only two", functions)
	}
	if _, err := s.FunctionBySlug(ctx, project.Ref, "one"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("reading a removed function: err = %v, want ErrNotFound", err)
	}
	// A removed function keeps no code.
	if _, err := s.FunctionBody(ctx, project.Ref, "one"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("reading the body of a removed function: err = %v, want ErrNotFound", err)
	}
	// Deploying it again brings it back, one version on.
	again, err := s.CreateFunctionBundle(ctx, f.actor, project.Ref, store.FunctionBundle{
		Slug: "one", Name: "one", Body: eszipBody("back"),
	})
	if err != nil {
		t.Fatalf("redeploy the removed function: %v", err)
	}
	if again.Status != store.FunctionActive {
		t.Errorf("status = %q after a redeploy, want ACTIVE", again.Status)
	}
	if again.Version != 2 {
		t.Errorf("version = %d after a redeploy, want 2", again.Version)
	}
}

func TestFunctionWritesAreAuditedWithoutTheCode(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "functions")

	body := eszipBody("a-body-the-audit-log-must-not-hold")
	if _, err := s.CreateFunctionBundle(ctx, f.actor, project.Ref, store.FunctionBundle{
		Slug: "hello", Name: "hello", Body: body,
	}); err != nil {
		t.Fatalf("create the function: %v", err)
	}
	if _, err := s.UpdateFunctionBundle(ctx, f.actor, project.Ref, "hello", store.FunctionBundle{
		Slug: "hello", Name: "hello", Body: eszipBody("another-body"),
	}); err != nil {
		t.Fatalf("update the function: %v", err)
	}
	if _, err := s.DeployFunctionSources(ctx, f.actor, project.Ref, store.FunctionSources{
		Slug:  "sources",
		Name:  "sources",
		Files: map[string][]byte{"supabase/functions/sources/index.ts": []byte(`Deno.serve(() => new Response("a-source-must-not-be-audited"))`)},
	}); err != nil {
		t.Fatalf("deploy the sources: %v", err)
	}
	if _, err := s.DeleteFunction(ctx, f.actor, project.Ref, "hello"); err != nil {
		t.Fatalf("delete the function: %v", err)
	}

	events, err := s.AuditEventsForOrganization(ctx, f.org.ID)
	if err != nil {
		t.Fatalf("list the audit events: %v", err)
	}
	seen := map[string]map[string]any{}
	for _, event := range events {
		if !strings.HasPrefix(event.Action, "function.") {
			continue
		}
		seen[event.Action] = event.Details
		for _, forbidden := range []string{"a-body-the-audit-log-must-not-hold", "another-body", "a-source-must-not-be-audited", "EZBR"} {
			if strings.Contains(detailsText(event.Details), forbidden) {
				t.Errorf("the %s event carries %q: %v", event.Action, forbidden, event.Details)
			}
		}
	}
	want := map[string]string{
		"function.created":  "hello",
		"function.deployed": "hello",
		"function.deleted":  "hello",
	}
	for action, slug := range want {
		details, ok := seen[action]
		if !ok {
			t.Fatalf("no %s event, saw %v", action, actions(events))
		}
		if details["slug"] != slug {
			t.Errorf("%s slug = %v, want %s", action, details["slug"], slug)
		}
		if _, ok := details["version"]; !ok {
			t.Errorf("%s has no version: %v", action, details)
		}
	}
	if _, ok := seen["function.created"]; !ok {
		t.Errorf("no function.created event")
	}
	if seen["function.created"]["mode"] != "bundle" {
		t.Errorf("function.created mode = %v, want bundle", seen["function.created"]["mode"])
	}
}

// detailsText is the audit details as one string, so a test can search it.
func detailsText(details map[string]any) string {
	parts := make([]string, 0, len(details))
	for key, value := range details {
		parts = append(parts, key+"="+toString(value))
	}
	return strings.Join(parts, " ")
}

func toString(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

func TestFunctionWritesRefuseAnotherOrganizationsProject(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "functions")

	other := newFixtureFor(t, s, "other@example.com", "other", 3)
	if _, err := s.CreateFunctionBundle(ctx, other.actor, project.Ref, store.FunctionBundle{
		Slug: "hello", Name: "hello", Body: eszipBody("mine"),
	}); !errors.Is(err, store.ErrNotMember) {
		t.Fatalf("create on another organization's project: err = %v, want ErrNotMember", err)
	}
	// The function the owner stored is not touched, and no event was written.
	if _, err := s.FunctionBySlug(ctx, project.Ref, "hello"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the refused write stored something: %v", err)
	}
	events, err := s.AuditEventsForOrganization(ctx, f.org.ID)
	if err != nil {
		t.Fatalf("list the audit events: %v", err)
	}
	for _, event := range events {
		if strings.HasPrefix(event.Action, "function.") {
			t.Errorf("a refused write was audited: %s %v", event.Action, event.Details)
		}
	}
}

func TestUpdateFunctionMetadataDoesNotMoveTheVersion(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "functions")

	if _, err := s.CreateFunctionBundle(ctx, f.actor, project.Ref, store.FunctionBundle{
		Slug: "hello", Name: "hello", EntrypointPath: "file:///old/index.ts", Body: eszipBody("one"),
	}); err != nil {
		t.Fatalf("create the function: %v", err)
	}

	updated, err := s.UpdateFunctionMetadata(ctx, f.actor, project.Ref, []store.FunctionMetadata{{
		Slug:           "hello",
		Name:           "hello",
		EntrypointPath: "supabase/functions/hello/index.ts",
		VerifyJWT:      boolPointer(false),
	}})
	if err != nil {
		t.Fatalf("bulk update: %v", err)
	}
	if len(updated) != 1 {
		t.Fatalf("bulk update returned %d functions, want 1", len(updated))
	}
	if updated[0].Version != 1 {
		t.Errorf("version = %d after a bulk update, want 1", updated[0].Version)
	}
	if updated[0].EntrypointPath != "supabase/functions/hello/index.ts" {
		t.Errorf("entrypoint = %q, want the new one", updated[0].EntrypointPath)
	}
	if updated[0].VerifyJWT == nil || *updated[0].VerifyJWT {
		t.Errorf("verify_jwt = %v, want false", updated[0].VerifyJWT)
	}
}

// newFixtureFor is newFixture with the email and the organization slug a test
// picks, so one database can hold two organizations.
func newFixtureFor(t *testing.T, s *store.Store, email, slug string, maxProjects int) fixture {
	t.Helper()
	ctx := context.Background()
	user, err := s.CreateUser(ctx, store.SystemActor, email)
	if err != nil {
		t.Fatalf("create the user: %v", err)
	}
	org, err := s.CreateOrganization(ctx, store.Actor{UserID: user.ID}, store.CreateOrganizationParams{
		Slug: slug, Name: slug, OwnerID: user.ID, MaxProjects: maxProjects,
	})
	if err != nil {
		t.Fatalf("create the organization: %v", err)
	}
	return fixture{user: user, org: org, actor: store.Actor{UserID: user.ID}}
}

func boolPointer(value bool) *bool { return &value }

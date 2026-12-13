package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"sibilla/internal/engine"
	"sibilla/internal/store"
)

// healthyProjectWithToken creates a project through the routes and moves it to
// healthy, which is where the auth config routes work.
func healthyProjectWithToken(t *testing.T, handler http.Handler, s *store.Store, token, slug, name string) projectResponse {
	t.Helper()
	created := createProject(t, handler, token, slug, name)
	if _, err := s.SetProjectStatus(context.Background(), store.SystemActor, created.Ref, store.ProjectHealthy); err != nil {
		t.Fatalf("move %s to healthy: %v", created.Ref, err)
	}
	return created
}

func TestAuthConfigGetAnswersTheSiteURLBeforeAnyChange(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")

	rec := do(t, handler, http.MethodGet, "/v1/projects/"+created.Ref+"/config/auth", token, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET config/auth = %d: %s", rec.Code, rec.Body.String())
	}
	body := decodeJSON[map[string]any](t, rec)

	// A project whose owner set nothing signs in from its site and lands back
	// on it; the project URL may finish a sign-in too.
	site := "https://" + created.Ref + ".site." + testProjectDomain
	project := "https://" + created.Ref + "." + testProjectDomain
	if body["site_url"] != site {
		t.Errorf("site_url = %v, want the site URL %q", body["site_url"], site)
	}
	if want := site + "/**," + project; body["uri_allow_list"] != want {
		t.Errorf("uri_allow_list = %v, want %q", body["uri_allow_list"], want)
	}

	// The fixed settings the values template gives every project, with the
	// value it gives them.
	for name, want := range map[string]any{
		"disable_signup":                   false,
		"external_email_enabled":           true,
		"external_anonymous_users_enabled": false,
		"mailer_autoconfirm":               false,
		"external_phone_enabled":           false,
	} {
		got, ok := body[name]
		if !ok {
			t.Errorf("%s is missing from the answer: %+v", name, body)
			continue
		}
		if got != want {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	// 1s is the smallest whole number of seconds, which is what the schema's
	// integer field can carry.
	if got := body["smtp_max_frequency"]; got != float64(1) {
		t.Errorf("smtp_max_frequency = %v, want 1", got)
	}
	// Nothing invented: the fields the platform does not set are absent.
	if got := body["mailer_otp_exp"]; got != float64(86400) {
		t.Errorf("mailer_otp_exp = %v, want 86400", got)
	}
	for _, absent := range []string{"jwt_exp", "smtp_host", "external_google_enabled"} {
		if _, ok := body[absent]; ok {
			t.Errorf("%s is in the answer, and the platform sets no such setting: %+v", absent, body)
		}
	}
}

func TestAuthConfigFixedSettingsMatchTheTemplate(t *testing.T) {
	// The answer's fixed part is built from fixedAuthValues, which is the same
	// list the values template renders, so the two cannot drift.
	for name, want := range map[string]string{
		"GOTRUE_DISABLE_SIGNUP":                   "false",
		"GOTRUE_EXTERNAL_EMAIL_ENABLED":           "true",
		"GOTRUE_EXTERNAL_ANONYMOUS_USERS_ENABLED": "false",
		"GOTRUE_MAILER_AUTOCONFIRM":               "false",
		"GOTRUE_EXTERNAL_PHONE_ENABLED":           "false",
		"GOTRUE_SMTP_MAX_FREQUENCY":               "1s",
	} {
		if got := fixedAuthValues[name]; got != want {
			t.Errorf("fixedAuthValues[%s] = %q, want %q", name, got, want)
		}
	}
	response, err := fixedAuthResponse()
	if err != nil {
		t.Fatalf("fixedAuthResponse: %v", err)
	}
	if response.DisableSignup || !response.ExternalEmailEnabled || response.ExternalAnonymousUsersEnabled ||
		response.MailerAutoconfirm || response.ExternalPhoneEnabled || response.SMTPMaxFrequency != 1 {
		t.Errorf("the fixed answer is %+v", response)
	}
}

func TestAuthConfigPatchWritesAndAnswers(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")

	body := `{"site_url":"https://app.example.test","uri_allow_list":"https://app.example.test/**"}`
	rec := do(t, handler, http.MethodPatch, "/v1/projects/"+created.Ref+"/config/auth", token, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH config/auth = %d: %s", rec.Code, rec.Body.String())
	}
	patched := decodeJSON[map[string]any](t, rec)
	if patched["site_url"] != "https://app.example.test" {
		t.Errorf("the PATCH answer says site_url = %v", patched["site_url"])
	}
	if patched["uri_allow_list"] != "https://app.example.test/**" {
		t.Errorf("the PATCH answer says uri_allow_list = %v", patched["uri_allow_list"])
	}

	// GET agrees with the PATCH answer, field for field.
	got := decodeJSON[map[string]any](t,
		do(t, handler, http.MethodGet, "/v1/projects/"+created.Ref+"/config/auth", token, ""))
	for name, want := range patched {
		if got[name] != want {
			t.Errorf("GET says %s = %v, the PATCH answered %v", name, got[name], want)
		}
	}

	// The change moved the revision and left it pending: nothing has applied it.
	settings, err := s.ProjectAuthSettings(context.Background(), created.Ref)
	if err != nil {
		t.Fatalf("read the settings: %v", err)
	}
	if settings.Revision != 1 || settings.AppliedRevision != 0 {
		t.Errorf("revision = %d applied = %d, want 1 and 0", settings.Revision, settings.AppliedRevision)
	}

	// The audit row names the fields, never their values.
	events, err := s.AuditEventsForOrganization(context.Background(), org.ID)
	if err != nil {
		t.Fatalf("read the audit log: %v", err)
	}
	var found bool
	for _, event := range events {
		if event.Action != "project.auth_settings_changed" {
			continue
		}
		found = true
		fields, _ := event.Details["fields"].([]any)
		if len(fields) != 2 {
			t.Errorf("the audit event names %v, want both fields", event.Details["fields"])
		}
		serialized, _ := json.Marshal(event.Details)
		if strings.Contains(string(serialized), "app.example.test") {
			t.Errorf("the audit event carries the values: %s", serialized)
		}
	}
	if !found {
		t.Fatalf("no auth settings event in the audit log: %+v", events)
	}
}

func TestAuthConfigPatchNormalisesTheList(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")

	body := `{"uri_allow_list":" https://a.example.test/** ,, https://b.example.test/x , "}`
	rec := do(t, handler, http.MethodPatch, "/v1/projects/"+created.Ref+"/config/auth", token, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH = %d: %s", rec.Code, rec.Body.String())
	}
	got := decodeJSON[map[string]any](t, rec)
	want := "https://a.example.test/**,https://b.example.test/x"
	if got["uri_allow_list"] != want {
		t.Errorf("uri_allow_list = %v, want the trimmed list %q", got["uri_allow_list"], want)
	}
}

func TestAuthConfigPatchRefusesWhatItCannotSet(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")
	path := "/v1/projects/" + created.Ref + "/config/auth"

	if rec := do(t, handler, http.MethodPatch, path, token,
		`{"site_url":"https://app.example.test","uri_allow_list":"https://app.example.test/**"}`); rec.Code != http.StatusOK {
		t.Fatalf("the first PATCH = %d: %s", rec.Code, rec.Body.String())
	}
	before := decodeJSON[map[string]any](t, do(t, handler, http.MethodGet, path, token, ""))

	tests := []struct {
		name string
		body string
		says string
	}{
		{"a relative site_url", `{"site_url":"/app"}`, "site_url"},
		{"a site_url with another scheme", `{"site_url":"ftp://app.example.test"}`, "site_url"},
		{"a site_url with no host", `{"site_url":"https://"}`, "site_url"},
		{"a site_url with a comma", `{"site_url":"https://a.example.test,b"}`, "site_url"},
		{"an entry that is not a URL", `{"uri_allow_list":"not a url"}`, "uri_allow_list"},
		{"an entry with another scheme", `{"uri_allow_list":"ftp://app.example.test/**"}`, "uri_allow_list"},
		{"an entry that is not a pattern GoTrue compiles", `{"uri_allow_list":"https://["}`, "uri_allow_list"},
		{"a field we do not support", `{"jwt_exp": 7200}`, "jwt_exp"},
		{"two unsupported fields", `{"jwt_exp": 7200, "mailer_autoconfirm": true}`, "jwt_exp, mailer_autoconfirm"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			rec := do(t, handler, http.MethodPatch, path, token, test.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("PATCH %s = %d, want 400: %s", test.body, rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), test.says) {
				t.Errorf("the refusal does not name %q: %s", test.says, rec.Body.String())
			}
			after := decodeJSON[map[string]any](t, do(t, handler, http.MethodGet, path, token, ""))
			if after["site_url"] != before["site_url"] || after["uri_allow_list"] != before["uri_allow_list"] {
				t.Errorf("a refused PATCH changed the settings: %v, want %v", after, before)
			}
		})
	}

	// The project's revision did not move for any of them.
	settings, err := s.ProjectAuthSettings(context.Background(), created.Ref)
	if err != nil {
		t.Fatalf("read the settings: %v", err)
	}
	if settings.Revision != 1 {
		t.Errorf("revision = %d after the refused changes, want 1", settings.Revision)
	}
}

func TestAuthConfigPatchAcceptsWhatGetReports(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")
	path := "/v1/projects/" + created.Ref + "/config/auth"

	current := decodeJSON[map[string]any](t, do(t, handler, http.MethodGet, path, token, ""))
	// A field we do not support, at the value GET reports, is not a change:
	// the CLI sends the whole config, and refusing it would refuse a no-op.
	body, err := json.Marshal(map[string]any{
		"disable_signup":     current["disable_signup"],
		"mailer_autoconfirm": current["mailer_autoconfirm"],
		"site_url":           "https://app.example.test",
	})
	if err != nil {
		t.Fatalf("marshal the body: %v", err)
	}
	rec := do(t, handler, http.MethodPatch, path, token, string(body))
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH with the values GET reports = %d: %s", rec.Code, rec.Body.String())
	}

	// Null is "leave it alone", for every field.
	rec = do(t, handler, http.MethodPatch, path, token, `{"jwt_exp": null, "site_url": null, "uri_allow_list": null}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH with nulls = %d: %s", rec.Code, rec.Body.String())
	}
	got := decodeJSON[map[string]any](t, rec)
	if got["site_url"] != "https://app.example.test" {
		t.Errorf("a null site_url changed the value to %v", got["site_url"])
	}
}

func TestAuthConfigPatchNoOpDoesNotMoveTheRevision(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")
	path := "/v1/projects/" + created.Ref + "/config/auth"

	current := decodeJSON[map[string]any](t, do(t, handler, http.MethodGet, path, token, ""))
	body, _ := json.Marshal(map[string]any{"site_url": current["site_url"], "uri_allow_list": current["uri_allow_list"]})
	if rec := do(t, handler, http.MethodPatch, path, token, string(body)); rec.Code != http.StatusOK {
		t.Fatalf("PATCH with what GET reports = %d: %s", rec.Code, rec.Body.String())
	}
	settings, err := s.ProjectAuthSettings(context.Background(), created.Ref)
	if err != nil {
		t.Fatalf("read the settings: %v", err)
	}
	if settings.Revision != 0 {
		t.Errorf("revision = %d after a no-op, want 0: the auth Deployment would be rolled for nothing", settings.Revision)
	}
}

func TestAuthConfigRoutesRefuseWhatTheyShould(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := createProject(t, handler, token, org.Slug, "first")
	path := "/v1/projects/" + created.Ref + "/config/auth"

	// Still creating: 409 on both routes.
	for _, method := range []string{http.MethodGet, http.MethodPatch} {
		rec := do(t, handler, method, path, token, `{"site_url":"https://app.example.test"}`)
		if rec.Code != http.StatusConflict {
			t.Errorf("%s on a project that is not healthy = %d, want 409: %s", method, rec.Code, rec.Body.String())
		}
	}

	if _, err := s.SetProjectStatus(context.Background(), store.SystemActor, created.Ref, store.ProjectHealthy); err != nil {
		t.Fatalf("move to healthy: %v", err)
	}

	// Another organization's user and an unknown ref are both 404.
	_, otherToken, _ := userWithOrg(t, s, "two@example.com", "two")
	for _, check := range []struct{ path, token string }{
		{path, otherToken},
		{"/v1/projects/cccccccccccccccccccc/config/auth", token},
	} {
		for _, method := range []string{http.MethodGet, http.MethodPatch} {
			rec := do(t, handler, method, check.path, check.token, `{"site_url":"https://app.example.test"}`)
			if rec.Code != http.StatusNotFound {
				t.Errorf("%s %s = %d, want 404", method, check.path, rec.Code)
			}
		}
	}

	// No token at all is 401.
	if rec := do(t, handler, http.MethodGet, path, "", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("GET without a token = %d, want 401", rec.Code)
	}
}

func TestReconcilerAppliesANewerRevisionOnce(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")

	path := "/v1/projects/" + created.Ref + "/config/auth"
	if rec := do(t, handler, http.MethodPatch, path, token,
		`{"site_url":"https://app.example.test","uri_allow_list":"https://app.example.test/**"}`); rec.Code != http.StatusOK {
		t.Fatalf("PATCH = %d: %s", rec.Code, rec.Body.String())
	}

	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0))
	r.reconcile(context.Background())

	applied := fake.authAppliedFor(created.Ref)
	if len(applied) != 1 {
		t.Fatalf("the engine was given the settings %d times, want once: %+v", len(applied), applied)
	}
	if applied[0].SiteURL != "https://app.example.test" || applied[0].URIAllowList != "https://app.example.test/**" {
		t.Errorf("the engine got %+v", applied[0])
	}
	fake.mu.Lock()
	generation := fake.authApplied[len(fake.authApplied)-1].generation
	fake.mu.Unlock()
	if generation != 1 {
		t.Errorf("the upgrade rendered generation %d, want the project's 1", generation)
	}

	settings, err := s.ProjectAuthSettings(context.Background(), created.Ref)
	if err != nil {
		t.Fatalf("read the settings: %v", err)
	}
	if settings.AppliedRevision != settings.Revision || settings.AppliedRevision != 1 {
		t.Errorf("applied = %d of revision %d, want 1 of 1", settings.AppliedRevision, settings.Revision)
	}

	// A second pass has nothing to do.
	r.reconcile(context.Background())
	if got := fake.authAppliedFor(created.Ref); len(got) != 1 {
		t.Errorf("a second pass applied the settings again: %+v", got)
	}

	// The project stayed healthy throughout.
	if project, _ := s.ProjectByRef(context.Background(), created.Ref); project.Status != store.ProjectHealthy {
		t.Errorf("status = %s, want healthy", project.Status)
	}
}

func TestReconcilerLeavesAFailedAuthChangePending(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")

	path := "/v1/projects/" + created.Ref + "/config/auth"
	if rec := do(t, handler, http.MethodPatch, path, token, `{"site_url":"https://app.example.test"}`); rec.Code != http.StatusOK {
		t.Fatalf("PATCH = %d: %s", rec.Code, rec.Body.String())
	}

	fake.setAuthApplyError(engine.ErrNotDeployed)
	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0))
	r.reconcile(context.Background())

	settings, err := s.ProjectAuthSettings(context.Background(), created.Ref)
	if err != nil {
		t.Fatalf("read the settings: %v", err)
	}
	if settings.AppliedRevision != 0 {
		t.Errorf("applied = %d after a failed apply, want 0", settings.AppliedRevision)
	}
	if project, _ := s.ProjectByRef(context.Background(), created.Ref); project.Status != store.ProjectHealthy {
		t.Errorf("status = %s after a failed apply, want healthy", project.Status)
	}

	// The next pass retries and gets it through.
	fake.setAuthApplyError(nil)
	r.reconcile(context.Background())
	settings, err = s.ProjectAuthSettings(context.Background(), created.Ref)
	if err != nil {
		t.Fatalf("read the settings: %v", err)
	}
	if settings.AppliedRevision != 1 {
		t.Errorf("applied = %d after the retry, want 1", settings.AppliedRevision)
	}
	if got := fake.authAppliedFor(created.Ref); len(got) != 2 {
		t.Errorf("the engine was called %d times, want the failed try and the retry", len(got))
	}
}

func TestReconcilerDoesNotMarkARevisionItDidNotApply(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")
	path := "/v1/projects/" + created.Ref + "/config/auth"

	if rec := do(t, handler, http.MethodPatch, path, token, `{"site_url":"https://first.example.test"}`); rec.Code != http.StatusOK {
		t.Fatalf("PATCH = %d", rec.Code)
	}

	// A second change lands while the engine is applying the first: revision 1
	// goes in, and the row must still show revision 2 as pending.
	fake.setOnApply(func() {
		fake.setOnApply(nil)
		if rec := do(t, handler, http.MethodPatch, path, token, `{"site_url":"https://second.example.test"}`); rec.Code != http.StatusOK {
			t.Errorf("the second PATCH = %d", rec.Code)
		}
	})

	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0))
	r.reconcile(context.Background())

	settings, err := s.ProjectAuthSettings(context.Background(), created.Ref)
	if err != nil {
		t.Fatalf("read the settings: %v", err)
	}
	if settings.Revision != 2 {
		t.Fatalf("revision = %d, want 2", settings.Revision)
	}
	if settings.AppliedRevision != 1 {
		t.Fatalf("applied = %d of revision %d, want 1 of 2", settings.AppliedRevision, settings.Revision)
	}

	// The next pass picks up the second change and nothing else.
	r.reconcile(context.Background())
	settings, err = s.ProjectAuthSettings(context.Background(), created.Ref)
	if err != nil {
		t.Fatalf("read the settings: %v", err)
	}
	if settings.AppliedRevision != 2 {
		t.Errorf("applied = %d after the second pass, want 2", settings.AppliedRevision)
	}
	applied := fake.authAppliedFor(created.Ref)
	if len(applied) != 2 {
		t.Fatalf("the engine was called %d times, want twice", len(applied))
	}
	if applied[1].SiteURL != "https://second.example.test" {
		t.Errorf("the second apply was given %+v", applied[1])
	}
}

func TestReconcilerCreateCarriesTheAuthDefault(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := createProject(t, handler, token, org.Slug, "first")

	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0))
	r.reconcile(context.Background())

	// A project created without settings has nothing stored and is installed
	// with the auth default, which is what the values template renders.
	settings, err := s.ProjectAuthSettings(context.Background(), created.Ref)
	if err != nil {
		t.Fatalf("read the settings: %v", err)
	}
	if settings.SiteURL != nil || settings.URIAllowList != nil {
		t.Errorf("a project created without settings has %+v, want nothing stored", settings)
	}

	created0 := fake.createParamsFor(created.Ref)
	if len(created0) != 1 {
		t.Fatalf("Create ran %d times, want once", len(created0))
	}
	site := "https://" + created.Ref + ".site." + testProjectDomain
	project := "https://" + created.Ref + "." + testProjectDomain
	if created0[0].params.Auth.SiteURL != site {
		t.Errorf("Create was given site_url %q, want %q", created0[0].params.Auth.SiteURL, site)
	}
	if want := site + "/**," + project; created0[0].params.Auth.URIAllowList != want {
		t.Errorf("Create was given uri_allow_list %q, want %q", created0[0].params.Auth.URIAllowList, want)
	}
}

func TestReconcilerInstallCarriesSettingsSetBeforeTheInstall(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := createProject(t, handler, token, org.Slug, "first")

	// The owner sets the settings while the project is still coming up: the
	// install that follows must already carry them.
	if _, err := s.SetProjectAuthSettings(context.Background(), store.SystemActor, created.Ref,
		store.ProjectAuthSettingsParams{SiteURL: "https://app.example.test", URIAllowList: "https://app.example.test/**"}); err != nil {
		t.Fatalf("write the settings: %v", err)
	}

	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0))
	r.reconcile(context.Background())

	params := fake.createParamsFor(created.Ref)
	if len(params) != 1 {
		t.Fatalf("Create ran %d times, want once", len(params))
	}
	if params[0].params.Auth.SiteURL != "https://app.example.test" {
		t.Errorf("Create was given %+v, want the settings the owner set", params[0].params.Auth)
	}
}

// TestReconcilerLeavesNothingPendingForAProjectCreatingDuringTheMigration is the
// last clause of item 6: a project that is in `creating` when the migration
// bumps every revision is installed with the new auth default and ends with
// nothing pending, so a later pass does not roll its auth again for nothing.
func TestReconcilerLeavesNothingPendingForAProjectCreatingDuringTheMigration(t *testing.T) {
	handler, s, fake, url := newProjectAPIWithURL(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := createProject(t, handler, token, org.Slug, "first")

	// The migration bumps the revision of every project that is not deleted.
	// This project is created after it ran, so the bump is made here with the
	// statement the migration makes.
	ctx := context.Background()
	if err := bumpAuthRevisions(t, url); err != nil {
		t.Fatalf("bump the revisions: %v", err)
	}
	before, err := s.ProjectAuthSettings(ctx, created.Ref)
	if err != nil {
		t.Fatalf("read the settings: %v", err)
	}
	if !before.Pending() {
		t.Fatalf("a project creating during the migration has nothing pending: %+v", before)
	}

	fake.setStatus(created.Ref, engine.Status{State: engine.StateReady})
	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0))
	// The install carries the new default; the pass after it records that the
	// cluster has that revision.
	r.reconcile(ctx)
	r.reconcile(ctx)

	after, err := s.ProjectAuthSettings(ctx, created.Ref)
	if err != nil {
		t.Fatalf("read the settings: %v", err)
	}
	if after.Pending() {
		t.Fatalf("after the install %s is still pending: revision %d, applied %d",
			created.Ref, after.Revision, after.AppliedRevision)
	}
	// The install carried the new default, not the old one.
	created0 := fake.createParamsFor(created.Ref)
	if len(created0) != 1 {
		t.Fatalf("Create ran %d times, want once", len(created0))
	}
	if want := "https://" + created.Ref + ".site." + testProjectDomain; created0[0].params.Auth.SiteURL != want {
		t.Errorf("the install was given site_url %q, want %q", created0[0].params.Auth.SiteURL, want)
	}
}

// bumpAuthRevisions runs the statement the sites migration makes: every project
// that is not deleted takes the auth default again.
func bumpAuthRevisions(t *testing.T, url string) error {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()
	_, err = conn.Exec(ctx, "update projects set auth_revision = auth_revision + 1 where status <> 'deleted'")
	return err
}

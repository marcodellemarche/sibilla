package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"sibilla/internal/engine"
	"sibilla/internal/store"
)

const notesTemplate = `<h2>Notes</h2><p><a href="{{ .ConfirmationURL }}">Sign in</a></p>`

// theCLIsMailBody is the body supabase 3.2.0's config push sends for a magic
// link subject and template, captured from the CLI itself.
const theCLIsMailBody = `{"mailer_subjects_magic_link":"Sign in to Notes","mailer_templates_magic_link_content":"<a href=\"{{ .ConfirmationURL }}\">Sign in</a>\n"}`

func patchAuth(t *testing.T, handler http.Handler, token, ref, body string) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, handler, http.MethodPatch, "/v1/projects/"+ref+"/config/auth", token, body)
}

func TestAuthConfigAnswersNullMailBeforeAnyChange(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")

	got := decodeJSON[map[string]any](t,
		do(t, handler, http.MethodGet, "/v1/projects/"+created.Ref+"/config/auth", token, ""))
	for _, name := range mailFieldNames() {
		value, present := got[name]
		if !present || value != nil {
			t.Errorf("GET answers %s = %v (present %v), want null: the platform's default", name, value, present)
		}
	}
}

func TestAuthConfigPatchSetsAndClearsTheMail(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")

	body, _ := json.Marshal(map[string]string{
		"smtp_admin_email":                    "notes@app.example.test",
		"smtp_sender_name":                    "Notes",
		"mailer_subjects_magic_link":          "Sign in to Notes",
		"mailer_templates_magic_link_content": notesTemplate,
	})
	rec := patchAuth(t, handler, token, created.Ref, string(body))
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH = %d: %s", rec.Code, rec.Body.String())
	}
	patched := decodeJSON[map[string]any](t, rec)
	got := decodeJSON[map[string]any](t,
		do(t, handler, http.MethodGet, "/v1/projects/"+created.Ref+"/config/auth", token, ""))
	for name, want := range map[string]any{
		"smtp_admin_email":                    "notes@app.example.test",
		"smtp_sender_name":                    "Notes",
		"mailer_subjects_magic_link":          "Sign in to Notes",
		"mailer_templates_magic_link_content": notesTemplate,
		"mailer_subjects_recovery":            nil,
	} {
		if patched[name] != want || got[name] != want {
			t.Errorf("%s: PATCH answered %v, GET %v, want %v", name, patched[name], got[name], want)
		}
	}
	settings, _ := s.ProjectAuthSettings(context.Background(), created.Ref)
	if settings.Revision != 1 {
		t.Errorf("revision = %d after one PATCH, want 1", settings.Revision)
	}

	// Sending it again changes nothing and moves no revision.
	if rec := patchAuth(t, handler, token, created.Ref, string(body)); rec.Code != http.StatusOK {
		t.Fatalf("the same PATCH again = %d: %s", rec.Code, rec.Body.String())
	}
	if again, _ := s.ProjectAuthSettings(context.Background(), created.Ref); again.Revision != 1 {
		t.Errorf("a no-op moved the revision to %d", again.Revision)
	}

	// An empty string is the platform's default again, null leaves it alone.
	rec = patchAuth(t, handler, token, created.Ref,
		`{"smtp_admin_email":"","mailer_templates_magic_link_content":"","smtp_sender_name":null}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("clearing PATCH = %d: %s", rec.Code, rec.Body.String())
	}
	cleared := decodeJSON[map[string]any](t, rec)
	if cleared["smtp_admin_email"] != nil || cleared["mailer_templates_magic_link_content"] != nil {
		t.Errorf("the cleared fields answer %v and %v, want null",
			cleared["smtp_admin_email"], cleared["mailer_templates_magic_link_content"])
	}
	if cleared["smtp_sender_name"] != "Notes" || cleared["mailer_subjects_magic_link"] != "Sign in to Notes" {
		t.Errorf("the fields left alone answer %v and %v", cleared["smtp_sender_name"], cleared["mailer_subjects_magic_link"])
	}
}

func TestAuthConfigPatchTakesTheCLIsMailBody(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")

	rec := patchAuth(t, handler, token, created.Ref, theCLIsMailBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("the CLI's body = %d: %s", rec.Code, rec.Body.String())
	}
	mail, err := s.ProjectMailSettings(context.Background(), created.Ref)
	if err != nil {
		t.Fatalf("read the mail: %v", err)
	}
	if mail.Subjects["magic_link"] != "Sign in to Notes" || !strings.Contains(mail.Templates["magic_link"], "ConfirmationURL") {
		t.Errorf("stored %+v", mail)
	}
}

func TestAuthConfigPatchRefusesBadMail(t *testing.T) {
	handler, s, _ := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")

	for _, one := range []struct {
		name, body, says string
	}{
		{"a template that does not parse", `{"mailer_templates_magic_link_content":"<a href=\"{{ .ConfirmationURL }\">x</a>"}`, "unexpected"},
		{"a template the escaper refuses", `{"mailer_templates_recovery_content":"<a href=\"{{ .ConfirmationURL }}"}`, "mailer_templates_recovery_content"},
		{"a template over the limit", `{"mailer_templates_invite_content":"` + strings.Repeat("a", mailTemplateMaxBytes+1) + `"}`, "longer than"},
		{"a subject that does not parse", `{"mailer_subjects_confirmation":"{{ .Email "}`, "mailer_subjects_confirmation"},
		{"a subject on two lines", `{"mailer_subjects_confirmation":"one\ntwo"}`, "one line"},
		{"a sender that is not an address", `{"smtp_admin_email":"Notes <notes@app.example.test>"}`, "smtp_admin_email"},
		{"a sender that is not a string", `{"smtp_admin_email":42}`, "must be a string"},
		{"a sender name on two lines", `{"smtp_sender_name":"Notes\r\nBcc: x@example.test"}`, "smtp_sender_name"},
	} {
		rec := patchAuth(t, handler, token, created.Ref, one.body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d: %s", one.name, rec.Code, rec.Body.String())
			continue
		}
		if message := decodeJSON[map[string]any](t, rec)["message"]; !strings.Contains(message.(string), one.says) {
			t.Errorf("the refusal of %s does not say %q: %v", one.name, one.says, message)
		}
	}
	if settings, _ := s.ProjectAuthSettings(context.Background(), created.Ref); settings.Revision != 0 {
		t.Errorf("a refused PATCH moved the revision to %d", settings.Revision)
	}
}

func TestReconcilerHandsTheMailToTheEngine(t *testing.T) {
	handler, s, fake := newProjectAPI(t)
	_, token, org := userWithOrg(t, s, "one@example.com", "one")
	created := healthyProjectWithToken(t, handler, s, token, org.Slug, "first")

	body, _ := json.Marshal(map[string]string{
		"site_url":                            "https://app.example.test",
		"smtp_admin_email":                    "notes@app.example.test",
		"mailer_subjects_magic_link":          "Sign in to Notes",
		"mailer_templates_magic_link_content": notesTemplate,
	})
	if rec := patchAuth(t, handler, token, created.Ref, string(body)); rec.Code != http.StatusOK {
		t.Fatalf("PATCH = %d: %s", rec.Code, rec.Body.String())
	}

	r := newReconciler(storeBackend{s}, fake, log.New(io.Discard, "", 0))
	r.reconcile(context.Background())

	applied := fake.authAppliedFor(created.Ref)
	if len(applied) != 1 {
		t.Fatalf("the engine was given the settings %d times, want once: one PATCH is one rollout", len(applied))
	}
	mail := applied[0].Mail
	if applied[0].SiteURL != "https://app.example.test" || mail.SenderEmail != "notes@app.example.test" ||
		mail.Subjects["magic_link"] != "Sign in to Notes" {
		t.Errorf("the engine got %+v", applied[0])
	}
	if applied[0].ProjectName != "first" {
		t.Errorf("the engine got the project name %q", applied[0].ProjectName)
	}
	digest := mail.TemplateDigests["magic_link"]
	if digest != engine.MailTemplateDigest(notesTemplate) || len(mail.TemplateDigests) != 1 {
		t.Errorf("the engine got the template digests %v", mail.TemplateDigests)
	}

	// The internal listener serves the template by that digest, and nothing else.
	internal := newInternalHandler(storeBackend{s}, log.New(io.Discard, "", 0))
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		internal.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}
	served := get(engine.MailTemplatePath(created.Ref, "magic_link", digest))
	if served.Code != http.StatusOK || served.Body.String() != notesTemplate {
		t.Errorf("the template's URL answered %d: %s", served.Code, served.Body.String())
	}
	// A mail the project left to the platform is served as the default in its name.
	_, recovery, err := engine.DefaultMail("recovery", "first")
	if err != nil {
		t.Fatalf("DefaultMail: %v", err)
	}
	served = get(engine.MailTemplatePath(created.Ref, "recovery", engine.MailTemplateDigest(recovery)))
	if served.Code != http.StatusOK || served.Body.String() != recovery {
		t.Errorf("the default recovery template answered %d: %s", served.Code, served.Body.String())
	}
	for _, path := range []string{
		engine.MailTemplatePath(created.Ref, "magic_link", engine.MailTemplateDigest("another one")),
		engine.MailTemplatePath(created.Ref, "magic_link", engine.MailTemplateDigest(strings.Replace(recovery, "Reset", "x", 1))),
		engine.MailTemplatePath(created.Ref, "recovery", digest),
		engine.MailTemplatePath(created.Ref, "nonsense", digest),
		engine.MailTemplatePath("cccccccccccccccccccc", "magic_link", digest),
	} {
		if rec := get(path); rec.Code != http.StatusNotFound {
			t.Errorf("%s answered %d, want 404", path, rec.Code)
		}
	}
	// The public routes do not serve it.
	if rec := do(t, handler, http.MethodGet, engine.MailTemplatePath(created.Ref, "magic_link", digest), "", ""); rec.Code == http.StatusOK {
		t.Errorf("the public listener serves the template")
	}
}

func TestInternalURLIsTheAPIHostOnTheInternalPort(t *testing.T) {
	for apiURL, want := range map[string]string{
		"":                                      "",
		"http://sibilla-api.sibilla-system.svc": "http://sibilla-api.sibilla-system.svc:8081",
		"http://sibilla-api.sibilla-system.svc:80/": "http://sibilla-api.sibilla-system.svc:8081",
	} {
		got, err := internalURLOf(apiURL)
		if err != nil || got != want {
			t.Errorf("internalURLOf(%q) = %q, %v, want %q", apiURL, got, err, want)
		}
	}
	if _, err := internalURLOf("not a url"); err == nil {
		t.Errorf("a URL with no host was taken")
	}
}

// The default mail passes the checks a project's own mail does, whatever the
// project is called, and its sender name is a header a project could set.
func TestDefaultMailPassesTheOwnMailChecks(t *testing.T) {
	for _, name := range []string{"Notes", "<script>alert(1)</script>", "{{ .Token }}", `Notes <a href="`, "Notes\nBcc: x@example"} {
		for _, kind := range engine.MailKinds {
			subject, template, err := engine.DefaultMail(kind, name)
			if err != nil {
				t.Fatalf("DefaultMail(%s, %q): %v", kind, name, err)
			}
			if err := validateHeaderText(subjectField(kind), subject, mailSubjectMaxBytes); err != nil {
				t.Errorf("%q: %v", name, err)
			}
			if err := validateMailTemplate(subjectField(kind), subject, mailSubjectMaxBytes); err != nil {
				t.Errorf("%q: %v", name, err)
			}
			if err := validateMailTemplate(templateField(kind), template, mailTemplateMaxBytes); err != nil {
				t.Errorf("%q: %v", name, err)
			}
		}
		if err := validateHeaderText(senderNameField, engine.DefaultSenderName(name), mailSenderNameMaxBytes); err != nil {
			t.Errorf("%q: %v", name, err)
		}
	}
	if !slices.Equal(engine.MailKinds, store.MailKinds) {
		t.Errorf("the engine has defaults for %v, the store keeps %v", engine.MailKinds, store.MailKinds)
	}
}

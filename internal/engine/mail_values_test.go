package engine

import (
	"reflect"
	"strings"
	"testing"
)

func TestValuesCarryAProjectsOwnMail(t *testing.T) {
	const ref = "abcdefghijklmnopqrst"
	config := devConfig()
	config.InternalURL = "http://sibilla-api.sibilla-system.svc:8081"
	engine := testEngine(t, config)

	settings := testAuthSettings(ref)
	settings.Mail = MailSettings{
		SenderEmail:     "notes@app.example.test",
		SenderName:      "Notes \"the app\"",
		Subjects:        map[string]string{"magic_link": "Sign in to {{ .SiteURL }}", "email_change": "New address"},
		TemplateDigests: map[string]string{"magic_link": "abc123"},
	}
	values, err := engine.values(ref, 1, settings)
	if err != nil {
		t.Fatalf("values: %v", err)
	}
	auth := authConfig(t, values)
	for name, want := range map[string]string{
		"GOTRUE_SMTP_ADMIN_EMAIL":             "notes@app.example.test",
		"GOTRUE_SMTP_SENDER_NAME":             "Notes \"the app\"",
		"GOTRUE_MAILER_SUBJECTS_MAGIC_LINK":   "Sign in to {{ .SiteURL }}",
		"GOTRUE_MAILER_SUBJECTS_EMAIL_CHANGE": "New address",
		"GOTRUE_MAILER_TEMPLATES_MAGIC_LINK":  "http://sibilla-api.sibilla-system.svc:8081/mail-templates/" + ref + "/magic_link/abc123",
	} {
		if got := auth[name]; got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if _, ok := auth["GOTRUE_MAILER_TEMPLATES_RECOVERY"]; ok {
		t.Errorf("a template nobody set is in the values")
	}

	// Without an internal URL a template has nowhere to be served from.
	if _, err := testEngine(t, devConfig()).values(ref, 1, settings); err == nil || !strings.Contains(err.Error(), "internal URL") {
		t.Errorf("values without an internal URL = %v, want a refusal", err)
	}
}

// A project with no mail of its own sends the platform's default in its name.
func TestValuesWithoutMailSendTheDefault(t *testing.T) {
	const ref = "abcdefghijklmnopqrst"
	config := devConfig()
	config.InternalURL = "http://sibilla-api.sibilla-system.svc:8081"
	settings := testAuthSettings(ref)
	settings.ProjectName = "Notes"
	values, err := testEngine(t, config).values(ref, 1, settings)
	if err != nil {
		t.Fatalf("values: %v", err)
	}
	auth := authConfig(t, values)
	if got := auth["GOTRUE_SMTP_SENDER_NAME"]; got != "Notes" {
		t.Errorf("GOTRUE_SMTP_SENDER_NAME = %q, want the project's name", got)
	}
	for _, kind := range MailKinds {
		subject, html, err := DefaultMail(kind, "Notes")
		if err != nil {
			t.Fatalf("DefaultMail(%s): %v", kind, err)
		}
		if got := auth["GOTRUE_MAILER_SUBJECTS_"+strings.ToUpper(kind)]; got != subject {
			t.Errorf("the %s subject is %q, want %q", kind, got, subject)
		}
		want := config.InternalURL + MailTemplatePath(ref, kind, MailTemplateDigest(html))
		if got := auth["GOTRUE_MAILER_TEMPLATES_"+strings.ToUpper(kind)]; got != want {
			t.Errorf("the %s template is %q, want %q", kind, got, want)
		}
	}

	// Without an internal URL the default subjects and sender stay, and GoTrue
	// sends its own body.
	values, err = testEngine(t, devConfig()).values(ref, 1, settings)
	if err != nil {
		t.Fatalf("values without an internal URL: %v", err)
	}
	auth = authConfig(t, values)
	if auth["GOTRUE_MAILER_SUBJECTS_MAGIC_LINK"] != "Sign in to Notes" || auth["GOTRUE_SMTP_SENDER_NAME"] != "Notes" {
		t.Errorf("without an internal URL the defaults are %v", auth)
	}
	for name := range auth {
		if strings.HasPrefix(name, "GOTRUE_MAILER_TEMPLATES_") {
			t.Errorf("without an internal URL the values have %s", name)
		}
	}
}

// A project's own sender name, subject and template each win over the default
// alone, leaving the others to it.
func TestAProjectsOwnMailWinsFieldByField(t *testing.T) {
	const ref = "abcdefghijklmnopqrst"
	config := devConfig()
	config.InternalURL = "http://sibilla-api.sibilla-system.svc:8081"
	engine := testEngine(t, config)
	defaultSubject, defaultHTML, err := DefaultMail("magic_link", "Notes")
	if err != nil {
		t.Fatalf("DefaultMail: %v", err)
	}
	defaultURL := config.InternalURL + MailTemplatePath(ref, "magic_link", MailTemplateDigest(defaultHTML))
	ownURL := config.InternalURL + MailTemplatePath(ref, "magic_link", "abc123")

	for _, test := range []struct {
		field                       string
		mail                        MailSettings
		sender, subject, templateTo string
	}{
		{"sender name", MailSettings{SenderName: "Notes app"}, "Notes app", defaultSubject, defaultURL},
		{"subject", MailSettings{Subjects: map[string]string{"magic_link": "Hi"}}, "Notes", "Hi", defaultURL},
		{"template", MailSettings{TemplateDigests: map[string]string{"magic_link": "abc123"}}, "Notes", defaultSubject, ownURL},
	} {
		settings := testAuthSettings(ref)
		settings.ProjectName = "Notes"
		settings.Mail = test.mail
		values, err := engine.values(ref, 1, settings)
		if err != nil {
			t.Fatalf("%s: values: %v", test.field, err)
		}
		auth := authConfig(t, values)
		if got := auth["GOTRUE_SMTP_SENDER_NAME"]; got != test.sender {
			t.Errorf("%s: the sender name is %q, want %q", test.field, got, test.sender)
		}
		if got := auth["GOTRUE_MAILER_SUBJECTS_MAGIC_LINK"]; got != test.subject {
			t.Errorf("%s: the subject is %q, want %q", test.field, got, test.subject)
		}
		if got := auth["GOTRUE_MAILER_TEMPLATES_MAGIC_LINK"]; got != test.templateTo {
			t.Errorf("%s: the template is %q, want %q", test.field, got, test.templateTo)
		}
	}
}

// Without a project's name there is nothing to put a default in the name of:
// the values are what they were before there were defaults.
func TestValuesWithoutAProjectNameHaveNoDefaultMail(t *testing.T) {
	const ref = "abcdefghijklmnopqrst"
	config := devConfig()
	config.InternalURL = "http://sibilla-api.sibilla-system.svc:8081"
	plain, err := testEngine(t, devConfig()).values(ref, 1, testAuthSettings(ref))
	if err != nil {
		t.Fatalf("values: %v", err)
	}
	empty := testAuthSettings(ref)
	empty.Mail = MailSettings{Subjects: map[string]string{}, TemplateDigests: map[string]string{}}
	withEmpty, err := testEngine(t, config).values(ref, 1, empty)
	if err != nil {
		t.Fatalf("values: %v", err)
	}
	if !reflect.DeepEqual(plain, withEmpty) {
		t.Errorf("empty mail settings changed the values")
	}
	for name := range authConfig(t, plain) {
		if strings.HasPrefix(name, "GOTRUE_MAILER_SUBJECTS_") || strings.HasPrefix(name, "GOTRUE_MAILER_TEMPLATES_") {
			t.Errorf("a project with no name has %s", name)
		}
	}
}

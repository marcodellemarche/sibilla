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

// A project with no mail of its own renders exactly what it rendered before
// there was any.
func TestValuesWithoutMailAreUnchanged(t *testing.T) {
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
			t.Errorf("a project with no mail of its own has %s", name)
		}
	}
}

package engine

import (
	"bytes"
	"html"
	htmltemplate "html/template"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// gotrueMailData is what GoTrue v2.197.0 hands a mail template
// (internal/mailer/templatemailer/templatemailer.go), with made-up values.
func gotrueMailData() map[string]any {
	return map[string]any{
		"SiteURL":         "https://app.example.test",
		"ConfirmationURL": "https://abcdefghijklmnopqrst.example.test/auth/v1/verify?token=pkce_1f2e&type=magiclink&redirect_to=https://app.example.test",
		"Email":           "ada@example.test",
		"NewEmail":        "ada.new@example.test",
		"SendingTo":       "ada@example.test",
		"Token":           "482913",
		"TokenHash":       "1f2e",
		"Data":            map[string]any{},
		"RedirectTo":      "https://app.example.test",
	}
}

// runAsGoTrue parses and runs a subject or a body the way GoTrue does.
func runAsGoTrue(t *testing.T, text string) string {
	t.Helper()
	tmpl, err := htmltemplate.New("").Parse(text)
	if err != nil {
		t.Fatalf("GoTrue cannot parse %q: %v", text, err)
	}
	var out bytes.Buffer
	if err := tmpl.Execute(&out, gotrueMailData()); err != nil {
		t.Fatalf("GoTrue cannot run %q: %v", text, err)
	}
	return out.String()
}

func renderDefaultMail(t *testing.T, kind, name string) (subject, body string) {
	t.Helper()
	subject, body, err := DefaultMail(kind, name)
	if err != nil {
		t.Fatalf("DefaultMail(%s): %v", kind, err)
	}
	return runAsGoTrue(t, subject), runAsGoTrue(t, body)
}

var (
	headingPattern = regexp.MustCompile(`<h1[^>]*>([^<]*)</h1>`)
	hrefPattern    = regexp.MustCompile(`href="([^"]*)"`)
)

func TestDefaultMailsSayTheProjectTheButtonAndTheLifetime(t *testing.T) {
	data := gotrueMailData()
	buttons := map[string]string{
		"magic_link":   "Sign in to Notes",
		"confirmation": "Confirm your email",
		"recovery":     "Reset your password",
		"invite":       "Accept the invite",
		"email_change": "Confirm the new email",
	}
	for _, kind := range MailKinds {
		subject, body := renderDefaultMail(t, kind, "Notes")
		if !strings.Contains(subject, "Notes") {
			t.Errorf("%s: the subject %q does not name the project", kind, subject)
		}
		if heading := headingPattern.FindStringSubmatch(body); heading == nil || heading[1] != "Notes" {
			t.Errorf("%s: the heading is %v, want the project's name", kind, heading)
		}
		hrefs := hrefPattern.FindAllStringSubmatch(body, -1)
		if len(hrefs) == 0 || html.UnescapeString(hrefs[0][1]) != data["ConfirmationURL"] {
			t.Errorf("%s: the button goes to %v, want the confirmation URL", kind, hrefs)
		}
		if !strings.Contains(body, ">"+buttons[kind]+"</a>") {
			t.Errorf("%s: the button does not say %q", kind, buttons[kind])
		}
		if !strings.Contains(body, "work once, for 24 hours.") {
			t.Errorf("%s: the mail does not say the link works once for 24 hours", kind)
		}
		if !strings.Contains(body, ">482913</span>") {
			t.Errorf("%s: the mail has no code", kind)
		}
	}
	if _, body := renderDefaultMail(t, "email_change", "Notes"); !strings.Contains(body, "ada.new@example.test") {
		t.Errorf("the email change mail does not name the new address")
	}
	if _, _, err := DefaultMail("reauthentication", "Notes"); err == nil {
		t.Errorf("a mail with no default rendered one")
	}
}

// The words follow the lifetime GoTrue is given, which is MailLinkLifetime.
func TestTheLifetimeInWordsIsTheConfiguredOne(t *testing.T) {
	values, err := testEngine(t, devConfig()).values("abcdefghijklmnopqrst", 1, testAuthSettings("abcdefghijklmnopqrst"))
	if err != nil {
		t.Fatalf("values: %v", err)
	}
	if got := authConfig(t, values)["GOTRUE_MAILER_OTP_EXP"]; got != "86400" {
		t.Errorf("GOTRUE_MAILER_OTP_EXP = %q, want 86400", got)
	}
	if MailLinkLifetime != 86400*time.Second || lifetimeInWords(MailLinkLifetime) != "24 hours" {
		t.Errorf("MailLinkLifetime is %v, said as %q", MailLinkLifetime, lifetimeInWords(MailLinkLifetime))
	}
	for lifetime, want := range map[time.Duration]string{
		time.Hour:        "1 hour",
		90 * time.Minute: "90 minutes",
		time.Minute:      "1 minute",
		45 * time.Second: "45 seconds",
	} {
		if got := lifetimeInWords(lifetime); got != want {
			t.Errorf("lifetimeInWords(%v) = %q, want %q", lifetime, got, want)
		}
	}
}

func TestAProjectsNameIsTextInTheDefaultMail(t *testing.T) {
	for name, wantSubject := range map[string]string{
		"<script>alert(1)</script>": "Sign in to ＜script>alert(1)＜/script>",
		"{{ .Token }}":              "Sign in to {{ .Token }}",
		`Notes <a href="`:           `Sign in to Notes ＜a href="`,
		"Notes\r\nBcc: x@example":   "Sign in to Notes  Bcc: x@example",
		"Tom & Jerry's {notes}":     "Sign in to Tom & Jerry's {notes}",
	} {
		subject, body := renderDefaultMail(t, "magic_link", name)
		if subject != wantSubject {
			t.Errorf("the subject for %q is %q, want %q", name, subject, wantSubject)
		}
		if strings.Contains(body, "<script>") || strings.Contains(body, `<a href="</`) {
			t.Errorf("the name %q came out as markup: %s", name, body)
		}
		heading := headingPattern.FindStringSubmatch(body)
		if heading == nil || html.UnescapeString(heading[1]) != name {
			t.Errorf("the heading for %q is %v", name, heading)
		}
		if strings.Contains(body, "482913</h1>") || strings.Contains(subject, "482913") {
			t.Errorf("the name %q ran as a template action", name)
		}
	}
}

// TestWriteMailSamples writes each default mail, rendered with sample data, to
// the folder in SIBILLA_MAIL_SAMPLES, for a person to open in a browser.
func TestWriteMailSamples(t *testing.T) {
	dir := os.Getenv("SIBILLA_MAIL_SAMPLES")
	if dir == "" {
		t.Skip("SIBILLA_MAIL_SAMPLES is not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, kind := range MailKinds {
		subject, body := renderDefaultMail(t, kind, "Tidepool")
		// The subject is the page's title, so the browser's tab shows it.
		page := strings.Replace(body, "<title>Tidepool</title>", "<title>"+html.EscapeString(subject)+"</title>", 1)
		if err := os.WriteFile(filepath.Join(dir, kind+".html"), []byte(page), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("wrote the default mails to %s", dir)
}

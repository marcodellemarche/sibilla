package engine

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"text/template"
	"time"
	"unicode"
)

// MailLinkLifetime is how long the link and the code of an auth mail work. The
// values hand it to GoTrue as GOTRUE_MAILER_OTP_EXP and the default mails say it.
const MailLinkLifetime = 24 * time.Hour

// MailKinds are the auth mails that have a default, by GoTrue's names.
var MailKinds = []string{"magic_link", "confirmation", "recovery", "invite", "email_change"}

// The default mails are filled in by the platform before GoTrue reads them, so
// they use [[ ]] for the platform's part and leave GoTrue's {{ }} as they are.
//
//go:embed mail
var mailFiles embed.FS

var parseDefaultMails = sync.OnceValues(func() (map[string]*template.Template, error) {
	parsed := make(map[string]*template.Template, len(MailKinds))
	for _, kind := range MailKinds {
		tmpl, err := template.New("layout.html").Delims("[[", "]]").Option("missingkey=error").
			ParseFS(mailFiles, "mail/layout.html", "mail/"+kind+".html")
		if err != nil {
			return nil, fmt.Errorf("engine: parse the default %s mail: %w", kind, err)
		}
		parsed[kind] = tmpl
	}
	return parsed, nil
})

type defaultMailData struct {
	Name     string
	Lifetime string
}

// DefaultMail is the platform's subject and HTML of one auth mail for a
// project: both are templates GoTrue runs, with the project's name in them as
// plain text.
func DefaultMail(kind, projectName string) (subject, html string, err error) {
	parsed, err := parseDefaultMails()
	if err != nil {
		return "", "", err
	}
	tmpl, ok := parsed[kind]
	if !ok {
		return "", "", fmt.Errorf("engine: no default mail for %q", kind)
	}
	lifetime := lifetimeInWords(MailLinkLifetime)
	var subjectOut, htmlOut bytes.Buffer
	if err := tmpl.ExecuteTemplate(&subjectOut, "subject",
		defaultMailData{Name: templateSubjectText(projectName), Lifetime: lifetime}); err != nil {
		return "", "", fmt.Errorf("engine: the default %s subject: %w", kind, err)
	}
	if err := tmpl.ExecuteTemplate(&htmlOut, "layout.html",
		defaultMailData{Name: templateHTMLText(projectName), Lifetime: lifetime}); err != nil {
		return "", "", fmt.Errorf("engine: the default %s mail: %w", kind, err)
	}
	return subjectOut.String(), htmlOut.String(), nil
}

// DefaultSenderName is the sender's name of a project's mail when its owner
// set none: the project's name, on one line, as a header needs it.
func DefaultSenderName(projectName string) string {
	return oneLine(projectName)
}

// MailTemplateDigest names a template in the URL GoTrue fetches it from.
func MailTemplateDigest(html string) string {
	sum := sha256.Sum256([]byte(html))
	return hex.EncodeToString(sum[:])
}

// defaultMailDigest is what the default mails add to a project's rendering, so
// a change to them is a new platform generation.
func defaultMailDigest() string {
	sum := sha256.New()
	fmt.Fprintf(sum, "lifetime\x00%d\x00", MailLinkLifetime)
	entries, _ := mailFiles.ReadDir("mail")
	for _, entry := range entries {
		content, _ := mailFiles.ReadFile("mail/" + entry.Name())
		fmt.Fprintf(sum, "%s\x00%s\x00", entry.Name(), content)
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// templateHTMLText makes text safe in the HTML of a GoTrue template: escaped
// for HTML, and with no brace left for GoTrue to read as an action.
func templateHTMLText(text string) string {
	return strings.ReplaceAll(template.HTMLEscapeString(text), "{", "&#123;")
}

// templateSubjectText makes text safe in a GoTrue subject: html/template fails a
// mail whose subject opens a tag, so "<" becomes "＜" and "{" an action printing one.
func templateSubjectText(text string) string {
	return strings.NewReplacer("{", `{{"{"}}`, "<", "＜").Replace(oneLine(text))
}

func oneLine(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)
}

func lifetimeInWords(d time.Duration) string {
	count, unit := int64(d/time.Second), "second"
	switch {
	case d%time.Hour == 0:
		count, unit = int64(d/time.Hour), "hour"
	case d%time.Minute == 0:
		count, unit = int64(d/time.Minute), "minute"
	}
	if count != 1 {
		unit += "s"
	}
	return strconv.FormatInt(count, 10) + " " + unit
}

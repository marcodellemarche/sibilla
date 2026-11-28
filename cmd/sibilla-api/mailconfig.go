package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/mail"
	"strings"
	"unicode"
	"unicode/utf8"

	"sibilla/internal/store"
)

// Our limits on a project's own mail. GoTrue reads a template of up to 1 MB
// (GOTRUE_MAILER_TEMPLATE_MAX_SIZE); a mail far smaller than that is still a
// long mail.
const (
	mailTemplateMaxBytes   = 100 * 1024
	mailSubjectMaxBytes    = 1000
	mailSenderNameMaxBytes = 200
	mailAddressMaxBytes    = 254
)

// The Management API's names for a project's mail fields.
const (
	senderEmailField = "smtp_admin_email"
	senderNameField  = "smtp_sender_name"
)

func subjectField(kind string) string  { return "mailer_subjects_" + kind }
func templateField(kind string) string { return "mailer_templates_" + kind + "_content" }

// mailFieldNames is every field of the auth config that is a project's mail.
func mailFieldNames() []string {
	names := []string{senderEmailField, senderNameField}
	for _, kind := range store.MailKinds {
		names = append(names, subjectField(kind), templateField(kind))
	}
	return names
}

// validateSenderEmail checks a sender address: one plain address, no name and
// nothing else, since GoTrue puts it in the From header with the sender name.
func validateSenderEmail(value string) error {
	if len(value) > mailAddressMaxBytes {
		return fmt.Errorf("%s is longer than %d bytes", senderEmailField, mailAddressMaxBytes)
	}
	parsed, err := mail.ParseAddress(value)
	if err != nil || parsed.Name != "" || parsed.Address != value {
		return fmt.Errorf("%s must be a plain email address, not %q", senderEmailField, value)
	}
	if _, domain, _ := strings.Cut(value, "@"); !strings.Contains(domain, ".") {
		return fmt.Errorf("%s must be an address on a domain with a dot in it, not %q", senderEmailField, value)
	}
	return nil
}

// validateHeaderText checks a value that ends up in a mail header: one line of
// text, at most max bytes.
func validateHeaderText(field, value string, max int) error {
	if len(value) > max {
		return fmt.Errorf("%s is longer than %d bytes", field, max)
	}
	if !utf8.ValidString(value) {
		return fmt.Errorf("%s is not UTF-8", field)
	}
	if strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return fmt.Errorf("%s must be one line with no control characters", field)
	}
	return nil
}

// validateMailTemplate checks a subject or a body as GoTrue uses it, parsed by
// html/template and run on every mail, where any error fails the mail.
func validateMailTemplate(field, value string, max int) error {
	if len(value) > max {
		return fmt.Errorf("%s is longer than %d bytes", field, max)
	}
	if !utf8.ValidString(value) {
		return fmt.Errorf("%s is not UTF-8", field)
	}
	parsed, err := template.New(field).Parse(value)
	if err != nil {
		return fmt.Errorf("%s is not a template GoTrue can parse: %v", field, err)
	}
	// What the sample lacks is the user's own data, which a real mail may have:
	// only the escaper's errors are the template's fault.
	var escapeErr *template.Error
	if err := parsed.Execute(io.Discard, sampleMailData()); errors.As(err, &escapeErr) {
		return fmt.Errorf("%s is not a template GoTrue can run: %v", field, err)
	}
	return nil
}

// sampleMailData is the data GoTrue hands a template, with made-up values
// (internal/mailer/templatemailer/templatemailer.go, v2.197.0).
func sampleMailData() map[string]any {
	return map[string]any{
		"SiteURL":         "https://app.example.test",
		"ConfirmationURL": "https://project.example.test/auth/v1/verify?token=t&type=magiclink",
		"Email":           "user@example.test",
		"NewEmail":        "new@example.test",
		"SendingTo":       "user@example.test",
		"Token":           "123456",
		"TokenHash":       "hash",
		"TokenNew":        "654321",
		"TokenHashNew":    "hash-new",
		"Data":            map[string]any{},
		"RedirectTo":      "https://app.example.test/welcome",
	}
}

// readMailFields applies the mail fields of an update body to current: absent
// or null leaves a field alone, an empty string clears it back to the
// platform's default, anything else is checked and set.
func readMailFields(body map[string]json.RawMessage, current store.MailSettings) (store.MailSettings, error) {
	wanted := store.MailSettings{
		SenderEmail: current.SenderEmail,
		SenderName:  current.SenderName,
		Subjects:    copyTexts(current.Subjects),
		Templates:   copyTexts(current.Templates),
	}

	if value, ok, err := optionalString(body, senderEmailField); err != nil {
		return store.MailSettings{}, err
	} else if ok {
		if value != "" {
			if err := validateSenderEmail(value); err != nil {
				return store.MailSettings{}, err
			}
		}
		wanted.SenderEmail = value
	}
	if value, ok, err := optionalString(body, senderNameField); err != nil {
		return store.MailSettings{}, err
	} else if ok {
		if err := validateHeaderText(senderNameField, value, mailSenderNameMaxBytes); err != nil {
			return store.MailSettings{}, err
		}
		wanted.SenderName = value
	}
	for _, kind := range store.MailKinds {
		if value, ok, err := optionalString(body, subjectField(kind)); err != nil {
			return store.MailSettings{}, err
		} else if ok {
			if err := validateHeaderText(subjectField(kind), value, mailSubjectMaxBytes); err != nil {
				return store.MailSettings{}, err
			}
			if err := validateMailTemplate(subjectField(kind), value, mailSubjectMaxBytes); err != nil {
				return store.MailSettings{}, err
			}
			setText(wanted.Subjects, kind, value)
		}
		if value, ok, err := optionalString(body, templateField(kind)); err != nil {
			return store.MailSettings{}, err
		} else if ok {
			if err := validateMailTemplate(templateField(kind), value, mailTemplateMaxBytes); err != nil {
				return store.MailSettings{}, err
			}
			setText(wanted.Templates, kind, value)
		}
	}
	return wanted, nil
}

func copyTexts(texts map[string]string) map[string]string {
	copied := make(map[string]string, len(texts))
	for kind, text := range texts {
		if text != "" {
			copied[kind] = text
		}
	}
	return copied
}

func setText(texts map[string]string, kind, value string) {
	if value == "" {
		delete(texts, kind)
		return
	}
	texts[kind] = value
}

// optionalString reads a string field: ok is false when it is absent or null.
func optionalString(body map[string]json.RawMessage, name string) (string, bool, error) {
	raw, present := body[name]
	if !present || isNull(raw) {
		return "", false, nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", false, fmt.Errorf("%s must be a string", name)
	}
	return value, true, nil
}

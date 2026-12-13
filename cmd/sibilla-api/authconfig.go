package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gobwas/glob"

	"sibilla/internal/engine"
	"sibilla/internal/store"
)

// Our limits on a project's auth URL settings: GoTrue takes any length and any
// number of entries, and a value nobody can read back is a value nobody can
// debug.
const (
	authURLMaxBytes      = 2048
	authAllowListMaxSize = 100
)

// authSettings is what the platform keeps and hands to the engine: the two
// URL settings and the project's own mail.
type authSettings struct {
	SiteURL      string
	URIAllowList string
	Mail         store.MailSettings
}

// same says whether two settings are the same, so a write would change nothing.
func (s authSettings) same(other authSettings) bool {
	return s.SiteURL == other.SiteURL && s.URIAllowList == other.URIAllowList && s.Mail.Equal(other.Mail)
}

// authAllowListEntries splits a comma-separated list into its entries, trimmed,
// with the empty ones dropped.
func authAllowListEntries(list string) []string {
	entries := make([]string, 0, authAllowListMaxSize)
	for _, entry := range strings.Split(list, ",") {
		if entry = strings.TrimSpace(entry); entry != "" {
			entries = append(entries, entry)
		}
	}
	return entries
}

// joinAuthAllowList is the stored form of a list: the entries as the caller
// sent them, trimmed and without the empty ones.
func joinAuthAllowList(entries []string) string { return strings.Join(entries, ",") }

// validateSiteURL checks an auth site URL: absolute, http or https, at most
// authURLMaxBytes bytes. GoTrue uses it as the base of every mail link, so a
// relative one lands nowhere.
func validateSiteURL(value string) error {
	if len(value) > authURLMaxBytes {
		return fmt.Errorf("site_url is longer than %d bytes", authURLMaxBytes)
	}
	// The published schema refuses a comma in it: the dashboard sends the pair
	// in one form field.
	if strings.Contains(value, ",") {
		return fmt.Errorf("site_url cannot contain a comma")
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return fmt.Errorf("site_url is not a URL: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("site_url must be an absolute http or https URL, not %q", value)
	}
	if parsed.Hostname() == "" {
		return fmt.Errorf("site_url must name a host, not %q", value)
	}
	return nil
}

// validateAllowListEntry checks one entry. GoTrue matches a redirect against the
// entry as a glob over '.' and '/', and compiles it with glob.MustCompile, so an
// entry that does not compile crashes it (v2.197.0, internal/conf/configuration.go).
func validateAllowListEntry(entry string) error {
	if len(entry) > authURLMaxBytes {
		return fmt.Errorf("the uri_allow_list entry %q is longer than %d bytes", entry, authURLMaxBytes)
	}
	if strings.ContainsAny(entry, " \t\r\n") {
		return fmt.Errorf("the uri_allow_list entry %q has whitespace in it", entry)
	}

	scheme, rest, hasScheme := strings.Cut(entry, "://")
	if hasScheme && scheme != "http" && scheme != "https" {
		return fmt.Errorf("the uri_allow_list entry %q is not an http or https URL or a pattern over one", entry)
	}
	if !hasScheme && strings.Contains(entry, ":") {
		return fmt.Errorf("the uri_allow_list entry %q is not an http or https URL or a pattern over one", entry)
	}
	host, _, _ := strings.Cut(rest, "/")
	if host == "" || strings.Trim(host, "*") == "" {
		return fmt.Errorf("the uri_allow_list entry %q names no host", entry)
	}

	if _, err := glob.Compile(entry, '.', '/'); err != nil {
		return fmt.Errorf("the uri_allow_list entry %q is not a pattern GoTrue can match: %w", entry, err)
	}
	return nil
}

// validateAllowList checks every entry and how many there are.
func validateAllowList(entries []string) error {
	if len(entries) > authAllowListMaxSize {
		return fmt.Errorf("uri_allow_list has %d entries, at most %d are allowed", len(entries), authAllowListMaxSize)
	}
	for _, entry := range entries {
		if err := validateAllowListEntry(entry); err != nil {
			return err
		}
	}
	return nil
}

// authConfigResponse is the part of AuthConfigResponse this platform answers:
// the settings an owner controls and the ones the platform fixes. Every other
// field is left out rather than answered as a value nothing honours. A mail
// field is null when the project uses the platform's default.
type authConfigResponse struct {
	SiteURL                            string  `json:"site_url"`
	URIAllowList                       string  `json:"uri_allow_list"`
	SMTPAdminEmail                     *string `json:"smtp_admin_email"`
	SMTPSenderName                     *string `json:"smtp_sender_name"`
	MailerSubjectsMagicLink            *string `json:"mailer_subjects_magic_link"`
	MailerSubjectsConfirmation         *string `json:"mailer_subjects_confirmation"`
	MailerSubjectsRecovery             *string `json:"mailer_subjects_recovery"`
	MailerSubjectsInvite               *string `json:"mailer_subjects_invite"`
	MailerSubjectsEmailChange          *string `json:"mailer_subjects_email_change"`
	MailerTemplatesMagicLinkContent    *string `json:"mailer_templates_magic_link_content"`
	MailerTemplatesConfirmationContent *string `json:"mailer_templates_confirmation_content"`
	MailerTemplatesRecoveryContent     *string `json:"mailer_templates_recovery_content"`
	MailerTemplatesInviteContent       *string `json:"mailer_templates_invite_content"`
	MailerTemplatesEmailChangeContent  *string `json:"mailer_templates_email_change_content"`

	DisableSignup                 bool `json:"disable_signup"`
	ExternalEmailEnabled          bool `json:"external_email_enabled"`
	ExternalAnonymousUsersEnabled bool `json:"external_anonymous_users_enabled"`
	MailerAutoconfirm             bool `json:"mailer_autoconfirm"`
	ExternalPhoneEnabled          bool `json:"external_phone_enabled"`
	SMTPMaxFrequency              int  `json:"smtp_max_frequency"`
	MailerOTPExp                  int  `json:"mailer_otp_exp"`
}

// setMail fills in the mail fields, null for every one the project left to
// the platform.
func (r *authConfigResponse) setMail(mail store.MailSettings) {
	r.SMTPAdminEmail = optionalText(mail.SenderEmail)
	r.SMTPSenderName = optionalText(mail.SenderName)
	subjects := map[string]**string{
		"magic_link":   &r.MailerSubjectsMagicLink,
		"confirmation": &r.MailerSubjectsConfirmation,
		"recovery":     &r.MailerSubjectsRecovery,
		"invite":       &r.MailerSubjectsInvite,
		"email_change": &r.MailerSubjectsEmailChange,
	}
	templates := map[string]**string{
		"magic_link":   &r.MailerTemplatesMagicLinkContent,
		"confirmation": &r.MailerTemplatesConfirmationContent,
		"recovery":     &r.MailerTemplatesRecoveryContent,
		"invite":       &r.MailerTemplatesInviteContent,
		"email_change": &r.MailerTemplatesEmailChangeContent,
	}
	for _, kind := range store.MailKinds {
		*subjects[kind] = optionalText(mail.Subjects[kind])
		*templates[kind] = optionalText(mail.Templates[kind])
	}
}

func optionalText(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

// fixedAuthValues are the auth settings the values template gives every
// project, by their GOTRUE_ names, with the values it gives them.
var fixedAuthValues = map[string]string{
	"GOTRUE_DISABLE_SIGNUP":                   "false",
	"GOTRUE_EXTERNAL_EMAIL_ENABLED":           "true",
	"GOTRUE_EXTERNAL_ANONYMOUS_USERS_ENABLED": "false",
	"GOTRUE_MAILER_AUTOCONFIRM":               "false",
	"GOTRUE_EXTERNAL_PHONE_ENABLED":           "false",
	"GOTRUE_SMTP_MAX_FREQUENCY":               "1s",
}

// fixedAuthResponse builds the fixed part of the answer from fixedAuthValues,
// so the report and the template cannot disagree.
func fixedAuthResponse() (authConfigResponse, error) {
	var response authConfigResponse
	for name, target := range map[string]*bool{
		"GOTRUE_DISABLE_SIGNUP":                   &response.DisableSignup,
		"GOTRUE_EXTERNAL_EMAIL_ENABLED":           &response.ExternalEmailEnabled,
		"GOTRUE_EXTERNAL_ANONYMOUS_USERS_ENABLED": &response.ExternalAnonymousUsersEnabled,
		"GOTRUE_MAILER_AUTOCONFIRM":               &response.MailerAutoconfirm,
		"GOTRUE_EXTERNAL_PHONE_ENABLED":           &response.ExternalPhoneEnabled,
	} {
		value, err := strconv.ParseBool(fixedAuthValues[name])
		if err != nil {
			return authConfigResponse{}, fmt.Errorf("the template's %s is not a boolean: %w", name, err)
		}
		*target = value
	}
	// smtp_max_frequency is a duration in GoTrue's own configuration; the
	// Management API publishes it as whole seconds, and 1s is the smallest one.
	frequency, err := time.ParseDuration(fixedAuthValues["GOTRUE_SMTP_MAX_FREQUENCY"])
	if err != nil {
		return authConfigResponse{}, fmt.Errorf("the template's GOTRUE_SMTP_MAX_FREQUENCY is not a duration: %w", err)
	}
	response.SMTPMaxFrequency = int(frequency / time.Second)
	response.MailerOTPExp = int(engine.MailLinkLifetime / time.Second)
	return response, nil
}

// unsupportedAuthFields names every field of an update body this platform does
// not support: one that is present, not null, and not equal to what the
// platform already reports.
func unsupportedAuthFields(body map[string]json.RawMessage, current authConfigResponse) ([]string, error) {
	reported, err := json.Marshal(current)
	if err != nil {
		return nil, err
	}
	var known map[string]json.RawMessage
	if err := json.Unmarshal(reported, &known); err != nil {
		return nil, err
	}

	settable := map[string]bool{"site_url": true, "uri_allow_list": true}
	for _, name := range mailFieldNames() {
		settable[name] = true
	}
	var unsupported []string
	for name, raw := range body {
		if settable[name] || isNull(raw) {
			continue
		}
		if reported, ok := known[name]; ok && sameJSON(raw, reported) {
			continue
		}
		unsupported = append(unsupported, name)
	}
	sort.Strings(unsupported)
	return unsupported, nil
}

// isNull says whether a field carries no value: JSON null is how the schema
// says "leave it alone".
func isNull(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

// sameJSON compares two JSON values by what they mean, not how they are spelled.
func sameJSON(a, b json.RawMessage) bool {
	var left, right any
	if err := json.Unmarshal(a, &left); err != nil {
		return false
	}
	if err := json.Unmarshal(b, &right); err != nil {
		return false
	}
	return reflect.DeepEqual(left, right)
}

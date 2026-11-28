package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/jackc/pgx/v5"
)

// MailKinds are the auth mails a project may word as its own, by the names
// GoTrue and the Management API give them.
var MailKinds = []string{"magic_link", "confirmation", "recovery", "invite", "email_change"}

// MailSettings is a project's own auth mail. An empty sender, or a mail missing
// from Subjects or Templates, is the platform's default.
type MailSettings struct {
	SenderEmail string
	SenderName  string
	// Subjects and Templates map a mail of MailKinds to its subject and HTML.
	Subjects  map[string]string
	Templates map[string]string
}

// Equal says whether two settings send the same mail.
func (m MailSettings) Equal(other MailSettings) bool {
	return m.SenderEmail == other.SenderEmail && m.SenderName == other.SenderName &&
		maps.Equal(nonEmpty(m.Subjects), nonEmpty(other.Subjects)) &&
		maps.Equal(nonEmpty(m.Templates), nonEmpty(other.Templates))
}

// changedFields names what differs between two settings, by the Management
// API's field names, in a fixed order.
func (m MailSettings) changedFields(other MailSettings) []string {
	var changed []string
	if m.SenderEmail != other.SenderEmail {
		changed = append(changed, "smtp_admin_email")
	}
	if m.SenderName != other.SenderName {
		changed = append(changed, "smtp_sender_name")
	}
	for _, kind := range MailKinds {
		if m.Subjects[kind] != other.Subjects[kind] {
			changed = append(changed, "mailer_subjects_"+kind)
		}
	}
	for _, kind := range MailKinds {
		if m.Templates[kind] != other.Templates[kind] {
			changed = append(changed, "mailer_templates_"+kind+"_content")
		}
	}
	return changed
}

func nonEmpty(values map[string]string) map[string]string {
	kept := make(map[string]string, len(values))
	for name, value := range values {
		if value != "" {
			kept[name] = value
		}
	}
	return kept
}

type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func readMailSettings(ctx context.Context, q rowQuerier, ref string) (MailSettings, error) {
	var settings MailSettings
	var subjects, templates []byte
	err := q.QueryRow(ctx,
		`select sender_email, sender_name, subjects, templates from project_mail where project_ref = $1`, ref).
		Scan(&settings.SenderEmail, &settings.SenderName, &subjects, &templates)
	if errors.Is(err, pgx.ErrNoRows) {
		return MailSettings{Subjects: map[string]string{}, Templates: map[string]string{}}, nil
	}
	if err != nil {
		return MailSettings{}, err
	}
	if err := json.Unmarshal(subjects, &settings.Subjects); err != nil {
		return MailSettings{}, fmt.Errorf("the stored subjects of %s: %w", ref, err)
	}
	if err := json.Unmarshal(templates, &settings.Templates); err != nil {
		return MailSettings{}, fmt.Errorf("the stored templates of %s: %w", ref, err)
	}
	return settings, nil
}

// writeMailSettings stores settings in the transaction of the auth settings
// they change with.
func writeMailSettings(ctx context.Context, tx pgx.Tx, ref string, settings MailSettings) error {
	subjects, err := json.Marshal(nonEmpty(settings.Subjects))
	if err != nil {
		return err
	}
	templates, err := json.Marshal(nonEmpty(settings.Templates))
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx,
		`insert into project_mail (project_ref, sender_email, sender_name, subjects, templates)
		 values ($1, $2, $3, $4, $5)
		 on conflict (project_ref) do update
		 set sender_email = excluded.sender_email, sender_name = excluded.sender_name,
		     subjects = excluded.subjects, templates = excluded.templates, updated_at = now()`,
		ref, settings.SenderEmail, settings.SenderName, subjects, templates)
	return err
}

// ProjectMailSettings reads a project's own auth mail. A project whose owner
// set nothing has empty settings.
func (s *Store) ProjectMailSettings(ctx context.Context, ref string) (MailSettings, error) {
	ref = strings.TrimSpace(ref)
	if _, err := s.ProjectAuthSettings(ctx, ref); err != nil {
		return MailSettings{}, err
	}
	settings, err := readMailSettings(ctx, s.pool, ref)
	if err != nil {
		return MailSettings{}, fmt.Errorf("read the mail settings of %s: %w", ref, err)
	}
	return settings, nil
}

// ProjectMailTemplate reads the HTML of one of a project's mails, empty when
// the project has none of its own for it.
func (s *Store) ProjectMailTemplate(ctx context.Context, ref, kind string) (string, error) {
	var template string
	err := s.pool.QueryRow(ctx,
		`select coalesce(templates ->> $2, '') from project_mail where project_ref = $1`,
		strings.TrimSpace(ref), kind).Scan(&template)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read the %s template of %s: %w", kind, ref, err)
	}
	return template, nil
}

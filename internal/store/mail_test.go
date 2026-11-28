package store_test

// A project's own auth mail: stored with the auth URL settings, in the same
// revision, audited by field name and gone with the project.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"sibilla/internal/store"
)

func notesMail() store.MailSettings {
	return store.MailSettings{
		SenderEmail: "notes@app.example.test",
		SenderName:  "Notes",
		Subjects:    map[string]string{"magic_link": "Sign in to Notes"},
		Templates:   map[string]string{"magic_link": `<a href="{{ .ConfirmationURL }}">secret-wording</a>`},
	}
}

func TestProjectMailStartsEmpty(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "mail-empty")

	mail, err := s.ProjectMailSettings(ctx, project.Ref)
	if err != nil {
		t.Fatalf("read the mail settings: %v", err)
	}
	if !mail.Equal(store.MailSettings{}) {
		t.Errorf("a new project has %+v, want nothing of its own", mail)
	}
	if template, err := s.ProjectMailTemplate(ctx, project.Ref, "magic_link"); err != nil || template != "" {
		t.Errorf("the magic link template of a new project = %q, %v", template, err)
	}
	if _, err := s.ProjectMailSettings(ctx, "cccccccccccccccccccc"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an unknown ref = %v, want ErrNotFound", err)
	}
}

func TestProjectMailIsWrittenWithTheAuthSettings(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "mail-write")

	written, err := s.SetProjectAuthSettings(ctx, f.actor, project.Ref, store.ProjectAuthSettingsParams{
		SiteURL: "https://app.example.test", Mail: notesMail(),
	})
	if err != nil {
		t.Fatalf("write the settings: %v", err)
	}
	if written.Revision != 1 {
		t.Errorf("revision = %d, want 1: one write is one revision", written.Revision)
	}

	mail, err := s.ProjectMailSettings(ctx, project.Ref)
	if err != nil {
		t.Fatalf("read the mail settings: %v", err)
	}
	if !mail.Equal(notesMail()) {
		t.Errorf("read back %+v, want %+v", mail, notesMail())
	}
	template, err := s.ProjectMailTemplate(ctx, project.Ref, "magic_link")
	if err != nil || template != notesMail().Templates["magic_link"] {
		t.Errorf("the magic link template = %q, %v", template, err)
	}
	if template, err := s.ProjectMailTemplate(ctx, project.Ref, "recovery"); err != nil || template != "" {
		t.Errorf("the recovery template nobody set = %q, %v", template, err)
	}

	// Clearing is writing the empty settings back.
	if _, err := s.SetProjectAuthSettings(ctx, f.actor, project.Ref, store.ProjectAuthSettingsParams{
		SiteURL: "https://app.example.test",
	}); err != nil {
		t.Fatalf("clear the mail settings: %v", err)
	}
	if mail, err := s.ProjectMailSettings(ctx, project.Ref); err != nil || !mail.Equal(store.MailSettings{}) {
		t.Errorf("after clearing: %+v, %v", mail, err)
	}

	events, err := s.AuditEventsForOrganization(ctx, f.org.ID)
	if err != nil {
		t.Fatalf("read the audit log: %v", err)
	}
	var fields [][]string
	for _, event := range events {
		if event.Action != "project.auth_settings_changed" {
			continue
		}
		serialized, err := json.Marshal(event.Details)
		if err != nil {
			t.Fatalf("marshal the audit details: %v", err)
		}
		if strings.Contains(string(serialized), "secret-wording") || strings.Contains(string(serialized), "notes@") {
			t.Errorf("the audit event carries a value: %s", serialized)
		}
		var names []string
		for _, name := range event.Details["fields"].([]any) {
			names = append(names, name.(string))
		}
		fields = append(fields, names)
	}
	want := []string{"smtp_admin_email", "smtp_sender_name", "mailer_subjects_magic_link", "mailer_templates_magic_link_content"}
	if len(fields) != 2 {
		t.Fatalf("the audit log holds %d changes, want 2: %v", len(fields), fields)
	}
	for _, names := range fields {
		for _, name := range want {
			if !slices.Contains(names, name) {
				t.Errorf("an audit event names %v, without %s", names, name)
			}
		}
	}
}

func TestMarkProjectDeletedRemovesTheMail(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	f := newFixture(t, s, 3)
	project := healthyProject(t, s, f, "mail-delete")

	if _, err := s.SetProjectAuthSettings(ctx, f.actor, project.Ref, store.ProjectAuthSettingsParams{
		SiteURL: "https://app.example.test", Mail: notesMail(),
	}); err != nil {
		t.Fatalf("write the settings: %v", err)
	}
	deleteProject(t, s, f.actor, project.Ref)

	if template, err := s.ProjectMailTemplate(ctx, project.Ref, "magic_link"); err != nil || template != "" {
		t.Errorf("the deleted project still serves a template: %q, %v", template, err)
	}
}

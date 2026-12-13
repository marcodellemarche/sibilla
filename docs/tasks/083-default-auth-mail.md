# 083: The platform's default auth mail, in the project's name

## Goal

A project that has not set its own mail sends its five auth mails (magic link, confirmation, recovery, invite, email change) as a small, clean HTML mail in the project's name: the project's name as the sender's name and in the subject, one real button, how long the link works said in words, the colors and type of the design system.

## Context

- Today a project without its own mail gets GoTrue's built-in templates and subjects: the magic link arrives as "Your sign-in link", "Follow the link below to sign in..." and a bare text link "Sign in", plain unstyled HTML. The sender's name is the platform's (`SMTPSender` in `internal/engine/values.go`).
- A project's own mail is in `docs/spec/projects.md`, "A project's own mail": `project_mail`, the `mailer_subjects_<mail>` and `mailer_templates_<mail>_content` fields, and how GoTrue fetches a template from a URL (`GOTRUE_MAILER_TEMPLATES_<MAIL>`), which the platform's internal listener serves at `MailTemplatePath(ref, kind, digest)` (`internal/engine/values.go`). Read the whole section and the code behind it (`cmd/sibilla-api/mailconfig.go`, `authconfig.go`, `authconfig_routes.go`, `internal/store/mail.go`, `internal/engine/values.go`, `values-project.yaml.tmpl`, `mail_values_test.go`) before designing anything.
- GoTrue's template data and the variables each mail has are in the pinned `supabase/auth` v2.197.0 (`internal/mailer/templatemailer/`): `.ConfirmationURL`, `.Token`, `.Email`, `.NewEmail` (email change), `.SiteURL`, `.RedirectTo`, `.Data`. The project's name is not one of them, so the platform has to put it into the template it serves.
- How long a link works is the GoTrue setting the values template gives (`GOTRUE_MAILER_OTP_EXP`, or GoTrue's default if the template does not set it: check). Take the number from the one place it is set, never a second copy.
- The design system is `docs/design/system.md` and `docs/design/tokens.css`. A mail client reads no custom properties, no `<style>` reliably and no web fonts: use inline styles, a table layout, the system font stack, and the light palette values (`bg #faf9f6`, `surface #ffffff`, `text #1c2024`, `muted #5a6169`, `primary #215f9e`, `on-primary #ffffff`, `border #dcd9d1`), radius 3 on the button, 6 on the card, sizes from the scale (12, 14, 16, 20, 28). The button follows the design system's rule: it says what happens ("Sign in to <project>", "Confirm your email", "Reset your password", "Accept the invite", "Confirm the new email").
- The project's name is the owner's text: it goes into HTML, into a subject and into a mail header. HTML-escape it, and make sure it cannot be read by GoTrue as template syntax (a name containing `{{` must come out as text, not as an action). Header text has to be safe for the sender name too (see `validateHeaderText` in `mailconfig.go`).

## Scope

- One default template and one default subject per mail kind, kept as files in the repository (embedded), minimal and readable: the project's name as the heading, one sentence of what this is, the button, how long the link works and that it works once, the link as plain text under it for clients that hide buttons, the six-digit code where the mail has one, and one line saying to ignore the mail if they did not ask for it. No platform branding: the mail is the project's.
- Every project that has not set its own template, subject or sender name for a mail gets the default for that one; a project's own value still wins, field by field.
- The sender's name defaults to the project's name.
- If a project's name can change, the mail follows it on the next reconcile; if it cannot, say so in the report.
- Update `docs/spec/projects.md` (what a project without its own mail now sends) and any test, demo data or e2e expectation that quotes GoTrue's built-in texts (`e2e/test/auth-mail.test.ts`, `e2e/demo/console-demo.test.ts`, `cmd/sibilla-console/web/src/demo/data.ts`).

## Out of scope

Editing templates from the console, a template editor, translations, the console's own look, GoTrue's other mails (reauthentication, notifications).

## Acceptance criteria

- [ ] Unit tests render each of the five defaults through Go's `html/template` with GoTrue's data and check: the project's name in the heading and subject, the button's URL is `.ConfirmationURL`, the lifetime in words matches the configured value, a name with `<script>` and one with `{{ .Token }}` come out as text.
- [ ] A test shows a project's own subject, template and sender name still override the default, one field at a time.
- [ ] The rendered values for a project without its own mail set the five templates, the five subjects and the sender name.
- [ ] One HTML file per mail rendered with sample data is written by a test or a make target to a path outside git, so the planner can open them in a browser.
- [ ] `docs/spec/projects.md` is updated.

## Verification

```sh
go test ./internal/engine/ ./cmd/sibilla-api/ ./internal/store/
make check
```

Do not run `make e2e` or other suites that build a cluster: the planner runs them later. Update the e2e expectations by reading the tests.

## Report

What changed, where the rendered sample mails are, the result of the commands, and anything surprising (in particular how the lifetime and the project's name reach the template).

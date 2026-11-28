# 053: A project's own auth mail

## Goal

A project sends its sign-in mail as its own app: its sender address and name, its subjects and its HTML templates for the magic link, the sign-up confirmation, the password reset, the invite and the email change. The owner sets them in the console or with the Management API fields the official CLI uses, and every mail after that uses them. A project that sets nothing keeps today's platform mail.

## Context

- Today every project's auth (the unmodified GoTrue the operator runs) gets the platform's SMTP settings from the engine (`internal/engine/values-project.yaml.tmpl`, around `GOTRUE_SMTP_*`) and GoTrue's built-in templates and subjects. How the platform's credentials reach a project and how a change rolls through the reconciler (a revision per project, one Helm upgrade, auth restarts once) is in `docs/spec/projects.md`, sections on auth settings and mail; reuse that mechanism.
- The auth settings routes are `GET` and `PATCH /v1/projects/{ref}/config/auth` (`cmd/sibilla-api/authconfig.go`, `docs/spec/projects.md`). They accept `site_url` and `uri_allow_list` today, and answer only fields the platform really honours.
- The Management API names these settings (the hosted platform's `UpdateAuthConfigBody`): `smtp_admin_email`, `smtp_sender_name`, `mailer_subjects_magic_link`, `mailer_subjects_confirmation`, `mailer_subjects_recovery`, `mailer_subjects_invite`, `mailer_subjects_email_change`, `mailer_templates_magic_link_content`, `mailer_templates_confirmation_content`, `mailer_templates_recovery_content`, `mailer_templates_invite_content`, `mailer_templates_email_change_content`. Check the names against the Management API's own OpenAPI document and link it in the spec; do not invent fields.
- GoTrue reads subjects from `GOTRUE_MAILER_SUBJECTS_*` and templates from `GOTRUE_MAILER_TEMPLATES_*`, which is a URL it fetches, not the HTML itself. Find in GoTrue's source, at the version the operator pins, how and when it fetches a template (at start, per mail, cached for how long, what happens when the URL fails) and link the lines. The platform has to serve each project's templates at a URL the project's auth can reach inside the cluster and nobody else needs to; say where and why.
- The sender address must be one the SMTP server accepts. With the platform's Resend credentials the domain of the address must be verified at Resend (`docs/install.md`, "Mail through Resend"). The platform cannot check that ahead; say in the console and in the docs that a refused sender shows up as a failed mail, and how to send a test (`admin test-mail` exists for the platform's own settings).
- The first user is Notes (project `notes` on the owner's server): its templates are in its repository, `public/email/templates/magic_link.html` and `confirmation.html`, with Go template variables (`{{ .ConfirmationURL }}` and the like), sender `notes@example.com`, on the same Resend account as the platform.
- The console is React (`cmd/sibilla-console/web/`); the Settings page holds the sign-in addresses today (task 044, `docs/spec/console.md`). Follow `docs/design/system.md` and the owner's rule: labels and data only, no explanatory prose in the UI.

## Scope

1. Store a project's mail settings (sender address and name, the five subjects, the five templates) in the platform database, audited, deleted with the project. A template has a size limit (say 100 KB) and must parse as a Go template; refuse otherwise with the parse error.
2. `PATCH` and `GET /v1/projects/{ref}/config/auth` accept and answer the fields above, so `supabase`'s own calls work through `sibilla`. Empty string clears a field back to the platform's default.
3. The engine passes them to the project's auth (sender, subjects as environment, templates as URLs the platform serves), and a change rolls the project's auth once through the reconciler, like the sign-in addresses.
4. The console's Settings page: a Mail section with sender address, sender name, and per mail its subject and template (edit as text, or load from a file), with save as the sign-in addresses do.
5. Docs: `docs/spec/projects.md`, `docs/spec/console.md`, `docs/install.md` (the verified-domain rule, how to test).

## Out of scope

SMTP credentials per project (the platform's server is used). Mail for anything but auth. A template editor with preview. Changing GoTrue's image.

## Acceptance criteria

- [ ] An e2e test on the local environment: set a sender, a magic-link subject and template on a project, ask a magic link, and the mail in Mailpit has that sender, that subject and that HTML with a working link; clear them and the next mail is the default again.
- [ ] A template that does not parse is refused with 400 and the parse error; nothing changes.
- [ ] The official CLI's call to update the auth config with these fields works through `sibilla` (a test runs it).
- [ ] The console's Mail section saves and shows the values (an e2e browser test), at desktop and phone width.
- [ ] `make upgrade-test` passes; a project without mail settings sends exactly what it sends today.

## Verification

```sh
make check
make e2e
make upgrade-test
```

All from scratch (`make env-down` first). The local environment and the box are one each on this machine: run every command that starts either inside `flock /home/dev/sibilla/.cache/env.lock <command>`, and nothing that starts them outside that lock; do not wait on `pgrep` inside the lock. Run anything that starts Chromium with `env -u LD_LIBRARY_PATH`. Before every build `df -BG /` must show at least 30 GB free; below 15 GB stop and say so. Containers and networks not made by your scripts are not yours; never prune Docker.

## Report

What was built, how GoTrue fetches templates (with the source lines), the result line of each verification command, what you did not do, and anything that surprised you.

# 046: Mail through an SMTP server with credentials

## Goal

A project's auth sends mail through a real provider (Resend first): with a user, a password and a sender address the operator chose. The password is never in a Helm value, a log, a command line or the install record.

## Context

Today the platform takes a host, a port and a sender name (`--smtp-host`, `--smtp-port`, `--smtp-sender`, `SIBILLA_SMTP_*`), and the sender address is always `admin@<domain>` (`internal/engine/values.go`). There is no user, no password and no encryption choice, so only an open relay works. The project chart passes `auth.config` to the Auth resource as it is, and its own `values.yaml` shows `GOTRUE_SMTP_USER` and `GOTRUE_SMTP_PASS` with `valueFrom.secretKeyRef`; the template already uses that form for `sibilla-sync`. `internal/engine` creates the Secrets a project's namespace needs (`sibilla-sync`, `sibilla-secrets`).

Resend (its documentation, `https://resend.com/docs/send-with-smtp`, to be opened and checked by you): host `smtp.resend.com`, user `resend`, the password is an API key, ports 587 and 2587 with STARTTLS, 465 and 2465 with TLS from the start. The sender has to be on a domain verified there. Check in the source of the pinned GoTrue what it does on each port, and whether it can be made to refuse sending in clear.

## Scope

1. `install.sh`: `--smtp-user <u>`, `--smtp-password-file <file>` (read once, the file is refused when other users can read it), `--smtp-from <address>` (default `admin@<domain>`). User and password go together. `--with-test-mail` refuses them. A second run with a new password file replaces it everywhere; with the same arguments it changes nothing. The record in `/var/lib/sibilla/install.env` keeps the host, the port, the user and the address, never the password nor a hash of it. The password goes to the cluster on stdin.
2. The platform: the password in a Secret of `sibilla-system`, mounted or read by the API, its name in `deploy/platform.yaml`. The engine writes a Secret with user and password in each project's namespace before its release, and the values reference it. A project that exists gets the new settings by itself when the platform's change, through the reconciler's existing path (see how `auth_revision` and the sync Secret do it), and only its auth restarts. Without credentials the values are byte for byte what they are today.
3. What a project's owner can read: the Secret is in a namespace whose code they do not run as Kubernetes users, but their functions run there. Check that no pod that runs tenant code (functions) can read it: no mount, no environment, no service account that may. Write in `docs/spec/projects.md` what is true, with how you checked it.
4. `sibilla-api admin test-mail --to <address>`: sends one mail with the platform's settings from the API pod and prints the server's answer or the exact refusal, without the password. It is what a person runs after the install.
5. Tests: Go for every rule (rendering with and without credentials, quoting of odd characters in user and password, rotation, a project created before, the record without the password, nothing in the logs); `test-mail` against a fake SMTP server that requires STARTTLS and authentication. e2e: Mailpit with authentication required (its own flags) in the local environment when `SIBILLA_E2E_SMTP_AUTH=1`, so the magic link test runs once through credentials; the default stays as it is.
6. Docs: `docs/install.md` (a Resend section: verify the domain, create a key that may only send, the exact command, `test-mail`), `docs/spec/projects.md`, `docs/testing.md`.

## Out of scope

- A project with an SMTP server of its own, mail templates, the console.
- `docs/status.md`, `docs/handoff.md`, `docs/backlog.md`, `docs/roadmap.md`.
- The files task 045 changes beyond what the new flags need (`scripts/dist.sh`, the preflight): keep the diff of `scripts/install.sh` small, the planner merges the two.

## Acceptance criteria

- [ ] Everything in Scope; `make check`, and `make e2e` from scratch both ways (with and without `SIBILLA_E2E_SMTP_AUTH=1`), counts in the report.
- [ ] `grep` for the test password in the Helm release Secret (decoded), the Auth resource, the pods' specs, `install.env`, the API's and the operator's logs and the audit log finds it nowhere but in the two Secrets.
- [ ] Deliberate breaks, each caught by a named test: the password in the values, no Secret for an existing project, the user dropped, the password in an error, the record keeping it.

## Verification

```sh
make check
make e2e
SIBILLA_E2E_SMTP_AUTH=1 make e2e
make env-down
```

You run on a server in use: no `sudo`, nothing changed outside this worktree and its `.cache/`, nothing stopped or removed that you did not create. `env-up` needs 27 GB free on `/`: check first, and when there is less write it in the report and stop there. Commit on the current branch, short English subjects, no trailers, no push.

## Report

What was done and not, the breaks with the test that caught each, the numbers, and the exact install and `test-mail` commands for Resend.

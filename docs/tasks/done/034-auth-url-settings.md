# 034: Auth URL settings through the Management API

## Goal

A project's owner sets the auth `site_url` and `uri_allow_list` through `GET` and `PATCH /v1/projects/{ref}/config/auth`, the platform applies them to the project's auth (GoTrue) within a minute, and a frontend on another domain can finish a magic link sign-in that lands back on it. The e2e suite proves it.

## Context

Today every project's auth gets `GOTRUE_SITE_URL` and `GOTRUE_URI_ALLOW_LIST` equal to the project URL, fixed at install: `internal/engine/values-project.yaml.tmpl` (the `auth.config` list, rendered by `internal/engine/values.go`). GoTrue (`supabase/gotrue:v2.197.0`) sends a magic link to `<project URL>/auth/v1/verify?token=...&type=magiclink&redirect_to=<x>`; following it answers a redirect to `<x>#access_token=...` when `<x>` matches the site URL or an entry of the allow list, and to the site URL otherwise. So a frontend on any other origin cannot get the user back today.

How the settings reach GoTrue: the chart's `auth.config` becomes the `config` of the operator's `Auth` resource (`templates/auth.yaml` in `deploy/charts/supabase-project.tgz`, operator `ghcr.io/supabase-community/supabase-operator:v0.8.4`), which the operator turns into the GoTrue Deployment's environment. The engine only installs (`Engine.Create` in `internal/engine/engine.go`, Helm SDK 4.3.1, decisions 0011 and 0008); there is no upgrade path yet. Nobody has checked that the operator 0.8.4 updates the Deployment, and so rolls GoTrue, when the `Auth` resource's `config` changes: check it first, in the operator's source at tag `v0.8.4` (`supabase-community/supabase-kubernetes`) and on the local environment, and say in the report what you found. If it does not roll GoTrue, stop and say so in the report rather than restart pods by hand from the API.

The platform API is `cmd/sibilla-api` (routes in `server.go`, project routes in `projects.go`, the reconciler that drives `creating` and `deleting` in `reconciler.go`), its state in `internal/store` (Postgres, migrations in `internal/store/migrations/`, audit rows in the same transaction). Spec: `docs/spec/projects.md`. The e2e suite is `e2e/` (TypeScript, files run one at a time, `--test-concurrency=1` in `e2e/run.ts`); magic link mail goes through Mailpit, see `e2e/test/auth.test.ts` and its helpers in `e2e/src/`.

The Management API (`https://api.supabase.com/api/v1-json`) defines `GET /v1/projects/{ref}/config/auth` (`v1-get-auth-service-config`, answer `AuthConfigResponse`) and `PATCH /v1/projects/{ref}/config/auth` (`v1-update-auth-service-config`, body `UpdateAuthConfigBody`, answer `AuthConfigResponse`). In both, `site_url` is a string and `uri_allow_list` is one string of comma-separated entries (the CLI's `additional_redirect_urls` joined with `,`). Read the two schemas there before you start, and read how CLI 3.2.0 (the pinned `supabase` in `e2e/package.json`, source `supabase/cli` tag `v3.2.0`) builds the body of `config push` for auth.

## Scope

1. Store: the desired `site_url` and `uri_allow_list` per project, with a revision number that grows on every change and the revision last applied to the cluster. A new migration. A project created without settings gets the project URL for both, as today. The change and its audit row in one transaction; the audit row names the changed fields, not their values.
2. Engine: the values take `site_url` and `uri_allow_list` from the caller instead of the project URL, in `Create` and in a new method that applies new values to an existing, deployed release (a Helm upgrade with the same embedded chart and freshly rendered values, `RollbackOnFailure`, refusing a release that is not deployed). Values are put in the YAML safely: a value with a quote, a newline or `{{` must not change the document's structure (render them as YAML strings, do not paste them into the template).
3. Reconciler: a healthy project whose applied revision is behind the desired one gets the new values through the engine, then its applied revision moves up. A failure is logged and retried on the next pass; the project stays `healthy`. The same per-project claim as create and delete, so two passes never run Helm on the same release at once.
4. `GET /v1/projects/{ref}/config/auth`: `site_url`, `uri_allow_list`, and the fixed settings the platform gives every project with the value it really sets (from the values template: `disable_signup`, `external_email_enabled`, `external_anonymous_users_enabled`, `mailer_autoconfirm`, `external_phone_enabled`, `smtp_max_frequency`, `mailer_otp_exp` only if we set it, and so on: report only what the template actually sets, nothing invented). Every other `AuthConfigResponse` field is left out.
5. `PATCH /v1/projects/{ref}/config/auth`: takes `UpdateAuthConfigBody`. `site_url` must be an absolute `http` or `https` URL, at most 2048 bytes. `uri_allow_list` is split on `,`, entries trimmed, empty ones dropped; at most 100 entries, each at most 2048 bytes, each either an absolute `http(s)` URL or a pattern GoTrue accepts (read what `v2.197.0` accepts, `internal/conf` or wherever it parses the list, and follow it). Any other field: absent or null is fine; a value equal to what `GET` reports is fine; anything else is 400 with a message naming every such field as not supported by this platform. Answers 200 with the same body `GET` would answer after the change. The same project rules as the other project routes: foreign or unknown project 404, not healthy 409.
6. Go unit tests: validation (good and bad URLs, the list rules, the unsupported-field rule), the values rendering with hostile values, the reconciler applying a newer revision once and not again.
7. e2e, a new file `e2e/test/auth-config.test.ts` on the suite's shared project, as described in "The e2e tests" below. It restores the original settings at the end, also when it fails, so the files after it see the project as before.
8. Docs: `docs/spec/projects.md` (the two routes, the rules, how long applying takes, that GoTrue restarts on each change, the limits), `docs/testing.md` (the new tests).

### The e2e tests

- `GET` answers the project URL as `site_url` and in `uri_allow_list` before any change.
- `PATCH` with `site_url` `https://app.example.test` and `uri_allow_list` `https://app.example.test/**` answers 200 with those values; `GET` agrees.
- Within a bounded wait (poll, at most 3 minutes, fail with what was last seen), a magic link requested through supabase-js with `emailRedirectTo: 'https://app.example.test/welcome'` arrives in Mailpit, and following its link without following redirects answers a redirect whose `Location` starts with `https://app.example.test/welcome` and carries an `access_token`.
- A magic link with `emailRedirectTo: 'https://evil.example.test/'` lands on `https://app.example.test` (the site URL), not on `evil.example.test`.
- `PATCH` with a relative `site_url`, with an entry that is not a URL, and with a different value of a field we do not support (for example `jwt_exp`) each answer 400 and change nothing (`GET` still answers the earlier values).
- Another organization's user gets 404 on both routes.

## Out of scope

- Every other auth setting (SMTP, providers, rate limits, JWT expiry, templates). They stay fixed.
- Any other `config` route (`postgrest`, `database/postgres`, storage writes). If `supabase config push` needs them, it fails; say so in the report, do not add them.
- Making the site's address the default `site_url`: that comes with site deploys.
- The console and Studio: no UI for these settings in this task.
- Changing the operator, the chart, or any upstream image.

## Acceptance criteria

- [ ] `make check` passes.
- [ ] `make env-up`, `make env-smoke`, then `make e2e` twice in a row on that environment pass, with the new tests passing both times and every earlier test still passing.
- [ ] `make platform-smoke` and `make check-selftest` pass.
- [ ] A deliberate break, reverted afterwards: the reconciler never applies (skip the engine call). The e2e redirect test fails; say in the report which assertion failed and after how long.
- [ ] After a `PATCH`, `kubectl -n <ref> get deploy -o yaml` shows the new `GOTRUE_SITE_URL` and `GOTRUE_URI_ALLOW_LIST` on the auth Deployment; paste the two lines in the report.
- [ ] `docs/spec/projects.md` and `docs/testing.md` updated.
- [ ] `make env-down` at the end.

## Verification

```bash
make check
make env-down; make env-up
make env-smoke
make e2e
make e2e
make platform-smoke
make check-selftest
make env-down
```

This host has 2 cores and 11 GB of memory; `make env-up` takes about 20 minutes and a whole sequence about an hour. The planner reruns this whole sequence from scratch after you finish, so run it once end to end, not several times. Commit as soon as it passes once, on the branch you are on. Do not explore by hand in a kept cluster for long. Never run a global Docker prune (`docker system prune`, `docker builder prune` without a filter); keep at least 5 GB free on `/` and stop if you cannot. Never touch the containers `app-server-1`, `app-postgres-1`, `app-caddy-1` or the GitHub Actions runner.

If you are blocked (nobody can answer questions during this run), stop and write what blocks you in the report.

## Report

What you built and where; what you found on the operator rolling GoTrue (with the source file and lines); what CLI 3.2.0's `config push` sends for auth, and what happens if you run it against a linked project whose `config.toml` changes only `site_url` and `additional_redirect_urls` (run it once, report the output); the two Deployment lines above; which assertion failed on the deliberate break; anything upstream that did not behave as this brief says; what you did not do.

# Projects

What the platform API does with projects, as of task 017. The Management API subset here is what the official CLI calls (decision 0002); everything else on that API is out of scope.

## Statuses

The store keeps our names and the API publishes the Management API's. A deleted project is not found: it never appears in a response and `GET` answers 404.

| Store | Management API | Meaning |
|---|---|---|
| `creating` | `COMING_UP` | the row exists, the stack is being installed |
| `healthy` | `ACTIVE_HEALTHY` | every service answers, the keys are there |
| `failed` | `INIT_FAILED` | the install failed or the deadline passed |
| `upgrading` | `UPGRADING` | a new pinned release is going in (not used yet) |
| `deleting` | `GOING_DOWN` | the reconciler is removing the stack |
| `deleted` | `REMOVED` | the row stays, the ref stays taken, the project is not found |
| `no_backend` | `INACTIVE` | the project is live and nothing runs in the cluster for it (below) |
| `removing_backend` | `PAUSING` | the stack is being taken down and the project stays (below) |
| `awaiting_restore` | `RESTORING` | the row says a stack runs and none is in the cluster, as after a rebuild: it waits for a restore into its ref (below) |

`failed` is not a dead end: `DELETE` moves it to `deleting` like any other.

## Routes

Every route is behind the access token and checks that the token's user belongs to the project's organization. A project of another organization answers 404, not 403, so a ref does not leak.

| Route | Answer |
|---|---|
| `GET /v1/projects` | the user's projects, deleted ones left out, `V1ProjectWithDatabaseResponse` |
| `POST /v1/projects` | 201 with `V1ProjectResponse`, the row in `creating`; the install happens in the background. With `"backend": false`, the row in `no_backend` and nothing installed |
| `GET /v1/projects/{ref}` | `V1ProjectWithDatabaseResponse` |
| `DELETE /v1/projects/{ref}` | 200 with `V1ProjectRefResponse`, the row in `deleting` |
| `GET /v1/projects/{ref}/api-keys` | the four keys; 409 while the project is not healthy |
| `GET /v1/projects/{ref}/api-keys/{id}` | one key of the list by its id; 404 for an id the project does not have |
| `GET /v1/projects/{ref}/config/auth/signing-keys` | the SigningKeys, ES256 in use and HS256 previously used |
| `GET /v1/projects/{ref}/config/auth/signing-keys/{id}` | one SigningKey by its id; `legacy` names the HS256 one |
| `GET /v1/projects/{ref}/config/auth/signing-keys/legacy` | the HS256 SigningKey, previously used |
| `GET /v1/projects/{ref}/config/auth` | the project's auth URL settings, its own mail and the settings the platform fixes |
| `PATCH /v1/projects/{ref}/config/auth` | 200 with the same body, the settings written for the reconciler to apply |
| `GET /v1/projects/{ref}/config/storage` | the constant storage config |
| `GET /v1/projects/{ref}/config/database/pooler` | an empty list: the stack runs no Supavisor |
| `POST /v1/projects/{ref}/cli/login-role` | 201 with `role`, `password` and `ttl_seconds`: a temporary database role for `db push` |
| `GET /v1/projects/{ref}/secrets` | the secret names with a SHA-256 digest of each value |
| `POST /v1/projects/{ref}/secrets` | 201, the secrets written |
| `DELETE /v1/projects/{ref}/secrets` | 200, the named secrets removed |
| `GET /v1/projects/{ref}/types/typescript` | `{"types": "..."}`, read from the project's postgres-meta |

The fields we cannot read from the store come from the pins in `deploy/versions.env` and the API's configuration.

| Field | Where it comes from |
|---|---|
| `ref`, `id` | the store's `ref`; we have no numeric id |
| `organization_id` | the organization's uuid |
| `organization_slug` | the organization's slug |
| `name`, `region`, `created_at` | the store's row |
| `status` | the mapping above |
| `database.host` | `db.<ref>.<SIBILLA_PROJECT_DOMAIN>` |
| `database.version` | `PROJECT_POSTGRES_VERSION`, the operator's pinned Postgres |
| `database.postgres_engine` | the major version of that pin |
| `database.release_channel` | `ga` |

### Create

`V1CreateProjectBody` names the organization with `organization_slug` (current) or `organization_id` (deprecated); both are accepted, slug first. `region` is optional and defaults to `local`: one cluster serves every project, so the region is a label and nothing depends on it.

`db_pass` is refused with 400. The operator generates the database password into the `<fullname>-postgres-auth` secret and the chart has no value to set it, so accepting a client's password would be a lie.

`backend` is ours, not in the official `V1CreateProjectBody`, so the official CLI never sends it. Absent, `null` or `true` is the create above; `false` makes a project without a backend; any other value is 400 `backend must be true or false`.

`max_projects` counts backends: every project that is not deleted and not `no_backend`. A project without a backend is made even in an organization at its quota. A quota exceeded and not being a member are 403 with a JSON `message`.

### API keys

`GET /v1/projects/{ref}/api-keys` answers the legacy `anon` and `service_role` JWTs and the newer `default` `publishable` and `secret` keys, all read from the project's `<fullname>-jwt` secret. The values are null unless the request carries `reveal=true`, which is what `link` sends. The `secret` key carries `secret_jwt_template: {"role": "service_role"}`, which is how the CLI tells it apart from a publishable one.

Each key also answers the fields the Management API's `ApiKeyResponse` defines: an `id` that is stable for the project and the key (`anon` and `service_role` keep their role name as the id, the publishable and secret ones carry a version-8 UUID derived from a SHA-256 over a fixed label, the project ref and the key's type), the `prefix` (`sb_publishable_` or `sb_secret_`, null for the legacy pair) and `inserted_at`/`updated_at` from the `<fullname>-jwt` secret's creation time, which is when the project's keys came to exist.

`GET /v1/projects/{ref}/api-keys/{id}` answers one key of that list by its id, with the same `reveal` rule. An id that is not one of the project's is 404, including a UUID that would belong to another project.

The project has to be healthy: a key read from a stack that is still coming up is not a key yet, so both routes answer 409 (not healthy) or 503 (the cluster did not answer).

### Signing keys

The Management API's three read-only signing-key routes answer what the project signs tokens with, read from the `jwt-keys` entry of the same secret:

| Route | Answer |
|---|---|
| `GET /v1/projects/{ref}/config/auth/signing-keys` | `{"keys": [SigningKey...]}`, the ES256 key first |
| `GET /v1/projects/{ref}/config/auth/signing-keys/{id}` | one `SigningKey` by its id; `legacy` names the HS256 one |
| `GET /v1/projects/{ref}/config/auth/signing-keys/legacy` | the HS256 one |

The ES256 key is `in_use`: it is the key GoTrue signs with, and `public_jwk` is its public part (`kty`, `crv`, `x`, `y`, `kid`, `alg`, `use`, `key_ops: ["verify"]`). The HS256 key is `previously_used` with `public_jwk: null`: it is not the signing key any more, but tokens signed with it (the legacy `anon` and `service_role` JWTs) are still accepted, which is what `previously_used` means here. The `d` member of the private key and the `k` member of the symmetric one are never logged, answered or kept past the parser: the engine keeps only the public part of the EC key and nothing but the existence of the oct one.

Each signing key has a stable id too, derived the same way from the ref and the key's own identity (the ES256 key's `kid`, the fixed word `legacy` for the HS256 one).

The same project rules as the other key routes: a foreign or unknown project is 404 (so an outsider learns nothing about a ref), not healthy is 409, a cluster that does not answer is 503, an id that is not the project's own is 404.

The public JWKS of a project is what its own Envoy already serves, unchanged: `GET <project URL>/auth/v1/.well-known/jwks.json` with no `apikey`, one EC key.

### Login roles

`db push` calls this route only when it has no database password: with `SUPABASE_DB_PASSWORD` or `--password` it connects as `postgres` and never asks. Without one it asks here, then logs in on `db.<ref>.<domain>:5432` as the role it was given and switches to `postgres` (`set session role postgres`), so the role has to exist, log in, and be a member of `postgres`. `db pull` and `migration repair` mint the same way.

The API connects to the project's Postgres from inside the cluster as `supabase_admin`, not `postgres`: in the upstream image `postgres` is a non-superuser role without the admin option on itself, so it cannot grant `postgres` to anyone, while `supabase_admin` is a superuser and both roles carry the same password the operator generated. It then runs

```sql
create role "cli_login_postgres" login password '<32 random bytes>' valid until '<now + ttl>' in role postgres
```

and answers 201. The password is 32 random bytes in hex. `ttl_seconds` is 300. The role name is the fixed `cli_login_postgres`, and only that name stays out of a pulled migration: the CLI's default diff engine (pg-delta) filters roles by an exact-name list it ships, and `cli_login_postgres` is the login role that list names; the glob `cli_login_.*` the CLI also carries is what the legacy differ reads, which the default engine does not use. Any other spelling lands in the migration as a `CREATE ROLE` statement. `read_only: true` in the request body (the only field the CLI sends, always `false` today) gets 400: the role is a member of `postgres`, and `default_transaction_read_only` is a default the session can turn off, so it would not make the role read only.

Expiry is enforced by Postgres itself through `valid until`: once it passes, a login with that role fails. A mint that finds the role still there rotates its password and expiry instead of dropping it, so a session that is already open keeps running; the fixed name means there is at most one role at a time, never a list of expired ones. Every mint also drops any `cli_login_` role whose `rolvaliduntil` has passed, and sets `nologin` on one that cannot be dropped because it owns something.

The route answers 409 while the project is not `ACTIVE_HEALTHY` and 503 when the database does not answer. Each mint is audited as `login_role.created` with the role's name and the TTL, never the password.

### What db pull needs and does not

`db pull --remote` served against a linked project with only the routes above: the pull minted a login role, then talked to the database through the router like `db push` does. It starts no new Management API route. Two routes it can ask for are deliberately not served:

- The network-bans routes (`GET` and `DELETE /v1/projects/{ref}/network-bans`). The CLI asks only after three failed connection attempts as the temporary login role, best effort, and never needed them here. Serving them would mean 404 is what a CLI gets today from our API for any route we do not have.
- `project_admin_read` routes (`GET /v1/projects/{ref}` in the CLI's permission catalog). Our `GET /v1/projects/{ref}` already answers what the pull needs.

### Auth URL settings

`GET` and `PATCH /v1/projects/{ref}/config/auth` are the two URL settings and the mail (next section) a project's owner controls, plus the ones the platform fixes for every project. Both answer the same body, so a PATCH answers what a GET would answer after it.

| Field | Where it comes from |
|---|---|
| `site_url` | the store; a project whose owner never set it gets its site address, `https://<ref>.site.<domain>[:<port>]` (decision 0020) |
| `uri_allow_list` | the store, as one comma-separated string; a project whose owner never set it gets `<site address>/**,<project URL>`, so a sign-in from the site lands back on it and the project URL may finish one too |
| `disable_signup` | `false` |
| `external_email_enabled` | `true` |
| `external_anonymous_users_enabled` | `false` |
| `mailer_autoconfirm` | `false` |
| `external_phone_enabled` | `false` |
| `smtp_max_frequency` | `1`, the whole seconds of the template's `GOTRUE_SMTP_MAX_FREQUENCY=1s` |
| `mailer_otp_exp` | `86400`, `MailLinkLifetime` in `internal/engine/mail.go`, which the template gives GoTrue as `GOTRUE_MAILER_OTP_EXP` and the default mails say in words |

Those seven are the `auth.config` entries of `internal/engine/values-project.yaml.tmpl` that are neither a URL, an address nor the mail, so they are the settings the platform really fixes; `fixedAuthValues` in `cmd/sibilla-api/authconfig.go` is the one list the first six come from, and a test keeps it equal to the template's values. Every other field of `AuthConfigResponse` is left out: `jwt_exp`, the SMTP address, the providers and the rest are not answered as values nothing behind them would honour.

`PATCH` takes `UpdateAuthConfigBody`. `site_url` must be an absolute `http` or `https` URL with a host, at most 2048 bytes, and without a comma (the published schema refuses one, because the dashboard sends the pair in a form field). `uri_allow_list` is split on `,`, the entries are trimmed and the empty ones dropped; at most 100 entries, each at most 2048 bytes, each an absolute `http(s)` URL or a glob over one with `.` and `/` as separators. That is exactly what GoTrue matches a redirect against: `internal/conf/configuration.go` compiles every entry with `glob.MustCompile(uri, '.', '/')` into `URIAllowListMap`, and `internal/utilities/request.go` matches the redirect against it with the fragment cut off. `MustCompile` panics on a pattern it cannot parse, so an entry that does not compile is refused here rather than rolled into the project's auth: `https://[` is 400, `https://app.example.test/**` is not.

Any other field is absent or `null` (leave it alone) or equal to what `GET` answers (the CLI sends the whole config, and refusing a no-op would refuse a legitimate push). Anything else is 400 with a message naming every such field as not supported by this platform. A body that changes nothing moves no revision and rolls nothing.

A change is stored with a revision that grows on every write, and its audit row (`project.auth_settings_changed`) names the fields that changed (`site_url`, `uri_allow_list`, the mail fields) and the revision, never their values. A PATCH that changes URL settings and mail together is one revision and one rollout. The reconciler applies the new revision, usually within a minute (the e2e suite allows two): it picks the project up on its next five-second pass, runs a Helm upgrade of the project's chart with the values rendered again, and records the revision it applied. The operator turns the `Auth` resource's `config` into the GoTrue Deployment's environment and the Deployment is rolled, so **GoTrue restarts on every change**, once per change. The upgrade renders every value again, so it also brings any change to the values template since the project's last install or upgrade.

The same project rules as the other routes: another organization's project and an unknown ref are 404, a project that is not healthy is 409.

Limits: one change at a time per project (the reconciler's per-project claim is the same one create and delete take), a change that fails to apply is logged and retried on the next pass while the project stays `healthy`, and a second PATCH that lands while the first is being applied is applied by the pass after it. Two PATCHes at the same moment that each set a different field are last writer wins on the pair: each request reads the current settings and writes both, so the later one can put back the field the earlier one changed.

### A project's own mail

A project can send its sign-in mail as its own app. These fields of `UpdateAuthConfigBody` and `AuthConfigResponse` are the Management API's own names, checked against the OpenAPI document the pinned CLI 3.2.0 generates its client from (`packages/api/src/generated/openapi.json` at tag `v3.2.0` of `github.com/supabase/cli`, the Management API's `https://api.supabase.com/api/v1-json`), where all of them are nullable strings:

| Field | GoTrue variable |
|---|---|
| `smtp_admin_email` | `GOTRUE_SMTP_ADMIN_EMAIL`, the sender address |
| `smtp_sender_name` | `GOTRUE_SMTP_SENDER_NAME` |
| `mailer_subjects_<mail>` | `GOTRUE_MAILER_SUBJECTS_<MAIL>` |
| `mailer_templates_<mail>_content` | `GOTRUE_MAILER_TEMPLATES_<MAIL>`, a URL the platform serves the HTML at |

`<mail>` is `magic_link`, `confirmation`, `recovery`, `invite` or `email_change`. `GET` answers `null` for every field the project leaves to the platform. In a `PATCH`, an absent or `null` field is left alone and an empty string clears it back to the platform's default. A value is checked before anything is stored, and a refusal is 400 that names the field and changes nothing:

- the sender is one plain address (no name in it), on a domain with a dot, at most 254 bytes;
- the sender name and a subject are one line with no control character, at most 200 and 1000 bytes;
- a subject and a template must parse with Go's `html/template` and run on the data GoTrue hands them without an escaping error, because GoTrue parses and runs them exactly so on every mail, and a mail whose template fails is a mail that is not sent; the parse error is in the message (`mailer_templates_magic_link_content is not a template GoTrue can parse: template: ...: unexpected "}" in operand`);
- a template is at most 100 KiB.

The mail lives in `project_mail`, one row per project, written in the transaction of the URL settings and with the same revision, so the reconciler applies it in the same Helm upgrade and the auth restarts once. A deleted project's row goes with it. A project that sets nothing has no row and sends the platform's default mail (next section).

#### The default mail

Every mail a project leaves to the platform, field by field, is the platform's default in the project's name: the sender's name is the project's name, and each of the five mails has a default subject and template, kept in `internal/engine/mail/` (one `layout.html` and one file per mail with its subject, its sentence and its button). A project's own sender name, subject or template replaces only that one field. `GET` still answers `null` for every field left to the platform.

| Mail | Subject | Button |
|---|---|---|
| `magic_link` | `Sign in to <project>` | `Sign in to <project>` |
| `confirmation` | `Confirm your email for <project>` | Confirm your email |
| `recovery` | `Reset your password for <project>` | Reset your password |
| `invite` | `You are invited to <project>` | Accept the invite |
| `email_change` | `Confirm your new email for <project>` | Confirm the new email |

The template is a small HTML mail with inline styles, a table layout, the system font and the light palette of `docs/design/system.md`: the project's name as the heading, one sentence, the button to `.ConfirmationURL`, the six-digit `.Token`, how long the link and the code work in words ("work once, for 24 hours", from `MailLinkLifetime`), the link as plain text for clients that hide buttons, and a line saying to ignore the mail if nobody asked for it. No platform branding.

The platform fills the project's name and the lifetime in before GoTrue reads the template, so the default files use `[[ ]]` for that and keep GoTrue's `{{ }}`. The name is the owner's text, made into text for each place it goes: HTML-escaped in the template with `{` written as `&#123;`, so it cannot be an action; in a subject every `{` becomes `{{"{"}}` and `<` becomes the full-width `＜`, because GoTrue runs the subject through `html/template`, which turns a literal `<` into `&lt;` and fails the whole mail when it opens a tag; in the sender name a control character becomes a space.

The default template is served at the same internal URL as a project's own, by the digest of the HTML rendered for that project. A project's name cannot change, so neither can its default mail; a change to the default files or to the lifetime is part of the platform's digest, so the next platform upgrade rolls every project onto it. With no internal URL (`SIBILLA_API_URL` unset) the default subjects and sender still apply and GoTrue sends its own built-in body.

The body the pinned CLI sends for these fields is exactly what the routes take: `supabase config push` with a `[auth.email.template.magic_link]` `subject` and `content_path` sends `{"mailer_subjects_magic_link": ..., "mailer_templates_magic_link_content": <the file>}`, only the fields that differ, and a unit test replays that body. `config push` itself does not work against this platform yet: before the PATCH it asks `GET /v1/projects/{ref}/billing/addons` and `GET /v2/projects/{ref}/config`, which are not served, and after it it decodes the answer as the whole `AuthConfigResponse`, 239 keys all required, where this route answers the ones it honours (checked by running the CLI against a stub that served both reads: the PATCH went out and the CLI failed on `Missing key at ["api_max_request_duration"]`).

#### How GoTrue reads a template

GoTrue does not take a template's HTML from its environment: `GOTRUE_MAILER_TEMPLATES_<MAIL>` is a URL it fetches. In the pinned `supabase/auth` v2.197.0 (`internal/mailer/templatemailer/template.go`, commit `4eee58f`):

- It fetches a mail's template the first time it sends that mail, not at start: `Cache.get` loads on a miss (lines 300-329), with a plain `GET` through `http.DefaultClient`, no header and a 10 second timeout, and only a 200 counts (`fetch`, lines 473-500). It reads at most `GOTRUE_MAILER_TEMPLATE_MAX_SIZE` bytes, 1 MB by default (`internal/conf/configuration.go`, line 677).
- It keeps what it fetched for `GOTRUE_MAILER_TEMPLATE_MAX_AGE`, 10 minutes by default (line 680), and fetches again on the first mail after that. Background reloading (`GOTRUE_MAILER_TEMPLATE_RELOADING_ENABLED`) is off by default, so nothing is fetched while no mail is sent.
- A fetch that fails keeps the copy it has and tries again after `GOTRUE_MAILER_TEMPLATE_RETRY_INTERVAL`, 10 seconds (lines 349-365). With no copy yet, it sends its own built-in template instead, and keeps that for the same 10 minutes (lines 367-371, 405-419): the mail goes out, just not as the project wrote it.
- The subject is the environment variable itself, parsed as a template on the same load (lines 421-440).

So the platform serves each template on the API's **internal listener**, port 8081, at `http://sibilla-api.<system namespace>.svc:8081/mail-templates/<ref>/<mail>/<sha256 of the HTML>`. Only the cluster reaches it: the API's Service names the port, and no Ingress does (a test in `deploy/` keeps it that way). GoTrue sends no credential, so the digest in the path is what keeps one project's URL from being guessed by another, and it answers the template only while it is the one stored: a changed template is a new URL, so a new value, so a rollout, and the new pod fetches the new HTML on its first mail. The old URL answers 404, on which a pod still running keeps the copy it had. Because the auth restarts on every change, no pod ever serves a template older than its settings for more than the rollout.

#### The sender

The sender has to be one the platform's mail server accepts. With Resend, its domain has to be verified on the same Resend account as the platform's key (`docs/install.md`, "Mail through Resend"). The platform cannot check that ahead: a refused sender shows up as a mail that failed, with GoTrue's error in the auth pod's log and a 500 `Error sending magic link email` (or its sign-up, recovery, invite twin) to the client that asked for it (`internal/api/mail.go`, line 509, for the magic link). `sibilla-api admin test-mail --to <address> --from <sender>` sends one message from that sender with the platform's own server and credentials, which is the way to try one before saving it.

### Secrets

A project's secrets live in one Secret in the project's namespace, `sibilla-secrets`, one key per name. The API creates it on the first write; that Secret is where the Edge Runtime will read them as its environment. The write time of each key is kept in the `sibilla.dev/updated-at` annotation, because a Secret's own timestamp moves on every write.

`GET` answers `[{"name": ..., "value": "sha256:<hex>", "updated_at": ...}]`, sorted by name, where `value` is the SHA-256 digest of the secret's value: the value itself never leaves the platform. `POST` takes `[{"name": ..., "value": ...}]`, writes them all and answers 201. `DELETE` takes a list of names and answers 200; a name that is not there is not an error.

A name starting with `SUPABASE_` is refused with 400, the same rule the CLI applies on its side, because the platform sets those variables itself. A name that is not a variable name (letters, digits and underscores, not starting with a digit) is 400 as well. Each write is audited as `secrets.set` or `secrets.deleted` with the names only.

### Mail

A project's auth sends mail through the platform's one SMTP server, with the platform's one set of credentials. They live in the Secret `sibilla-smtp` in `sibilla-system`, which the API mounts read-only and never copies into a value, a log or a command line. The install writes it on stdin; `sibilla-api admin test-mail --to <address>` sends one message with exactly those settings, which is what a person runs after an install (`docs/install.md`).

The engine copies them into the project's own Secret `sibilla-smtp`, with two keys, `user` and `password`, and the values reference it: `GOTRUE_SMTP_USER` and `GOTRUE_SMTP_PASS` are `valueFrom.secretKeyRef`, not values. A project with no credentials configured gets neither, and its values are what they were before there were any, which is what an open relay and the test catcher take.

`install.env` keeps the host, the port, the user and the sender address, never the password and never a hash of it. A generation, a random value the install draws when it writes the credentials, is in the same Secret and in the `platform_settings` table: a new one moves every live project to a new `smtp_revision`, and the reconciler brings them to it in the same Helm upgrade as the auth URL settings, so a project's auth restarts once for both. A project created before the credentials existed picks them up on the reconciler's next pass, without being touched by hand.

### The platform's own generation

What the platform renders for a project changes when our code does, and a project installed before that change runs the old values, the old functions main service and the old sidecar image until something upgrades it. So the platform has a generation of its own, next to the mail one and moved the same way: `platform.generation` in `platform_settings`, `platform_revision` with the count of the times it moved, and `platform_applied_revision` on each project.

The API computes it at start and records it: its own image, which is what every project's functions-sync sidecar runs, plus the engine's `PlatformDigest`, which is the values template, the functions main service, the project chart's checksum, the edge runtime pin and the backups (off, or the backup image and a digest of the backup settings, so new settings reach every project). A restart of the API with the same image is the same generation and moves nothing. A new image, or a binary that renders something else, is a new revision, and every live project is behind it.

A project behind by the platform's revision is brought forward by the same one Helm upgrade as the settings, so a project behind on both restarts its pods once. It is different in one way: those moves go **one at a time**, because an upgrade restarts every project's Edge Runtime and a server with twenty projects should not do that all at once. One project's move at a time is all the reconciler starts; a move that fails is tried again after five minutes and the next project is moved meanwhile, so one broken project never holds up an install. A move never changes a project's status: a project that fails its move stays `healthy` and stays behind.

The functions main service is a ConfigMap a pod mounts by `subPath`, so a pod does not see a new one until it restarts. The reconciler writes it before the upgrade that restarts it, which is why the write is part of the move and not of a create.

`install.sh --upgrade` waits for no project to be in a Helm run, or about to start one (coming up, going away, or behind on something the platform sets), before it replaces the API, because a Helm run it interrupts is left `pending-upgrade` (see the limits below). It asks the platform database itself, with `psql` in its pod, since the API it replaces may be older than the question.

The engine's own values and the local environment's are kept equal by a test, so what a project's auth gets in the local environment is what it gets on a server.

### Backups

With backup settings on the install (decision 0024, `docs/install.md`), every project's database pod carries them through the operator's pod overlay, and the stock Postgres image is unchanged:

- Postgres runs with `archive_mode=on`, `archive_timeout=60s` and an `archive_command` that copies each finished segment into `wal-spool/` on the project's own data volume. An init container of the backup image makes that folder, owned by Postgres.
- The `backup` sidecar (the backup image: WAL-G and `sibilla-backup`) writes to its backend's archive ("Backups of a backend" below), pushes the spool oldest first, takes a base backup a day (`WALG_DELTA_MAX_STEPS=6`: a full a week), deletes with `wal-g delete before FIND_FULL` what a restore to 14 days ago does not need (everything before the base backup newest at that time, and before the full backup it is a delta of, so the newest base backup always stays), uploads the project's keys (`sibilla/bundles/`) whenever they or the public key change, and checks the archive for holes with `wal-g wal-verify integrity` every hour. It reads the PGDATA it backs up through a read-only mount and connects to Postgres on loopback.
- The S3 settings and the public key are the `sibilla-backup` Secret, which the engine copies into the namespace on every create and settings move; only the sidecar mounts it. The jwt, keys, database password and function secrets are mounted in it read-only and optional, since the operator writes them after the database is up.
- Every base backup records the fingerprint of the public key it is encrypted with in its WAL-G sentinel (`backup-push --add-user-data '{"key":"<fingerprint>"}'`), since WAL-G records none. The sidecar reads the mounted public key every minute; when the newest base backup is not on that key (another key, or none recorded), it takes a full base backup at once, so a restore with the new private key needs nothing encrypted with the old one. It does the same when the newest base backup is on another timeline than the one Postgres writes on, as after a restore that went on in its own archive.
- The sidecar answers `GET /status` on port 9187 of the pod; `GET /platform/projects/<ref>/backups` passes it on with `enabled` and `reachable`, and the console shows it. The key fields are full upper-case fingerprints: `status.key` is the key the sidecar encrypts with now and `status.key_since` when it first saw it, `status.base_backups.newest_key` the key of the newest base backup (absent for one made before keys were recorded), `status.bundle.key` and `status.bundle.uploaded` the key and the name of the last copy of the keys this sidecar uploaded. A newest base backup on another key than `status.key` 30 minutes after the key appeared is a problem, and turns the state `failing`.
- Storage's files are backed up too (decision 0028). The operator runs Storage with its file backend on a volume of its own, `<fullname>-storage-data`, mounted at `/var/lib/storage` (`subPath: storage-data`). An object version is the file `<tenant>/<tenant>/<bucket>/<object name>/<version>`, where the tenant is the Project resource's name, `<ref>-supabase-project`, and its content type, cache control and encoding are `user.supabase.*` extended attributes of the file. A second `backup` container in the Storage pod (`sibilla-backup storage-sidecar`, as 100:101) mounts that volume read-only and the `sibilla-backup` Secret, and gets the tenant as `SIBILLA_STORAGE_TENANT`. Every 10 seconds it walks the volume. It leaves out `multiparts/` (S3 multipart uploads in progress), the hidden `.<uuid>.tmp` files Storage writes an upload to before renaming it into place, a resumable upload whose `<file>.json` gives a size the file has not reached yet, and that `.json` itself. A file is taken once it went 5 seconds without its content or attributes changing, because Storage copies an object straight into place, and it is digested and checked unchanged after the read. Each new content is encrypted with the install's public key as it streams to `storage/objects/<sha256>-<key fingerprint>` under the backend's archive path, digested again on the way: an object whose content is not its name is removed and the file taken at a later scan. When the tree changed, at most once a minute, the sidecar writes `storage/manifests/<UTC stamp>-<digest>.json`: the time, the key, the number of files and bytes and the objects in clear, and the tree itself (path, size, digest, mode, time, attributes) encrypted. A pass where an upload failed writes no manifest, so the newest one stays a whole tree. Once an hour it deletes the manifests older than the 14 days but the newest of those, then every object no remaining manifest names and older than an hour. A new key sends every file again under its new name. A project with no files has one manifest of an empty tree.
- The Storage sidecar answers `GET /status` on port 9187 of the Storage pod. The backups route adds it as `files` (`reachable`, `problem`, `status`): `status.manifest_at` and `status.manifest` are the newest manifest, `status.files` and `status.bytes` its totals, `status.pending` the files still being written, `status.last_error` and `status.failing_since` the last pass's failure. A failure lasting 2 minutes, or no manifest 30 minutes after the start, is a problem and turns its state `failing`. The console adds the files to the backup card and fails the card with them.
- `sibilla-api admin backup-key fingerprint` prints the fingerprint of the armored key on its stdin. `sibilla-api admin backup-key wait --key <fingerprint> [--timeout 30m]` waits for every healthy project's newest base backup and copy of its keys to be on that key, printing `  <ref>: base backup <name>, keys <name>` as each is, and the ones that are not, with why, at the end (exit 1). It exits 3 when the API pod it runs in has another key, which is a pod from before a restart.

`sibilla-api admin restore` makes a new project from a project's backups. It draws a ref, makes the namespace and a `sibilla-restore` Secret with the private key, runs the plan in a pod (`sibilla-restore-plan`: the base backup newest before the target, the archive listed, `wal-verify` from that backup up to the target, the newest copy of the keys) and removes the namespace if it refuses. It refuses too when the base backup records a key and the private key given is another one, naming both. Then it writes the old keys into the Secrets the operator will use. When the archive has a manifest of the Storage files, the plan takes the newest one not after the target, or the oldest when every one is later (the output says so), and the restore refuses when it is encrypted with another key than the private key given. It makes Storage's volume (5Gi, the chart's size) and writes the files onto it in a pod (`sibilla-restore-files`, as root like Storage itself): each object fetched, decrypted and checked against its digest, with its mode, time and attributes, under the new project's tenant; it refuses a volume that already holds files. An archive without a manifest restores without files, and the operator makes the volume. Then it makes the data volume, and recovers onto it in a pod (`sibilla-restore`) with the stock Postgres image, whose `restore_command` asks a WAL server in the same pod for one segment at a time, and stops it cleanly once it promoted. Only then is the chart installed; the engine hands the volumes and the Secrets to the operator's resources as their controller (Storage's volume with the `core.supabase.io/owner-uid` annotation the operator also checks), and the operator keeps the keys it finds. The project row is written last, with a `project.restored` audit event. The engine account may make pods only in project namespaces, with the backup image and the project's Postgres image, off the host (the `sibilla-engine-restore-pods-only` policy).

### The platform database's backups

With backup settings, the platform database (`sibilla-db`, the stock Postgres image) is archived the way a project's is (decision 0024, update of task 079). `scripts/manifests.sh` renders `deploy/platform.yaml` with the lines between `# backups:begin` and `# backups:end` when `BACKUPS=on`, and without them when `BACKUPS=off`; `install.sh` says which from the `sibilla-backup` Secret, so turning backups on through `--upgrade` changes the StatefulSet's template and restarts the database once, and the upgrade says so.

- Postgres runs with the same three archive settings, into `wal-spool/` of its volume. The `backup-spool` init container (`sibilla-backup platform-prepare`, as root) makes it, owned by 999:999, the stock image's postgres.
- The `backup` sidecar (`sibilla-backup platform-sidecar`, as 999:999) reads the database's system identifier on loopback as `sibilla` (trusted there by the stock image) and archives under `<prefix>/platform/archive/<system identifier>/`. A database a new install makes has a new identifier and so an archive of its own: it starts at the first segment again, and sharing a folder would overwrite the segments of the one before. It runs the project sidecar's loops but the keys': base backups, the retention, the push of the spool, `wal-verify`. Its status reports `without_keys` and needs no copy of keys to be `ok`.
- The dumps stay: `sibilla-platform-dump` runs `pg_dump` nightly and keeps every dump of the last 14 days, and always the newest, by the time in its name; `install.env` and `install-id` next to them are never deleted.

`install.sh --restore-platform <latest|time> [--restore-from <id>]`, with the private key on stdin, restores the database from its archive, in place, on a server running the same version:

1. A pod (`sibilla-db-restore-plan`, `sibilla-backup platform-plan`) lists the archives. It takes the one `--restore-from` names, or the only one; with several and no choice it refuses, naming them and the one of the database running now. It plans as a project's restore does (base backup, `wal-verify` to the target) and refuses the same way. A refusal changes nothing.
2. The private key goes into the Secret `sibilla-db-restore`. The API and the database are scaled to zero.
3. A pod (`sibilla-db-restore`, `deploy/platform-restore.yaml`) mounts the database's volume: it empties and makes `restoring-data/` and `restoring-wal-spool/`, fetches the base backup into the first, and runs the stock image on it with the `restore_command` of a project's restore, `recovery_target_action=promote` and the archive settings into the second. Once Postgres promoted and stopped cleanly, it writes `restored` on the volume.
4. The Secret and the pod are deleted, whatever happened. The database is scaled back: its init container, finding `restored`, moves `data/` and `wal-spool/` to `data.before-restore/` and `wal-spool.before-restore/` (replacing an older pair) and the restored ones in their place. Without the mark it changes nothing, so a failed restore leaves the database as it was. The role `sibilla` gets this install's password again (a database from another server's archive has that server's), and the API is scaled back.

The restored database has the system identifier of the archive it came from and goes on in that archive on a new timeline; the history file and what the recovery closed reach the archive from the restored spool, and the first base backup on the new timeline is taken at once.

The prefix check: `install.sh` draws an id once (`/var/lib/sibilla/install-id`) and, before it applies the platform, runs `sibilla-backup claim-prefix` in a pod (`deploy/backup-pod.yaml`) against the prefix it will write to, `<prefix>/platform/dumps/install-id`. Its own id passes. Another id refuses. No id passes, except on a new install when dumps are there, which are then another install's from before ids were recorded. `--backup-take-over` writes the install's id over another. An upgrade checks before it applies anything, against the settings its options give, through a Secret of their own deleted after.

An install or an upgrade without backups ends with one warning line, and a project's settings page in the console says `Off` under Backups, with what that costs.

### Restore into the same ref

Decision 0028. `sibilla-api admin restore --into <ref> --to <time|latest> --key <file|->` rebuilds the backend of a project of this install in its own ref, so its clients keep their URL and its keys, and the site, functions, domains, app, sign-in addresses and mail the row keeps line up with its data again. `--project` may be left out or be the same ref; `--org` and `--name` are refused, since the project keeps its own. `--generation` and `--prefix` work as for a restore into a new project.

It refuses, before anything is made:

| Case | Message |
|---|---|
| no row for the ref | `<ref> is not a project of this install: restore the platform database first, or restore it into a new project with --project` |
| a status other than `awaiting_restore` or `no_backend` | `<ref> is <status>: a restore goes into the ref of a project awaiting one or without a backend; restore it into a new project with --project instead` |
| `no_backend` and generation 0 | `<ref> never had a backend, so it has no backups` |
| the namespace `<ref>` exists | `<ref> has a stack in the cluster (the namespace <ref>): a restore into its ref needs it gone` |
| the archive has no base backup, a hole, or ends before the target | `refused, nothing was changed: <the plan's reason> (in <archive path>)` |

The source is the backend the row names (`backend_generation`), or `--generation`. The restored backend is the next one, `max(backend_generation, source) + 1`, with an archive of its own (`<prefix>/projects/<ref>-<n>`, "Backups of a backend" below): it starts a new WAL timeline, and the archive it was restored from stays as it was. A project in `no_backend` is first moved to `awaiting_restore` (`AwaitRestore`, within `max_projects`, audited as `project.restore_started`), so an add cannot start in the same namespace meanwhile; a restore that fails puts it back (`project.restore_abandoned`). A project in `awaiting_restore` already counts against `max_projects`.

Then the restore runs as one into a new project does, in the ref's namespace: the plan, the keys, the Storage files, the data. The chart is installed with the row's own auth settings and mail (`installAuth`), not the defaults, and with the next generation. Only then does the row move, in one transaction (`FinishRestoreInto` in `internal/store/restore.go`): to `creating`, `backend_generation` the new one, `backend_requested_at` now, the applied revisions the current ones, the sync token replaced by the one the namespace holds, and an audit event `project.restored` with `into`, `from` and `generation`. The reconciler then marks it `healthy` as it does an added backend, and the site's Ingress hands the API host back to the stack's once that serves it (`spec/sites.md`). A failure before that row moves removes the namespace. The functions' code is the platform's, so the functions-sync sidecar brings every active function back; their secrets come from the copy of the keys. A project restored from `no_backend` had its functions removed with its backend, so it comes back without them.

A known limit: when the backend was added or removed after the platform dump the rebuild started from, the row names an older generation than the bucket holds. `--generation` restores the newer one; a restore of the older one makes its next generation, whose archive may then be the newer backend's. Look at `<prefix>/projects/` in the bucket first.

### A stack missing at start

As the API starts, before its reconciler, it moves every project whose row says a stack runs for it and whose namespace is not in the cluster to `awaiting_restore` (`markMissingStacks` in `cmd/sibilla-api/missingstacks.go`): `healthy` and `upgrading` ones, a `creating` one past its 15 minutes, and a `removing_backend` one whose final copy is not recorded. A younger `creating` is one the reconciler has not reached yet; a removal with its copy, or without one, finishes on its own. The move is `MarkAwaitingRestore`, audited as `project.stack_missing` with the status it left. This is what a platform dump restored on a new server holds, and it is what keeps the reconciler from installing an empty backend into an archive that has data, the platform's moves from upgrading a release that is not there (`ErrNotDeployed`), and `install.sh --upgrade` from waiting on them: its query lists none of these. A namespace the API cannot read is logged and left for the next start.

A project in `awaiting_restore` answers `RESTORING`; every route that needs the stack answers 409 with `the backend of project <name> (<ref>) is waiting to be restored from its backups`, and its site and domains work. Only a delete or a restore into its ref moves it. The console and the `sibilla` CLI word it `waiting for restore`, in `warning`.

### What a project's owner can read

The mail Secret is in the project's namespace, whose code a project's owner runs: their functions run there, in the Edge Runtime. So the question is not the namespace, it is the pods.

Checked on the local environment with `SIBILLA_E2E_SMTP_AUTH=1` (`kubectl get pods -n <ref> -o json`, `kubectl auth can-i`):

- Only the `auth` container names `sibilla-smtp`: as `GOTRUE_SMTP_USER` and `GOTRUE_SMTP_PASS` from the Secret, and, when the mail server's certificate is signed by no public authority, as a read-only mount of its `ca.crt`.
- The Edge Runtime, which is where the tenant's functions run, has no volume, no environment and no mount of it: `kubectl get pods -n <ref> -o yaml | grep sibilla-smtp` finds the `auth` pod and nothing else.
- Every pod of a project, the Edge Runtime included, runs as the namespace's `default` ServiceAccount, and that account may read no Secret: `kubectl auth can-i get secrets --as=system:serviceaccount:<ref>:default -n <ref>` answers `no`, and `-n sibilla-system` answers `no`. The only binding in the namespace is `<ref>-engine`, which gives the API's own account the `sibilla-project` role.
- A function therefore cannot read the password from the cluster. It can still be in the environment of a function the owner writes only if the owner puts it there, which is their choice and their own Secret (`sibilla-secrets`), not this one.

What a function could still do, and this is not verified: call the Kubernetes API with the `default` account's token, which every pod has mounted. The account has no permission on Secrets, so the call is refused; the check above is that permission, and it is the whole of what decides it.

### Types

`GET /v1/projects/{ref}/types/typescript` forwards to the project's own postgres-meta and answers `{"types": "..."}`. The CLI decodes that object; a plain body is a decode error on its side.

The call is `GET http://<fullname>-meta.<ref>.svc.cluster.local:8080/generators/typescript`, with `included_schemas` passed through as a comma-separated query parameter when the request carries one. The operator names the Service `<fullname>-meta` and gives it port 8080, and the route is the generator route of the pinned `supabase/postgres-meta:v0.100.0` (`src/server/routes/generators/index.ts`, registered under `/generators/<language>` for every language marked `inProcess`, TypeScript among them). It needs no header: the container's own `PG_META_DB_*` environment already names the project's database, so no connection string is passed. A non-200 from meta, or no answer at all, is 502 with a JSON error, never a 200 with an empty body.

## The reconciler

A loop in the API process, started at boot, every five seconds. It keeps no state but the retries of the platform's moves: it reads the projects in `creating`, `deleting` and `removing_backend`, and the healthy ones whose auth settings revision, mail revision or platform revision is ahead of the applied one, from the store and works on them in goroutines of their own, so a slow install does not hold up the others. One project's error is logged and does not stop the loop. A project already being worked on is not started twice.

| Status | Step |
|---|---|
| `creating` | `engine.Create`, then `engine.Status`: `Ready` moves it to `healthy`, `Failed` or `ErrInstallFailed` to `failed`, otherwise wait |
| `creating`, an install that died | `engine.Status`: `Ready` moves it to `healthy`; otherwise `engine.Delete` and the next pass installs it from scratch |
| `deleting` | `engine.Delete`, then `MarkProjectDeleted`; a failed delete stays `deleting` and is retried on the next pass |
| `removing_backend` | the final copy, `engine.Delete`, then the stack's rows ("Remove a backend" below) |
| `healthy`, the auth or mail revision ahead of the applied one | `engine.EnsureSMTP`, `engine.WriteFunctionsMainConfigMap`, then `engine.ApplySettings` (a Helm upgrade), then the applied revisions move up; a failure is logged, the revisions stay pending and the project stays `healthy` |
| `healthy`, the platform revision ahead of the applied one | the same upgrade, for one project at a time; a failure is tried again after five minutes and the next project is moved meanwhile |

The settings a person made and the platform's own generation are separate queues: a PATCH is applied on the next pass and never waits for a server full of projects to move to a new image.

A release that never finished installing (`pending-install`) is what a process killed mid-install leaves behind, and nothing else will ever finish it. So the reconciler removes that project and lets the next pass install it again, which is also what makes a restart of the API mid-install safe.

An upgrade that applies auth settings and dies with the API leaves the release `pending-upgrade`, and Helm refuses every later upgrade while it is. Once it is older than the engine's 10 minute install timeout, which a live upgrade never outlives, the engine rolls the release back to its last good revision and upgrades again; a younger one is left alone and retried. So after an API restart mid-upgrade, the settings land within about 10 minutes.

A project in `creating` for longer than 15 minutes is moved to `failed`, with the reason in the audit event; for a backend added later the 15 minutes start at the add (`backend_requested_at`). The deadline is what catches an install that leaves no trace: the operator deletes a finished Job after 30 seconds, so a failed Job is visible only briefly.

Every status change is audited as `store.SystemActor`, with the reason.

A project in `no_backend` or `awaiting_restore` is never read by any of these: it has no release to install, upgrade or move. Its site's Ingress is the only thing the reconciler keeps for it (`spec/sites.md`), and a delete is the `deleting` step above, whose `engine.Delete` finds no release and no namespace.

### Limits

- One API replica. Two replicas would each run a reconciler and could start the same install twice. The engine is idempotent per project and the second install waits for the release, but the fix is a leader election, not more replicas. It is also why the API's Deployment is `Recreate` and not rolled: two APIs at once are two reconcilers, and both would run Helm on the same project.
- One login role per project: two CLI commands that mint at almost the same time race, and the second mint changes the password the first is still opening connections with, so the first fails with an authentication error and works when run again.
- The reconciler's own deadline is the only clock: a project that would come up after 15 minutes is marked failed even though the install is still running.
- No key rotation. The operator writes one signing key per project at creation and never adds one, and every service reads the keys from its environment at start, so the write routes of the Management API (`POST`/`PATCH`/`DELETE` on `api-keys`, `PUT api-keys/legacy`, `POST`/`PATCH`/`DELETE` on `signing-keys`, `POST signing-keys/legacy`) stay unregistered: answering them would be a lie, there is nothing behind them to change.
- The legacy HS256 keys stay on: the operator generates them and the stack reads them, so turning them off is not ours to do.
- Nothing refuses a secret key sent from a browser. The hosted platform rejects `sb_secret_` keys by their `User-Agent`; our Envoy does not check that, so a secret key pasted into a web client works. Doing that check would mean changing the operator's Envoy template.

## Projects without a backend

Decision 0026. A project can be created with no backend: its ref, its name, its site with its own certificate, its custom domains and who may reach it, and no namespace and no stack. It can get a backend later and lose it again (below).

### States

| From | To |
|---|---|
| `no_backend` | `creating` (only through the add below), `deleting` |
| `creating`, `healthy`, `failed` | `removing_backend` (only through the removal below), and their own steps above |
| `removing_backend` | `no_backend`, `deleting` |

The other statuses keep the lifecycle above. A create with `"backend": false` writes the row in `no_backend`, audited as `project.created` with `"backend": false`; one with a backend has `"backend": true` in the same event.

### The routes for a project with no backend

Every route keeps its organization check first, so an unknown or foreign ref is still 404 before anything here.

| Route | Answer with no backend |
|---|---|
| `GET /v1/projects`, `GET /v1/projects/{ref}` | 200, `status: INACTIVE`, and the `database` block as for any project, because `V1ProjectWithDatabaseResponse` requires it: the host a backend would have and the pinned Postgres |
| `DELETE /v1/projects/{ref}` | 200, the row in `deleting`; the reconciler's `engine.Delete` finds nothing and the row is marked deleted with its site |
| `api-keys`, `api-keys/{id}`, `api-keys/legacy`, `config/auth/signing-keys` and its `{id}` | 409 |
| `GET` and `PATCH config/auth` | 409; the stored settings stay |
| `config/storage`, `config/database/pooler` | 409, where a project with a backend gets constants in any status |
| `cli/login-role`, `database/query`, `database/migrations` (both), `types/typescript` | 409 |
| `secrets` (all three) | 409 |
| `functions` (every route, `functions/{slug}/body` included) | 409 |
| `/platform/projects/{ref}/studio-ticket`, `/platform/projects/{ref}/backups` | 409 |
| `/platform/projects/{ref}/site`, `site/deploys`, `site/rollback`, `site/domains` | as for any project (`spec/sites.md`) |
| `/platform/access-tokens` | not about a project, unchanged |

The 409 is one helper (`backendProject` in `cmd/sibilla-api/projects.go`) and one message for all of them, in `removing_backend` too: `project <name> (<ref>) has no backend: add one from the console or with sibilla backend add`. The console's button and that command arrive with steps 5 and 6 of decision 0026. While the backend is `creating`, `failed` or `upgrading` the routes keep their own message with the status in it.

A client calling `<ref>.<domain>` (supabase-js, a browser) gets the sites server's 503 (`spec/sites.md`).

### What the official CLI does

- `supabase link` (and `sibilla link`, which passes it through) reads `GET /v1/projects/{ref}` and, on `INACTIVE`, stops with `project is paused` and a suggestion to unpause it from the dashboard, before it reads any key: the pinned 3.2.0's own code, in the strings of its binary, and the e2e suite (`e2e/test/no-backend.test.ts`) checks the exit and the message. Which dashboard address it prints for a profile file is not verified; the CLI task records it. On `PAUSING` it prints `WARNING: Project status is PAUSING instead of Active Healthy` and goes on to the keys, which answer 409.
- `db push`, `db pull`, `functions deploy`, `secrets`, `gen types` reach one of the routes above and fail on its 409. How the CLI prints each is not recorded yet.
- `projects list` shows the project with its status.

### Add a backend

`POST /platform/projects/{ref}/backend`, no body, behind the access token and the organization check (another organization's project and an unknown ref are 404). It answers:

| Case | Answer |
|---|---|
| the project is `no_backend` | 202 with `V1ProjectResponse`, the row in `creating` (`COMING_UP`) |
| any other status | 409, `project <name> (<ref>) is <status>: only a project with no backend can get one` |
| the organization already runs `max_projects` backends | 403, the create's quota message |

In the transaction that moves the row (`AddBackend` in `internal/store/projects.go`):

- `backend_requested_at` is now and `backend_generation` grows by one;
- the auth, mail and platform applied revisions are set to the current ones, because the install renders all of them and a project must not be behind on its first second (as `CreateProject` does for the platform's revision);
- the `project_sync_tokens` row is removed if one is left, because `EnsureSyncToken` keeps a row it finds (`internal/store/sync.go`) and the new namespace's Secret holds a new token;
- an audit event `project.backend_added` with the generation.

Migration `0012` adds the two columns. `backend_generation` is 1 for a project created with a backend and 0 for one created without, so a first add makes it 1, and an add after a removal makes it 2 or more, with an archive of its own (below). An older API that meets these columns ignores them. `SetProjectStatus` does not make the `no_backend` to `creating` move: only the add does, so the row never skips the steps above.

The reconciler then runs the same `create` it runs for a new project. Its deadline is counted from `backend_requested_at` when it is set, not from `created_at`, so a project created long ago gets its whole 15 minutes.

The keys are born with the stack, so every key route answers the new keys once the project is `healthy`. The sign-in addresses and the mail a person set before are what the install renders; a project that never set them gets the default, its site address and its project URL.

While the stack comes up, the site's Ingress keeps the API host, and the sites server answers it with its `backend_coming_up` 503 (`spec/sites.md`), until the stack's own Ingress names that host and, with an issuer, its Certificate in the project's namespace is `Ready`. Then the site's Ingress drops the host on the reconciler's next pass and never takes it back while the project has its backend, so `<ref>.<domain>` always has a valid certificate. The two Ingresses name the same host for that short time; which one Traefik picks then is not verified. The API reads that Certificate through the `sibilla-project` role (decision 0012).

### The lifecycle with a backend that comes and goes

```mermaid
stateDiagram-v2
  [*] --> NoBackend: POST /v1/projects, backend false
  [*] --> Creating: POST /v1/projects
  NoBackend --> Creating: POST /platform/projects/{ref}/backend
  Creating --> Healthy
  Creating --> Failed
  Healthy --> Upgrading
  Upgrading --> Healthy
  Creating --> RemovingBackend: DELETE /platform/projects/{ref}/backend
  Healthy --> RemovingBackend
  Failed --> RemovingBackend
  RemovingBackend --> NoBackend: the reconciler removed the namespace
  NoBackend --> Deleting: DELETE /v1/projects/{ref}
  Creating --> Deleting
  Healthy --> Deleting
  Failed --> Deleting
  RemovingBackend --> Deleting
  Deleting --> Deleted
```

A create goroutine that finishes after a removal began tries to move the project to `healthy`, the store refuses `removing_backend` to `healthy`, and the reconciler logs it, as it logs any lost race (`setStatus` in `cmd/sibilla-api/reconciler.go`). A `failed` add is left by removing the backend, which keeps the project and its site, or by deleting the project.

An older API that meets a `no_backend` or `removing_backend` row (after an upgrade that rolled back its manifests, decision 0022) answers its status as `UNKNOWN`, never works on it, and its sites server serves it: the row leaves the previous version working. A removal it finds half done stays so until the newer API is back.

### Remove a backend

`DELETE /platform/projects/{ref}/backend`, behind the access token and the organization check (another organization's project and an unknown ref are 404), with the body `{"name": "<the project's name>"}`, plus `"without_copy": true` on an install with no backup settings. It answers:

| Case | Answer |
|---|---|
| a body that is not that JSON | 400, `the body must be {"name": "<the project's name>"}` |
| a name that is not exactly the project's | 400, `the name does not match: type <name> to remove the backend of <ref>` |
| backups on and `"without_copy": true` | 400, `this install keeps a final copy of every backend it removes: send the removal without without_copy` |
| no backup settings and no `"without_copy": true` | 409, `this install has no backup settings, so the database of <name> (<ref>) cannot be kept: send "without_copy": true to remove the backend and lose its data` |
| the project is `creating`, `healthy` or `failed` | 202 with `V1ProjectResponse`, the row in `removing_backend` (`PAUSING`) |
| any other status | 409, `project <name> (<ref>) is <status>: only a backend that is creating, healthy or failed can be removed` |

The name is asked for as the console's dialog asks for it, so a script that names the wrong project fails. The move is `RemoveBackend` in `internal/store/removebackend.go`, under the project's row lock: `backend_removal_copy` says whether this removal keeps a final copy, `backend_closed_at` is cleared, and an audit event `project.backend_removal_started` names the generation, the status it left and the copy. Migration `0013` adds the two columns; both are null while no removal runs.

The final copy is taken when the install has backup settings and the backend was `healthy`. A backend that is `creating` or `failed` never served a request, so it holds nothing of its owner's and goes without one, backups or not; a failed restore's data is still in its source's archive.

In the same request, every Studio session and ticket of the project ends, and the Envoy credential the Studio proxy caches for 30 seconds (`cmd/sibilla-api/envoyauth.go`) is forgotten. A Studio session also survives its 30 second check only while its project is `healthy` (`studioSessionValid` in `cmd/sibilla-api/studio.go`), so a session the request did not reach (another API process, a project going away by another road) ends too.

The reconciler then works on the project in three steps, each of which a later pass repeats until it holds:

1. **The fence and the final copy**, when the removal keeps one and `backend_closed_at` is not set yet. First the fence (below), then `engine.CloseArchive` (`internal/engine/close.go`): `select pg_walfile_name(pg_switch_wal())` as `supabase_admin`, which closes the segment being written and names it (on a database with nothing written since the last switch it names the segment closed before, already archived); then the backup sidecar's `GET /status` until its newest segment on S3 reaches that one (5 minutes at most); then a pod in the project's namespace, `sibilla-close-check`, runs the same plan as `admin restore` with `--target latest` on the backend's archive, reading the namespace's `sibilla-backup` Secret: a base backup, the WAL continuous from it through `wal-g wal-verify integrity`, and a copy of the keys. A plan that refuses, or that ends before the closed segment, is a failed copy. A good one is recorded (`MarkBackendClosed`): `backend_closed_at` and an audit event `project.backend_closed` with the generation, the archive's path, the closed segment, the base backup and the time the archive reaches. A fence that does not hold or a failed copy lifts the fence (`engine.LiftFence`), so the backend serves again; it is logged, audited as `project.backend_copy_failed` with the reason when the reason changes, and the fence and the copy are tried again after five minutes. A lift that fails is tried again on every pass meanwhile.
2. **The stack.** `engine.Delete`: the Helm release and the namespace, as a project delete does, with the fence still up. A failure is retried on the next pass, without a second copy.
3. **The rows** (`FinishBackendRemoval`), in one transaction that refuses a removal whose copy is not recorded: the status to `no_backend`; `backend_removal_copy` and `backend_closed_at` cleared; the `project_sync_tokens` row removed; every function of the project marked `REMOVED` with its code and files dropped, as `functions delete` does (`docs/spec/functions.md`), keeping its slug and version; an audit event `project.backend_removed` with the generation, whether a copy was kept and how many functions were removed. The site, its deploys, its domains, the auth settings and `project_mail` stay. The site's Ingress has named the API host since the removal began (`spec/sites.md`), so it now answers alone.

The function secrets, the database, the auth users, the Storage files and the keys are in the namespace and go with it.

#### The fence

The copy holds every commit up to the WAL switch, so before the switch `engine.FenceBackend` (`internal/engine/fence.go`) stops every way of writing to the database but the platform's own, each step safe to repeat:

| Way of writing | How it is stopped |
|---|---|
| The app through the API host (Traefik, the stack's Ingress, Envoy, then PostgREST, GoTrue, Storage, Realtime, the functions runtime) | The site's Ingress names the API host for the whole removal; the stack's Ingress gets the Traefik priority `1`, below the site's rule, so the host answers the sites server's 503 `{"code":"no_backend","message":"project <ref> has no backend"}` with CORS. A lift sets `10000`, above it. |
| The stack's own services (PostgREST, GoTrue, Storage, Realtime, the functions runtime, Studio, meta) and the database router (decision 0013) | The NetworkPolicy `sibilla-fence` in the project's namespace selects every pod and lets in only the API's pods (`app: sibilla-api` in `sibilla-system`) on 5432 and the backup sidecar's status port. A pod of the namespace then dials the database's address with `pg_isready` until it stops answering (`sibilla-fence-check`, the project's Postgres image, three minutes at most): a cluster that does not enforce the policy fails the fence. A direct connection through the router is closed after its TLS hello, without a message: the router never reads the stream it passes. |
| pg_cron and anything else inside the database | `/etc/postgresql-custom/conf.d/zz-sibilla-fence.conf`, written with `COPY ... TO` as `supabase_admin`, holds `cron.launch_active_jobs = off` and `default_transaction_read_only = on`; then `pg_reload_conf()`, and the fence waits until its own session sees both. The stock `postgresql.conf` reads every file of that folder, after the others by name. |
| Connections already open | `pg_terminate_backend` on every client backend and replication stream but the fence's own, then again after a second while any from outside the pod comes back (five rounds at most, else the fence fails). |
| The platform itself | The routes that reach a project's database (SQL, migrations, the login role, functions, Studio) need `healthy`; the settings queue and the platform's moves list only `healthy` projects. |

Nothing the fence does is in the copy: none of it is written to the WAL or the data directory. The file is on the database's volume, which no base backup holds; the sidecar's bundle leaves it out and a restore never writes it (`backup.FenceFile`), so a restored project never starts fenced. `LiftFence` writes the file back to a comment and reloads, removes the policy and gives the stack's Ingress its priority back. The fence stays up through the stack's deletion.

### Backups of a backend

A backend's archive is `<prefix>/projects/<ref>` for generation 1, which is every backend a project created with one has, and `<prefix>/projects/<ref>-<generation>` for the later ones (`backup.ArchivePath`), so a new backend never writes WAL into the archive of an old one: both start at timeline 1, and their segment names collide. The engine renders `SIBILLA_BACKEND_GENERATION` into the backup sidecar of a backend from generation 2 on; a pod without it is generation 1, so the first backend's pods render as before. `engine.Create` and `engine.ApplySettings` take the generation from the row's `backend_generation`, so a settings move never moves a backend to another archive.

`admin restore --project <ref>` restores the newest backend of a project of this install (`backend_generation`, which a removal keeps, so a project with no backend restores the one it last had) and takes `--generation <n>` for an older one. A source from another install is generation 1 unless `--generation` says otherwise. It prints the archive it reads. A restore with `--project` makes a new project, whose backend is its generation 1; one with `--into` makes the project's next backend ("Restore into the same ref" above).

A project without a backend has nothing to back up: its site is in the platform database, which is archived continuously and dumped daily with the rest. Nothing deletes a removed backend's archive: retention runs in the sidecar, which went with the stack. A backend's Storage files are under `storage/` of its archive path. The final copy waits for the database only: the files are as of the Storage sidecar's newest manifest when the stack went.

### The reconciler, upgrades and quotas

- `dispatch` lists `creating`, `deleting` and `removing_backend`; `no_backend` is never listed. The platform's moves and the settings queue list only `healthy` projects (`ProjectsWithPendingSettings` in `internal/store/smtp.go`), so a project without a backend is never moved and has nothing to restart on an upgrade.
- `install.sh --upgrade` waits for `removing_backend` as it waits for `deleting` (the query in `scripts/install.sh`), because both run Helm. A removal whose final copy keeps failing holds an upgrade until the wait gives up and names it.
- An add is a create: it is not one of the platform's moves, so decision 0022's one at a time does not hold it back, and an upgrade that is waiting waits for it too.

### Edge cases

- **A site built against an earlier backend** carries that backend's keys and has to be built and deployed again against a new one.
- **A backend is added or removed while a deploy runs.** A deploy holds the project's row lock for its transaction (`DeploySite` in `internal/store/sites.go`), so the status change waits for it, and the deploy no longer needs `healthy`, so it is not refused either way.
- **A removal while Studio is open.** The removal ends the project's Studio sessions at once: the console's frame shows the status, a Studio tab of its own gets 403 on its next request.
- **Domains across the change.** A domain belongs to the site, not to the stack: its row and its Ingress are untouched by an add or a removal, and its state is cert-manager's as before (decision 0023).
- **Sign-in addresses across the change.** They are columns of `projects` and the `project_mail` row, both in the platform database, so a removal keeps them and the next add renders them. A domain added while there was no backend still has to be added to the sign-in addresses to sign in from it.
- **A delete during a removal.** `removing_backend` to `deleting` is allowed; the delete's `engine.Delete` finishes the job, the final copy is not waited for, and the removal's last step finds the project going away and leaves it alone. A copy already recorded stays in the bucket.

## The console and the CLI for projects without a backend (planned)

Planned, not built: decision 0026 is the design, and its plan says which task builds which part (steps 5 and 6).

### The console

- **Projects.** The new project dialog has the name, the organization when there is more than one, and one switch, Backend, on by default. The list shows a project without a backend with the status word `site only` and its site address and last deploy like any other.
- **The menu.** A project without a backend has App (Overview, Site) and Project (Settings), and no Backend group. While it is `removing_backend` the Backend group stays, disabled, with the status, as for a project that is not healthy today.
- **Overview.** The name, the status and the ref, "Visit site" when a deploy is live, the site card. In the place of "Connect your app" a Backend card with one button, Add backend, which sends the add and lets the poll show `coming up` and then the keys. No Backups card.
- **Settings.** General, a Backend card, and the delete. With a backend, the Backend card holds Remove backend; without one, nothing but Add backend. The sign-in addresses, the mail, the API keys and the function secrets are there only with a backend.
- **Remove backend.** A dialog like the delete's: what goes (the database, the users, the files, the functions and their secrets, the keys), what stays (the site, its domains, its address), where the final copy will be (the backup bucket, or nothing when the install has no backups), and the project's name to type. Its danger button names the project.
- **The delete** of a project without a backend says the site and its domains go.
- **Studio open while the backend goes.** A backend page polls the status and shows it when the project stops being healthy, as it does today. The Studio proxy has ended the sessions already ("Remove a backend" above).
- Two words in the design system's status table: `site only` (`success`, a project with no backend, serving its site) and `removing backend` (`info`, doing what it should). `resting()` counts `INACTIVE` as resting, so the overview polls it every 30 seconds.

### The `sibilla` CLI

- `sibilla create <name> [--org <slug>] [--no-backend] [--json]` creates a project and prints its ref, its site address and, with a backend, that it is coming up. The official CLI's `projects create` stays passed through. The organization defaults to the only one, and more than one without `--org` is wrong usage.
- `sibilla backend [--project <p>] [--json]` prints whether the project has a backend and its status.
- `sibilla backend add [--project <p>] [--json]` asks for one and prints that it is coming up, with the command to watch it.
- `sibilla backend remove [--project <p>] [--confirm <name>] [--without-copy] [--json]` on a terminal prints what goes and asks for the project's name; off a terminal `--confirm` with the name is required, and anything else is exit 2. It prints where the final copy is once the platform says.
- `sibilla link <name-or-ref>` on a project with status `INACTIVE` does not pass through: it writes `supabase/.temp/project-ref` where `deploy` looks for it (`cmd/sibilla/linked.go`) and prints `<name> (<ref>) is linked; it has no backend, so only sibilla deploy, rollback and domains work here`. Otherwise it passes through as today.
- The status words of `sibilla projects` gain `site only` and `removing backend`.

# Scorecard: experiment B (Sibilla for the backend)

Date: 2026-11-22 and 23. Sibilla `main` at `739a2e1` (milestone 2 and HTTPS), installed with `make dist`, `make vm-up`, `make vm-install` on a local VM (`--tls-cert` with a test CA, Mailpit). Supabase CLI 3.2.0 with a profile, run from a separate worktree of Notes so the production link stays untouched.

Scope: the backend platform only, like A. The frontend part was skipped: it would be the same Coolify steps as A with another URL and key. Minutes were not timed. Redeploy, rollback, backups and updates were not tried.

## What worked

- Notes's own workflow, unchanged, only with `--profile` in front: `projects list`, `link`, `db push --remote --yes` (21 migrations on Postgres 17, no tunnel, no database password: the CLI minted a login role), `functions deploy --use-api` (three functions `ACTIVE`), `secrets set` and `secrets list` (shown as SHA-256 digests).
- Per-function `verify_jwt` read from Notes's `config.toml` (A had one switch for all functions).
- `pg_cron`, `pg_net` and Vault are there; the push cron reached `send-push` through the project's gateway and got 200.
- Studio opens from the console with no second login; magic link mail lands in Mailpit.
- `database/query` on the Management API runs SQL, which the MCP server uses too.

## Snags, in order

1. A host power loss killed the VM; `make vm-up` then failed because the old VM's SSH host key stayed behind. Fixed on `main` (`6c70c33`).
2. `install.sh` died at random with "Traefik's TLSStore CRD did not appear": `kubectl wait` fails at once on a CRD with no status yet. A real user could hit it. Fixed on `main` (`739a2e1`).
3. A fresh install means a new admin password, a new project and a new token: nothing to restore from.
4. The CLI profile is a file the user writes by hand; a missing profile gives a misleading "Unknown subcommand" error (CLI behaviour).
5. In zsh, a `--profile` flag kept in a variable is passed as one argument. A shell function works.
6. The CLI prints `https://supabase.com/dashboard/project/<ref>/...` after a deploy: hard-coded upstream, it ignores the profile's `dashboard_url`.
7. The platform puts no port in its URLs, so on the local VM (443 forwarded to 18443) the redirect to Studio needs `:18443` added by hand. Local-only.
8. Inside the cluster `*.vm.sibilla.localhost` resolves to the pod itself, so the Vault function URL had to be the project's internal gateway name (`<ref>-supabase-project-envoy:8000`). On a server with real DNS the public URL should work, like on the cloud; not verified.
9. The browser and the CLI must trust the test CA (`NODE_EXTRA_CA_CERTS`). Let's Encrypt removes this on a real server; not verified yet.

## What I missed (compared with Vercel plus Supabase Cloud)

- Frontend hosting: still a second product (Coolify, Vercel, Netlify).
- The auth settings (site URL, redirect allow list) have no route yet, so a frontend on another domain cannot be allowed for magic link redirects.
- A dashboard link the CLI prints that actually opens.

## Compared with A

| | A: Coolify template | B: Sibilla |
|---|---|---|
| Migrations | SSH tunnel to a container IP, `sslmode=disable`, database password | `db push --remote`, TLS, no password |
| Functions | copied by hand into a server folder | `functions deploy` |
| JWT per function | one switch for all | per function from `config.toml` |
| Secrets | service variables, visible to every container | `secrets set`, per project |
| Saving config | variables saved in part, no feedback | CLI and console, every call answers |
| Frontend | built and served (Railpack, nginx) | not available |
| Install | one command, a few minutes | `make` targets for the test VM, about 15 minutes, one random failure fixed |

## Gut feeling

To be filled by Marco.

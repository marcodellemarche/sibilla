# Experiment B: the app's backend on Sibilla, frontend on Coolify

The backend runs on Sibilla's own test VM; the frontend is a second application on experiment A's Coolify. Do it after A, with A's VM still up, on `main` with HTTPS (task 033; `docs/install.md` and `docs/testing.md` are the reference if an address below is off).

## 1. Sibilla on its VM

```bash
git pull   # in the repository
make dist
make vm-up
make vm-install   # installs with --domain vm.sibilla.localhost and Mailpit
```

The install prints the console address, the admin email and where the password is. Every host is HTTPS (decision 0018) on the VM's 443, forwarded to 18443: console `https://console.vm.sibilla.localhost:18443`, API `https://api.vm.sibilla.localhost:18443`, Mailpit `https://mail.vm.sibilla.localhost:18443`, a project at `https://<ref>.vm.sibilla.localhost:18443`, its database at `db.<ref>.vm.sibilla.localhost:5432`.

The certificate comes from a test CA that `make vm-install` writes to `.cache/vm/ca.crt` in the repository. Import it in the browser profile you test with (Chrome: Settings, Privacy and security, Security, Manage certificates, Authorities), and give it to the CLI with `export NODE_EXTRA_CA_CERTS=$PWD/.cache/vm/ca.crt`. On a real server Let's Encrypt replaces both steps; note how much this one cost you.

## 2. Project and CLI

In the console: create a project `app`, then an access token. In `~/app`, write a CLI profile (keep it outside the repository, for example `~/.config/sibilla/vm.yaml`):

```yaml
name: sibilla-vm
api_url: https://api.vm.sibilla.localhost:18443
dashboard_url: https://console.vm.sibilla.localhost:18443
project_host: vm.sibilla.localhost
```

Then, with the CLI version Sibilla tests (3.2.0):

```bash
export SUPABASE_ACCESS_TOKEN=<token from the console>
P="--profile $HOME/.config/sibilla/vm.yaml"
npx supabase@3.2.0 $P projects list
npx supabase@3.2.0 $P link --project-ref <ref>
npx supabase@3.2.0 $P db push --remote --yes
npx supabase@3.2.0 $P functions deploy --use-api
npx supabase@3.2.0 $P secrets set VAPID_PUBLIC_KEY=... VAPID_PRIVATE_KEY=... VAPID_SUBJECT=mailto:...
```

This is the same workflow as the app's CI against Supabase Cloud, only with the profile in front. Note every command that fails and its message: that is exactly what Sibilla exists to make work.

Known gaps to check, not to work around: the auth settings (site URL and redirect allow list must include the frontend's address, `http://app-b.exp-a.localhost:28080`) have no route in Sibilla yet; whether `pg_cron`, `pg_net` and Vault are available in a Sibilla project (push, step 5); `link` probes HTTPS on 443 and prints errors that do not matter.

## 3. Frontend on Coolify

On A's Coolify add a second application from the same repository, like in A, with:

- `VITE_SUPABASE_URL=https://<ref>.vm.sibilla.localhost:18443`
- `VITE_SUPABASE_PUBLISHABLE_KEY=<publishable key from the console>`
- `VITE_VAPID_PUBLIC_KEY=<public VAPID key>`
- domain `http://app-b.exp-a.localhost`, opened at `http://app-b.exp-a.localhost:28080`

The browser on the host reaches both VMs, so the frontend on A talks to the backend on Sibilla's VM directly.

## 4. Checklist and scorecard

Run the checklist in `README.md` and fill `results/b.md`. Magic link mails land in Sibilla's Mailpit. On the card, compare the backend part with A: same app, same migrations, two ways to run them.

At the end: `make vm-down` in the repository, `./vm.sh a down` here.

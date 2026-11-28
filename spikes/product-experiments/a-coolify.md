# Experiment A: the app on Coolify, frontend and Supabase template

Coolify 4.7.6 (latest stable on 2026-11-22, from `https://cdn.coollabs.io/coolify/versions.json`). Docs: https://coolify.io/docs. Facts below come from those docs; where a step says "check", the docs were not clear and finding out is part of the experiment.

## 1. VM and install

```bash
cd spikes/product-experiments   # from the repository root
./vm.sh a up
./vm.sh a ssh
# inside the VM; the argument pins the version (read from install.sh, not from the docs: check it really installs 4.7.6)
curl -fsSL https://cdn.coollabs.io/coolify/install.sh | sudo bash -s -- 4.7.6
```

Open `http://localhost:28000` and create the admin within 10 minutes of the install (after that the setup window closes: `sudo docker restart coolify`). Coolify manages its own host through SSH; the onboarding offers "localhost" as the server.

## 2. Mail catcher

Magic links need SMTP. Start Mailpit in the VM, on Coolify's Docker network so the Supabase stack can reach it (check the network name with `sudo docker network ls`, it is usually `coolify`):

```bash
sudo docker run -d --name mailpit --restart unless-stopped --network coolify -p 8025:8025 axllent/mailpit:v1.34.0
```

Its UI is `http://localhost:28025`; SMTP is `mailpit:1025` from inside that network.

## 3. Supabase

In Coolify: Projects, New, add a resource, Services, Supabase (https://coolify.io/docs/services/supabase).

- Give the API (Kong) the domain `http://supabase.exp-a.localhost`. From the host it is `http://supabase.exp-a.localhost:28080`.
- Set the auth SMTP variables to Mailpit (`mailpit`, port 1025, no TLS) and the site URL and redirect allow list to `http://app.exp-a.localhost:28080`.
- Note the generated keys: the template names the anon key `SERVICE_SUPABASEANON_KEY`.
- Known issues the docs list: public database access has a bug, Studio may show other stacks' logs, the gateway adds no CORS headers to functions (the app calls functions from the browser: check what breaks).

Schema. Postgres is not exposed by default. Pick one and note which:

- the docs' way: mark the database public and add a port mapping to `supabase-db` in the service's compose, then from the host `supabase db push --db-url ...`;
- an SSH tunnel to the database container: `./vm.sh a ssh -L 15432:<db container ip>:5432` and `supabase db push --db-url postgresql://postgres:<password>@127.0.0.1:15432/postgres`.

Run it from `~/app` (branch `main`, nothing to change). Then run the pgTAP tests the same way (`supabase test db --db-url ...`) if you want to see they pass.

Functions. There is no Management API here, so `supabase functions deploy` cannot work. Self-hosted Supabase reads functions from a folder mounted into the edge runtime: find it under `/data/coolify/services/<id>/volumes/functions/` in the VM, copy `supabase/functions/*` there (`scp -P 2231 ...` with the VM's key in `.cache/exp-a/`), set their secrets as environment variables of the functions container in Coolify, restart it.

Push (checklist step 5): follow section 5c of `~/app/SETUP_SUPABASE.md`: the Vault secrets `push_function_url` and `push_cron_secret`, the VAPID keys as function secrets. Check that `pg_cron`, `pg_net` and Vault are there in this stack.

## 4. Frontend

The app's repository is private. Two ways, pick one and note it:

- a deploy key: Coolify shows a public key, add it in GitHub (repo settings, Deploy keys, read only) and remove it at the end;
- the GitHub App: Coolify creates it for you. Webhooks cannot reach a local VM, so pushes will not deploy by themselves: use the Deploy button.

Application settings:

- Build pack: Nixpacks or Railpack (Static means already built files, the app needs `npm run build`). Output `dist`.
- Single-page app fallback to `index.html`: the app's `vercel.json` does it on Vercel. Find the Coolify equivalent.
- Build variables: `VITE_SUPABASE_URL=http://supabase.exp-a.localhost:28080`, `VITE_SUPABASE_ANON_KEY=<anon key>`, `VITE_VAPID_PUBLIC_KEY=<public VAPID key>`. Vite reads them at build time, so mark them as build variables.
- Domain: `http://app.exp-a.localhost`, then open `http://app.exp-a.localhost:28080`. If the proxy answers 404 because the browser sends the port in the Host header, note it and try `http://app.exp-a.localhost:28080` as the domain.

## 5. Checklist and scorecard

Run the checklist in `README.md`, fill `results/a.md`. For step 6 change a string on a branch, deploy that branch, then go back to the previous deploy (look for Coolify's rollback).

Keep the VM: experiment B deploys a second frontend of the app on this Coolify.

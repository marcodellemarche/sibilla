# Experiment C: the app on Appwrite, Sites included

Appwrite 2.7.4 (latest release on 2026-11-22, https://github.com/appwrite/appwrite/releases; the docs' commands still show 2.7.2, swap the tag). Docs: https://appwrite.io/docs/advanced/self-hosting/installation.

The app cannot run on Appwrite unchanged: Appwrite has no Postgres with SQL, no row-level security, no `pg_cron`. A second model ported it on the branch `exp/appwrite` of the app's repository (worktree `~/app-appwrite`). Read its `PORT.md` first: what works, what does not, what it cost. That cost is part of this experiment's result, so copy its hours to the scorecard as a separate line ("port").

## 1. VM and install

```bash
cd spikes/product-experiments   # from the repository root
./vm.sh c up
./vm.sh c ssh
# inside the VM
curl -fsSL https://get.docker.com | sudo sh
mkdir -p ~/appwrite && cd ~/appwrite
sudo docker run -it --rm --publish 20080:20080 \
  --volume /var/run/docker.sock:/var/run/docker.sock \
  --volume "$(pwd)"/appwrite:/usr/src/code/appwrite:rw \
  --entrypoint=install appwrite/appwrite:2.7.4
```

The wizard answers on `http://localhost:32080` from the host, with a one-time secret in the URL it prints. In it:

- hostname `appwrite.exp-c.localhost`, no HTTPS (a local VM cannot get a Let's Encrypt certificate; Appwrite would make a self-signed one);
- database: PostgreSQL if offered (it is only the storage behind Appwrite's own API, not a database you write SQL against);
- HTTP port 80, HTTPS port 443 (the VM's, forwarded to 38080 and 38443).

After it, in `~/appwrite/appwrite/.env` check `_APP_DOMAIN_SITES` and `_APP_DOMAIN_FUNCTIONS` (use `sites.exp-c.localhost` and `functions.exp-c.localhost`) and set `_APP_OPTIONS_ROUTER_FORCE_HTTPS=disabled`, then `sudo docker compose up -d`. The console is `http://appwrite.exp-c.localhost:38080`.

## 2. Mail catcher

```bash
sudo docker run -d --name mailpit --restart unless-stopped --network appwrite -p 8025:8025 axllent/mailpit:v1.34.0
```

Check the compose network name first (`sudo docker network ls`). Set `_APP_SMTP_HOST=mailpit`, `_APP_SMTP_PORT=1025` in `.env` and, if Appwrite refuses a private address, `_APP_ALLOWED_INTERNAL_ADDRESSES`. Restart. The UI is `http://localhost:38025`.

## 3. Project, schema, functions, site

Follow `~/app-appwrite/appwrite/README.md`: it sets up an empty Appwrite project from `appwrite.config.json` with the Appwrite CLI (tables, permissions, functions, the site) and says how to build and deploy the site. Deploying the site from git needs Appwrite's GitHub App configured on the instance (`_APP_VCS_GITHUB_*`); a manual upload of the built folder works without it. Note which one you used.

If functions start failing with `fetch failed` or an executor timeout after the stack was stopped and started, `sudo docker compose restart` the whole stack: on the port's local instance only a full restart brought the function runtimes back.

## 4. Checklist and scorecard

Run the checklist in `README.md` against `PORT.md`'s list of what is supposed to work, and fill `results/c.md`. For step 6 Appwrite keeps every deployment of a site and can activate an older one.

At the end: `./vm.sh c down`.

<p align="center">
  <img src="docs/sheet.svg" alt="Sibilla, technical sheet" width="360">
</p>

<h1 align="center">Sibilla</h1>

<p align="center"><b>Your own Supabase, one command.</b></p>

<p align="center"><sub>for myself · Go / Postgres · part of <a href="https://marcodellemarche.com">marcodellemarche.com</a></sub></p>

## On the sheet

1. One command to install it on a server
2. Each project is isolated, with its own Postgres
3. Auth, API, realtime, storage, functions and Studio from the official images
4. The supabase CLI works against it unchanged
5. Signed releases, and a failed upgrade rolls itself back
6. Continuous encrypted backups

## About

Sibilla is a self-hosted platform. You run one command on a server, open a console, and create projects. Each project is an isolated backend with its own Postgres, auth, REST API, realtime, storage, functions and Studio, and it can serve the app's web frontend too.

The official `supabase` command-line tool works against it unchanged: `link`, `db push`, `functions deploy` and the rest. Our own CLI, `sibilla`, signs you in and deploys the frontend.

We build only the control plane (the API, the console, the CLI, the deploys). Every Supabase service runs from its unmodified upstream image, at a pinned version. Sibilla is not affiliated with Supabase.

## Where it is

Early, but it runs. Projects, the database workflow, functions, keys, site deploys with rollback and custom domains, each project's own auth mail, upgrades, continuous encrypted backups with restore to a second, and one console with Studio inside all work, and the end-to-end suite covers them on a fresh server. It is meant for one developer and a handful of apps per server, not for hundreds of untrusted tenants (yet).

See it: [a tour of the console](https://marcodellemarche.github.io/sibilla/), in your browser with made-up data.

What is done and what comes next: [docs/status.md](docs/status.md) and [docs/roadmap.md](docs/roadmap.md). Why it exists: [docs/vision.md](docs/vision.md).

## Install on a server

You need an Ubuntu server (24.04 or 20.04, amd64 or arm64), a domain with a wildcard DNS record pointing at it, and ports 80 and 443 open.

1. On the server, download a release for its architecture (`amd64` or `arm64`) from [the releases](https://github.com/marcodellemarche/sibilla/releases), with `SHA256SUMS` and `SHA256SUMS.sig`, and check them against the release key ([docs/install.md](docs/install.md#installing) has the commands; `make dist ARCH=arm64` builds one instead):

   ```sh
   ssh-keygen -Y verify -f release-signers -I release@sibilla -n sibilla-release -s SHA256SUMS.sig < SHA256SUMS
   sha256sum -c --ignore-missing SHA256SUMS
   ```

2. Unpack and install:

   ```sh
   tar -xzf sibilla-<version>-<arch>.tar.gz
   cd sibilla-<version>-<arch>
   sudo ./install.sh --domain sibilla.example.com --admin-email me@example.com \
     --acme-email me@example.com --with-test-mail
   ```

   `--acme-email` gets the certificates from Let's Encrypt. `--with-test-mail` catches every email in Mailpit at `mail.<domain>`; pass `--smtp-*` instead to send real mail. The script prints the addresses and the admin password once (it also stays in `/var/lib/sibilla/admin-password`).

3. Open `https://console.<domain>`, sign in, and create a project.

To upgrade later, run `sudo sibilla-upgrade <version>` (the latest release without one): it checks the release's signature, keeps the settings, dumps the platform database first and goes back by itself if the new version does not come up.

Every option, mail through Resend, your own certificate, firewalls and Oracle Cloud: [docs/install.md](docs/install.md).

## Use it from your laptop

The bundle has the `sibilla` CLI for Linux and macOS in `cli/`. Make an access token in the console, then:

```sh
sibilla login --address https://sibilla.example.com
sibilla projects                 # your projects
sibilla link my-app              # link this folder to a project
sibilla db push                  # any command of the official Supabase CLI
sibilla functions deploy hello
sibilla deploy dist              # publish the built frontend
sibilla rollback                 # put the previous deploy back live
```

The first command that needs the official CLI downloads the pinned version once. From the app, `supabase-js` talks to `https://<ref>.<domain>` like it would to supabase.com, and the site lives at `https://<ref>.site.<domain>`.

## Develop

You need Docker, Go and Node. Everything runs on your machine in a k3d cluster:

```sh
make check      # format, vet, lint, unit tests
make env-up     # the platform at https://console.sibilla.localhost:18443
make e2e        # the end-to-end suite (CLI, supabase-js, the console in a browser)
make env-down
make box-e2e    # the whole suite against the real install, in a throwaway server
```

[docs/testing.md](docs/testing.md) explains how to verify anything, [CONTRIBUTING.md](CONTRIBUTING.md) how a change is shaped, and [AGENTS.md](AGENTS.md) how we work.

## Docs

| What | Where |
|---|---|
| The idea and who it is for | [docs/vision.md](docs/vision.md) |
| How the pieces fit | [docs/architecture/](docs/architecture/) |
| Decisions, one per file | [docs/decisions/](docs/decisions/) |
| The API, sites and the rest | [docs/spec/](docs/spec/) |
| The look: palette, type, terminal | [docs/design/system.md](docs/design/system.md) |
| Known gaps | [docs/backlog.md](docs/backlog.md) |

The look comes from the Sibillini mountains: limestone and cave dark for the surfaces, the blue of the far mountains for the main action, the pasture green for what worked. The mark is the ridge of Monte Sibilla, with the Sibyl's cave at its foot.

## License

Apache License 2.0, see [LICENSE](LICENSE) and [NOTICE](NOTICE). Security issues: [SECURITY.md](SECURITY.md).

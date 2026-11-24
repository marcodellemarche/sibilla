# Install on a server

One command installs the platform on a fresh Ubuntu 24.04 server (amd64): k3s, the community operator, the platform database, the API, the console, the 5432 router and, on a test install, Mailpit. After it, a project can be created through the API and reached from another machine, and the CLI links it and pushes a migration through the router.

Every host answers on HTTPS, port 443; port 80 only redirects to it. The certificates come from Let's Encrypt or from the operator (decision 0018). Upgrades and ARM are not part of the install.

## The bundle

`make dist` builds `dist/sibilla-<git describe>.tar.gz`. It holds:

| File | What it is |
|---|---|
| `install.sh` | the install, run as root on the server |
| `manifests.sh` | the renderer that fills the manifest placeholders |
| `deploy/platform.yaml`, `deploy/mailpit.yaml` | the platform and the test mail catcher, with `__PLACEHOLDERS__` |
| `deploy/https.yaml`, `deploy/https-certificate.yaml`, `deploy/letsencrypt.yaml` | the HTTPS setup: the redirect and the default certificate, the platform certificate and the Let's Encrypt issuer |
| `charts/supabase-operator.tgz` | the pinned operator chart, so the install needs no chart repository |
| `charts/cert-manager.tgz` | the pinned cert-manager chart, installed only for Let's Encrypt |
| `k3s` | the pinned k3s binary, checked by SHA-256 before it runs |
| `helm` | the pinned Helm CLI, checked by SHA-256 |
| `cli/sibilla-<os>-<arch>` | the `sibilla` CLI for linux and darwin on amd64 and arm64, in `SHA256SUMS` like every other file |
| `images.tar` | our three images (API, console, router) as one `docker save` archive |
| `versions.env` | every pin the install reads |
| `bundle.env` | the version the bundle was built from, which the image tags carry |
| `SHA256SUMS` | the checksum of each file, checked before anything runs |

Upstream images (Postgres, GoTrue, PostgREST, Realtime, storage, Studio, Envoy, the operator, cert-manager) are not in the bundle: the server pulls them from their registries, at the versions pinned in `deploy/versions.env`.

## The CLI on a laptop

`make dist` builds four binaries into `cli/`, and they are the ones a person copies to their machine: the server installs nothing new.

| File | Runs on |
|---|---|
| `cli/sibilla-linux-amd64` | linux on Intel or AMD |
| `cli/sibilla-linux-arm64` | linux on ARM |
| `cli/sibilla-darwin-amd64` | macOS on Intel |
| `cli/sibilla-darwin-arm64` | macOS on Apple silicon |

Copy the one for the machine, make it executable, sign in:

```sh
chmod +x sibilla-darwin-arm64
./sibilla-darwin-arm64 login --address https://sibilla.example.com
```

`login` asks for the access token, typed without echo, and for the platform address when `--address` is not given. The token comes from the console's access-token page. A platform whose certificate comes from an authority the machine does not trust (a test install with its own CA) needs `--ca <file>`, the authority in PEM.

After that `sibilla projects` lists the projects and every command of the official Supabase CLI works through it: `sibilla db push`, `sibilla functions deploy`, `sibilla link <name>`. The first command that needs the official CLI downloads it once into `~/.cache/sibilla/supabase-cli/<version>-<os>-<arch>/`, checked against the pin; `SIBILLA_SUPABASE_CLI=<path>` uses a copy the machine already has instead.

A built folder goes to the project's site with `sibilla deploy <dist>`, which prints where it is live, and an earlier deploy comes back with `sibilla rollback [number]`. Both take `--project <name-or-ref>` and, without it, act on the project linked in the working directory by `sibilla link`. The limits and the rules of what a folder may hold are in `docs/spec/sites.md`.

## Installing

Copy the bundle to the server, unpack it, run the script:

```sh
tar -xzf sibilla-<version>.tar.gz
sudo ./install.sh --domain sibilla.example.com --admin-email me@example.com \
  --smtp-host smtp.example.com --smtp-port 587 --smtp-sender Sibilla \
  --acme-email me@example.com
```

For a test install with a mail catcher instead of a real SMTP server, pass `--with-test-mail`: Mailpit answers at `mail.<domain>` and every project's auth sends its mail there.

| Option | Meaning |
|---|---|
| `--domain <d>` | the domain projects live under: a project is `<ref>.<d>`, the API `api.<d>`, the console `console.<d>`, Studio `<ref>.studio.<d>`, its site `<ref>.site.<d>`, the database `db.<ref>.<d>:5432` |
| `--admin-email <e>` | the first user, and the address its password belongs to |
| `--with-test-mail` | install Mailpit at `mail.<domain>` |
| `--smtp-host <h>`, `--smtp-port <p>`, `--smtp-sender <name>` | where a project's auth sends mail, when it is not the test catcher |
| `--acme-email <e>` | get the certificates from Let's Encrypt; it writes to this address about the account |
| `--tls-cert <file>`, `--tls-key <file>` | a certificate you bring (PEM, chain included) and its key, instead of Let's Encrypt |

Every name under the domain must resolve to the server, at the API, the console, the project hosts, the Studio hosts and the site hosts. A wildcard `*.<domain>` record covers the projects, the Studio hosts and the site hosts; the API and console are two more records, or part of the same wildcard.

## Certificates

Pass exactly one of the two.

**Let's Encrypt** (`--acme-email`). The install adds cert-manager and an issuer for the Let's Encrypt production directory with the HTTP-01 challenge. One certificate covers `api.<domain>` and `console.<domain>` (and `mail.<domain>` on a test install); every project gets its own for `<ref>.<domain>`, `<ref>.studio.<domain>` and `<ref>.site.<domain>` when it is created, and loses it when it is deleted. cert-manager renews them. What it needs:

- the DNS records above, public, pointing at the server;
- ports 80 and 443 reachable from the internet: Let's Encrypt fetches the challenge on 80, follows the redirect to 443 and reads it there;
- at most 50 new certificates a week for one registered domain (Let's Encrypt's limit): one per project plus one for the platform. Create more projects than that in a week and bring a wildcard instead.

A project answers with a valid certificate a few seconds to a minute after it is created; until then the server presents its fallback certificate. When the platform certificate is not issued within five minutes the install still finishes, with a warning; `k3s kubectl describe certificate -n sibilla-system sibilla-platform` says why (usually DNS or a closed port 80).

**Your own certificate** (`--tls-cert`, `--tls-key`). A certificate wildcard covers one label, so it must carry three names, `*.<domain>`, `*.studio.<domain>` and `*.site.<domain>`: the install checks every name it needs and that the key belongs to the certificate, and refuses otherwise. It becomes the server's default certificate, so every project is covered with nothing issued per project. A wildcard from Let's Encrypt needs the DNS-01 challenge and your DNS provider's credentials: get it with your own tooling (certbot with your provider's plugin, for instance) and bring it. To renew, run the install again with the same arguments and the new files: it replaces the certificate and changes nothing else.

The script:

1. Checks the bundle against `SHA256SUMS`, and k3s and helm against their pins.
2. Refuses a machine whose k3s it did not make, and one whose port 80, 443 or 5432 is already taken. With `--tls-cert`, refuses a certificate that does not cover the names or does not match the key.
3. Writes `/etc/sibilla/resolv.conf`, without the host's search domains, and points the kubelet at it.
4. Installs k3s `v1.37.2+k3s1` as a systemd unit and waits for the node.
5. Imports `images.tar` into k3s's containerd.
6. Installs the operator chart, then HTTPS (the redirect on port 80, the read timeout an upload needs, the certificate, and cert-manager with its issuer for Let's Encrypt), then the platform, and waits until the database, the API, the console, the sites server and the router are ready.
7. Runs `admin bootstrap` for `--admin-email` and writes its password to `/var/lib/sibilla/admin-password` (mode 600).
8. Prints the console URL, the API URL and where the password is.

Run it a second time with the same arguments and it says the install is already there and changes nothing. Run it with different arguments on a machine that already has Sibilla and it refuses, because changing the domain under a live install would break every project's URLs.

## After the install

| What | Where |
|---|---|
| Console | `https://console.<domain>` |
| API | `https://api.<domain>` |
| A project | `https://<ref>.<domain>` |
| Studio | `https://<ref>.studio.<domain>` |
| A project's site | `https://<ref>.site.<domain>` |
| A project's database | `db.<ref>.<domain>:5432`, TLS, the server name picks the project |
| The first user's password | `/var/lib/sibilla/admin-password`, root only |
| Its access token | `/var/lib/sibilla/admin-token`, root only |
| What the install recorded | `/var/lib/sibilla/install.env` |

The console signs in with the first user's address and that password. An access token for the CLI comes from the console's access-token page, or from `sibilla-api admin bootstrap` in the API pod.

## The resolv.conf the kubelet uses

k3s on a real host reads the host's `/etc/resolv.conf`, search domains included, and hands it to every pod. With `ndots:5`, a lookup of an in-cluster name from Go also tries `<name>.<host search domain>` against the host's resolvers first, so every query waits on DNS that knows nothing about the cluster. On a machine with a home router's and a VPN's search domains that was 68 ms per query here, and seconds on a slower resolver.

The install writes `/etc/sibilla/resolv.conf` with the host's nameservers and no search domains, and sets `resolv-conf` in `/etc/rancher/k3s/config.yaml` to that file. The pods then get only the cluster's own search domains.

## Uninstalling

There is no uninstall beyond taking the server away: stop `k3s.service`, remove `/var/lib/rancher/k3s`, `/var/lib/sibilla`, `/etc/sibilla` and `/etc/rancher/k3s`. A server that runs something else must not be installed on: the script refuses a k3s it did not make, but it cannot know about anything else.

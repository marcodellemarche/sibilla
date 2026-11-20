# Install on a server

One command installs the platform on a fresh Ubuntu 24.04 server (amd64): k3s, the community operator, the platform database, the API, the console, the 5432 router and, on a test install, Mailpit. After it, a project can be created through the API and reached from another machine, and the CLI links it and pushes a migration through the router.

The install is HTTP only, on port 80. TLS, upgrades and ARM are not part of it.

## The bundle

`make dist` builds `dist/sibilla-<git describe>.tar.gz`. It holds:

| File | What it is |
|---|---|
| `install.sh` | the install, run as root on the server |
| `manifests.sh` | the renderer that fills the manifest placeholders |
| `deploy/platform.yaml`, `deploy/mailpit.yaml` | the platform and the test mail catcher, with `__PLACEHOLDERS__` |
| `charts/supabase-operator.tgz` | the pinned operator chart, so the install needs no chart repository |
| `k3s` | the pinned k3s binary, checked by SHA-256 before it runs |
| `helm` | the pinned Helm CLI, checked by SHA-256 |
| `images.tar` | our three images (API, console, router) as one `docker save` archive |
| `versions.env` | every pin the install reads |
| `bundle.env` | the version the bundle was built from, which the image tags carry |
| `SHA256SUMS` | the checksum of each file, checked before anything runs |

Upstream images (Postgres, GoTrue, PostgREST, Realtime, storage, Studio, Envoy, the operator) are not in the bundle: the server pulls them from their registries, at the versions pinned in `deploy/versions.env`.

## Installing

Copy the bundle to the server, unpack it, run the script:

```sh
tar -xzf sibilla-<version>.tar.gz
sudo ./install.sh --domain sibilla.example.com --admin-email me@example.com \
  --smtp-host smtp.example.com --smtp-port 587 --smtp-sender Sibilla
```

For a test install with a mail catcher instead of a real SMTP server, pass `--with-test-mail`: Mailpit answers at `mail.<domain>` and every project's auth sends its mail there.

| Option | Meaning |
|---|---|
| `--domain <d>` | the domain projects live under: a project is `<ref>.<d>`, the API `api.<d>`, the console `console.<d>`, Studio `<ref>.studio.<d>`, the database `db.<ref>.<d>:5432` |
| `--admin-email <e>` | the first user, and the address its password belongs to |
| `--with-test-mail` | install Mailpit at `mail.<domain>` |
| `--smtp-host <h>`, `--smtp-port <p>`, `--smtp-sender <name>` | where a project's auth sends mail, when it is not the test catcher |

Every name under the domain must resolve to the server, at the API, the console, the project hosts and the Studio hosts. A wildcard `*.<domain>` record covers the projects and Studio; the API and console are two more records, or part of the same wildcard.

The script:

1. Checks the bundle against `SHA256SUMS`, and k3s and helm against their pins.
2. Refuses a machine whose k3s it did not make, and one whose port 80 or 5432 is already taken.
3. Writes `/etc/sibilla/resolv.conf`, without the host's search domains, and points the kubelet at it.
4. Installs k3s `v1.37.2+k3s1` as a systemd unit and waits for the node.
5. Imports `images.tar` into k3s's containerd.
6. Installs the operator chart, then the platform, and waits until the database, the API, the console and the router are ready.
7. Runs `admin bootstrap` for `--admin-email` and writes its password to `/var/lib/sibilla/admin-password` (mode 600).
8. Prints the console URL, the API URL and where the password is.

Run it a second time with the same arguments and it says the install is already there and changes nothing. Run it with different arguments on a machine that already has Sibilla and it refuses, because changing the domain under a live install would break every project's URLs.

## After the install

| What | Where |
|---|---|
| Console | `http://console.<domain>` |
| API | `http://api.<domain>` |
| A project | `http://<ref>.<domain>` |
| Studio | `http://<ref>.studio.<domain>` |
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

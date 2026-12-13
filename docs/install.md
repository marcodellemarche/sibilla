# Install on a server

One command installs the platform on a fresh Ubuntu server, 24.04 or 20.04, on amd64 or arm64: k3s, the community operator, the platform database, the API, the console, the 5432 router and, on a test install, Mailpit. After it, a project can be created through the API and reached from another machine, and the CLI links it and pushes a migration through the router.

Every host answers on HTTPS, port 443; port 80 only redirects to it. The certificates come from Let's Encrypt or from the operator (decision 0018). A newer release moves an install forward with `sudo sibilla-upgrade <version>`.

## The bundle

`make dist` builds `dist/sibilla-<git describe>-<arch>.tar.gz`, for this machine's architecture by default. `ARCH=amd64` and `ARCH=arm64` build the other one, and the images are cross-compiled by Go, so neither needs emulation. A release has both, built by `make release VERSION=X.Y.Z` (decision 0025). The archive unpacks into one folder named after itself, `sibilla-<version>-<arch>/`, which holds:

| File | What it is |
|---|---|
| `install.sh` | the install, run as root on the server |
| `sibilla-upgrade`, `release-signers` | the upgrade command and the release key it checks signatures with, which the install puts in `/usr/local/bin` and `/var/lib/sibilla` |
| `manifests.sh` | the renderer that fills the manifest placeholders |
| `deploy/platform.yaml`, `deploy/mailpit.yaml` | the platform and the test mail catcher, with `__PLACEHOLDERS__` |
| `deploy/https.yaml`, `deploy/https-certificate.yaml`, `deploy/letsencrypt.yaml` | the HTTPS setup: the redirect and the default certificate, the platform certificate and the Let's Encrypt issuer |
| `charts/supabase-operator.tgz` | the pinned operator chart, so the install needs no chart repository |
| `charts/cert-manager.tgz` | the pinned cert-manager chart, installed only for Let's Encrypt |
| `k3s` | the pinned k3s binary, checked by SHA-256 before it runs |
| `helm` | the pinned Helm CLI, checked by SHA-256 |
| `cli/sibilla-<os>-<arch>` | the `sibilla` CLI for linux and darwin on amd64 and arm64, in `SHA256SUMS` like every other file; the console's image carries the same four at `/cli`, which is where a server serves them |
| `images.tar` | our three images (API, console, router) as one `docker save` archive |
| `versions.env` | every pin the install reads |
| `bundle.env` | the version the bundle was built from, which the image tags carry, its architecture, and the date of its commit, which an upgrade compares with the install record |
| `SHA256SUMS` | the checksum of each file, checked before anything runs |

A bundle holds one architecture only: its k3s and its helm are the release binaries of that architecture, and `bundle.env` names it. `install.sh` refuses a bundle of another architecture with one line naming both, before it changes anything. Upstream images (Postgres, GoTrue, PostgREST, Realtime, storage, Studio, Envoy, the operator, cert-manager) are not in the bundle: the server pulls them from their registries, at the versions pinned in `deploy/versions.env`, and every one of them has an arm64 variant.

## The CLI on a laptop

`make dist` builds four binaries into `cli/`, and they are the ones a person copies to their machine: the server installs nothing new. The console's image builds the same four from the same sources, so the server also serves them (below).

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

A server also serves the CLI of the version it runs, so a machine can download the one that matches instead of copying a binary: `https://console.<domain>/cli/sibilla-linux-amd64`, `-linux-arm64`, `-darwin-amd64` and `-darwin-arm64`, with their `SHA256SUMS` next to them. A GitHub Actions workflow does exactly that and deploys a built folder on every push; `docs/github-actions.md` has the whole file.

After that `sibilla projects` lists the projects and every command of the official Supabase CLI works through it: `sibilla db push`, `sibilla functions deploy`, `sibilla link <name>`. The first command that needs the official CLI downloads it once into `~/.cache/sibilla/supabase-cli/<version>-<os>-<arch>/`, checked against the pin; `SIBILLA_SUPABASE_CLI=<path>` uses a copy the machine already has instead.

A built folder goes to the project's site with `sibilla deploy <dist>`, which prints where it is live, and an earlier deploy comes back with `sibilla rollback [number]`. Both take `--project <name-or-ref>` and, without it, act on the project linked in the working directory by `sibilla link`. The limits and the rules of what a folder may hold are in `docs/spec/sites.md`.

## Installing

Download a release on the server (`amd64` or `arm64`, as `uname -m` says `x86_64` or `aarch64`), check it, unpack it, run the script:

```sh
v=<version>; a=<arch>
base=https://github.com/marcodellemarche/sibilla/releases/download/$v
curl -fL -O $base/sibilla-$v-$a.tar.gz -O $base/SHA256SUMS -O $base/SHA256SUMS.sig
printf '%s\n' 'release@sibilla namespaces="sibilla-release" ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAINVXwLkN2k2dMy7AC8lH8DgpIFaIn+vnRuxxJgvEhLfO' > release-signers
ssh-keygen -Y verify -f release-signers -I release@sibilla -n sibilla-release -s SHA256SUMS.sig < SHA256SUMS
sha256sum -c --ignore-missing SHA256SUMS
tar -xzf sibilla-$v-$a.tar.gz
cd sibilla-$v-$a
sudo ./install.sh --domain sibilla.example.com --admin-email me@example.com \
  --smtp-host smtp.resend.com --smtp-port 587 --smtp-sender Sibilla \
  --smtp-from noreply@sibilla.example.com \
  --smtp-user resend --smtp-password-file /root/resend.key \
  --acme-email me@example.com
```

The key is the one in `deploy/release-signers` (decision 0025); `ssh-keygen` must say `Good "sibilla-release" signature for release@sibilla`, and `sha256sum` `OK` for the tarball. While the repository is private the URLs answer 404 to anyone not signed in: `gh release download <version>` on a machine that is, then copy the files to the server. A bundle built with `make dist` is copied to the server and installed from the `tar -xzf` line on.

For a test install with a mail catcher instead of a real SMTP server, pass `--with-test-mail`: Mailpit answers at `mail.<domain>` and every project's auth sends its mail there, with no credentials.

| Option | Meaning |
|---|---|
| `--domain <d>` | the domain projects live under: a project is `<ref>.<d>`, the API `api.<d>`, the console `console.<d>`, Studio `<ref>.studio.<d>`, its site `<ref>.site.<d>`, the database `db.<ref>.<d>:5432` |
| `--admin-email <e>` | the first user, and the address its password belongs to |
| `--with-test-mail` | install Mailpit at `mail.<domain>` |
| `--smtp-host <h>`, `--smtp-port <p>`, `--smtp-sender <name>` | where a project's auth sends mail, when it is not the test catcher |
| `--smtp-from <address>` | the sender address mail carries; `admin@<domain>` by default |
| `--smtp-user <u>`, `--smtp-password-file <file>` | the credentials the mail server asks for, both or neither; the file must not be readable by anybody but you, and it is read once |
| `--acme-email <e>` | get the certificates from Let's Encrypt; it writes to this address about the account |
| `--tls-cert <file>`, `--tls-key <file>` | a certificate you bring (PEM, chain included) and its key, instead of Let's Encrypt |
| `--fix-firewall` | let the pod and service networks through this host's firewall, and keep the rules across a reboot |
| `--max-app-memory <MiB>` | the most memory one project's app may ask for (`max_app_memory`, `spec/apps.md`); 2048 by default. It is kept in the install record and an upgrade keeps it |
| `--trusted-proxies <list>` | the proxies in front of the server, such as a CDN: `cloudflare` and address ranges, comma separated (see [Behind a CDN](#behind-a-cdn)) |

Every name under the domain must resolve to the server, at the API, the console, the project hosts, the Studio hosts and the site hosts. A wildcard `*.<domain>` record covers the projects, the Studio hosts and the site hosts; the API and console are two more records, or part of the same wildcard.

### Mail through Resend

Resend is the provider the install is checked against: it takes SMTP with a user and a password, and the password is an API key rather than a mailbox password.

1. Verify the domain mail comes from at `resend.com/domains`, adding the DNS records it shows. The sender address has to be on that domain: `admin@<domain>` is, `noreply@<domain>` is too once you have verified it.
2. Create an API key with the sending permission alone (`Sending access`), so a leaked key cannot read your contacts or delete the domain.
3. Write the key to a file only root reads, and install:

```sh
sudo install -m 600 /dev/null /root/resend.key
sudo sh -c 'read -r key && printf %s "$key" > /root/resend.key'   # paste the key, then Enter
sudo ./install.sh --domain sibilla.example.com --admin-email me@example.com \
  --smtp-host smtp.resend.com --smtp-port 587 --smtp-sender Sibilla \
  --smtp-from noreply@sibilla.example.com \
  --smtp-user resend --smtp-password-file /root/resend.key \
  --acme-email me@example.com
```

Port 587 and 2587 speak STARTTLS, 465 and 2465 TLS from the first byte. The install keeps whichever you pass: 587 is the one to use. Port 2465 is not in the pinned GoTrue's list of implicit-TLS ports (only 465 is), so pass it as a STARTTLS port instead, or pass 465.

The password is never in a Helm value, a log, a command line or the install record: it goes into the Secret `sibilla-smtp` in `sibilla-system` on stdin, the API reads it from there, and the engine copies it into each project's own Secret `sibilla-smtp`. The install record in `/var/lib/sibilla/install.env` keeps the host, the port, the user and the address, and nothing else.

After the install, send one message with the platform's own settings:

```sh
sudo k3s kubectl exec -n sibilla-system deploy/sibilla-api -- \
  /sibilla-api admin test-mail --to you@example.com
```

It prints every line the server answered and the queue id it gave the message, or the exact refusal: `535 5.7.8 authentication failed` for a wrong key, `550 5.1.1 ... Recipient address rejected` for an address the domain does not have. The password is in none of those lines. The same command is what a project's auth does, so a message it sends is one a project can send.

A project can send its sign-in mail from its own address (the console's Settings page, Mail, or `smtp_admin_email` in the auth config). It goes through the same server with the same key, so its domain has to be verified on the same Resend account too, or Resend refuses every one of its mails. The platform cannot check that ahead: a refused sender shows up as a mail that failed, the client that asked for it gets a 500, and the reason is in the project's auth log. Try a sender before saving it:

```sh
sudo k3s kubectl exec -n sibilla-system deploy/sibilla-api -- \
  /sibilla-api admin test-mail --to you@example.com --from notes@example.com
```

A sender Resend does not accept prints the server's refusal, as for a wrong key, and nothing is sent.

To rotate the key, write the new one to the file and run the same install command with the new file: it replaces the Secret, restarts the API, and the reconciler restarts every project's auth with the new credentials within a minute. Running it again with the same file changes nothing.

The install has no flag for a mail server whose certificate no public authority signs: every provider you reach from the internet has a publicly signed one, and the engine's own `SMTPCAPEM` is what the local environment uses for its test catcher.

### The architectures

The bundle is one architecture, and the install refuses the other one before it changes anything. Build the one the server runs:

```sh
make dist              # this machine's architecture
make dist ARCH=amd64   # or the other one
```

The images are cross-compiled by Go, so one machine builds both, with no emulation. Both are checked the same way: k3s and helm against the SHA-256 of that architecture's release binary, the images against what `docker image inspect` reports.

`deploy/versions.env` holds `K3S_SHA256_AMD64` and `K3S_SHA256_ARM64` from k3s's own `sha256sum-amd64.txt` and `sha256sum-arm64.txt`, and for helm both the tarball's checksum (`HELM_TARBALL_SHA256`, `HELM_TARBALL_SHA256_ARM64`) and the binary's (`HELM_SHA256_AMD64`, `HELM_SHA256_ARM64`), because the binary is what ships and what runs.

### Ubuntu 20.04 and cgroup v1

Ubuntu 22.04 and later mount cgroup v2 and need nothing extra. Ubuntu 20.04 boots with cgroup v1, and the kubelet of k3s 1.37 refuses such a host unless its configuration file says `failCgroupV1: false`; there is no flag for it. The install writes `/etc/rancher/k3s/kubelet-cgroup-v1.yaml` with that setting, points k3s at it, and says so in one line. Upgrading the host to 22.04 or later is better: cgroup v1 is on its way out, and the setting is a workaround, not a supported mode.

### The firewall

Oracle's images end the `INPUT` and the `FORWARD` chains with a `REJECT`, so traffic between two pods and from a pod to the host is dropped, and the cluster does not come up. The install reads `iptables -S` before it changes anything: when `INPUT` or `FORWARD` drops or rejects what the pod and service networks (`10.42.0.0/16` and `10.43.0.0/16`) would meet, it stops and prints the commands that let them through.

`--fix-firewall` runs those commands instead: five `ACCEPT` rules at the top of `INPUT` and of `FORWARD`, for what the two networks send, for the replies, and for the connections the ingress and the router hand to a pod. They go into `/etc/sibilla/firewall.sh`, which `sibilla-firewall.service` runs at every boot before k3s starts. Nothing else of the host's rules is saved, removed or reordered, and running it twice adds nothing.

A port another service holds on an interface of its own, as Tailscale does with 443 on `tailscale0`, does not stop the install, and a rule keeps that port for it: without it the ingress answers on every address of the host.

Docker's own chains are left alone: they only see traffic from the containers it made.

### Behind a CDN

When a site's host goes through a proxy such as Cloudflare (the orange cloud on its DNS record), the server sees the proxy's address, not the visitor's. Name the proxy and the platform reads the visitor's address from the `X-Forwarded-For` the proxy sends: the sign-in limit per address counts visitors, and an app gets the visitor's address first in its `X-Forwarded-For`.

```sh
sudo ./install.sh ... --trusted-proxies cloudflare
```

`cloudflare` stands for Cloudflare's published ranges, which `install.sh` pins (`cloudflare_ranges`, with the date they were fetched). Other proxies are address ranges, and the two mix: `--trusted-proxies cloudflare,203.0.113.0/24`. The list is kept in the install record and every upgrade applies it again. A running install takes it with an upgrade, `sudo sibilla-upgrade <version> --trusted-proxies cloudflare`, or with `sudo ./install.sh --upgrade --trusted-proxies cloudflare` from the bundle it already runs; `--trusted-proxies none` removes it. The API, the console and the sites server restart once to read it. A range that is not one is refused before anything changes.

Trust only a proxy that every visitor goes through: a client whose address is in a trusted range can name any visitor. Cloudflare is shared by every Cloudflare customer, so trusting it trusts what any of them sends through it. Use Cloudflare's SSL mode Full (strict) or Full: Flexible reaches the server on port 80, which only redirects to HTTPS, and loops. The databases on 5432 are not HTTP and their record cannot be proxied.

With Let's Encrypt, a proxied host gets its first certificate with no change to the record: Cloudflare forwards the challenge to port 80, where it is answered instead of redirected. Leave Cloudflare's Always Use HTTPS off: the server already redirects every other request, and Cloudflare documents no exception for `/.well-known/acme-challenge/`, so with it on the challenge goes to HTTPS and fails with 526 until the host has a certificate. If you want the redirect at Cloudflare anyway, use a redirect rule that leaves out that path. Sources and details in `docs/research/acme-behind-cdn.md`.

To refresh the ranges, fetch them and compare with the ones pinned in `scripts/install.sh`:

```sh
curl -fsS https://www.cloudflare.com/ips-v4 https://www.cloudflare.com/ips-v6
```

A change goes in `cloudflare_ranges`, with the date in `cloudflare_ranges_fetched`, and reaches a server with the next upgrade.

### Oracle Cloud

On an Ampere machine (arm64) in Oracle Cloud:

- build the arm64 bundle, `make dist` on an arm64 machine or `make dist ARCH=arm64` on an amd64 one;
- open 80 and 443 in the security list of the cloud console, and 5432 too if the databases are to be reached from outside. The instance's own firewall is what the install checks; the security list is in front of it and the install cannot see it;
- the image ends `INPUT` and `FORWARD` with a `REJECT`, so the install stops until it is run with `--fix-firewall`.

### What is known not to work

- A host on cgroup v1 runs, with `failCgroupV1: false`, but cgroup v1 is not what k3s 1.37 targets: no cgroup v2 features, and no promise that a later k3s still accepts it.
- A server that already runs a k3s this install did not make is refused. There is no uninstall beyond taking the server away.
- The install cannot open the cloud provider's own firewall. On Oracle Cloud that is the security list: without 80 and 443 open there, the platform installs and answers on the server, and nobody outside reaches it. Let's Encrypt then cannot issue either, because it fetches the challenge from the internet.

## Upgrading

A newer release moves the install forward with one command, and its projects follow by themselves:

```sh
sudo sibilla-upgrade <version>
```

Without a version it takes the latest release. It refuses a version that is not newer than the one the server runs before it downloads anything big, downloads `SHA256SUMS`, its signature and the tarball for the server's architecture into `/var/lib/sibilla/releases/<version>/`, checks the signature against `/var/lib/sibilla/release-signers` and the tarball against `SHA256SUMS`, unpacks it into `/opt/sibilla-<version>-<arch>/` and runs its `install.sh --upgrade`. A failed check deletes the download and says which check failed. Options after the version go to `install.sh --upgrade`, for example the backup ones. A server installed before `sibilla-upgrade` existed gets it with its first `install.sh --upgrade` from a release; the release also has `sibilla-upgrade` as a file of its own.

Release assets copied to the server by hand are read from a folder with the same layout, `<dir>/download/<version>/`, with the same checks: `sudo SIBILLA_RELEASE_URL=file:///root/releases sibilla-upgrade <version>` (a file base has no latest release, so the version is needed). A bundle built with `make dist` upgrades by hand: unpack it and run `sudo ./install.sh --upgrade` in its folder.

`install.sh --upgrade` takes no other option but the backup ones (see [Backups](#backups)) and `--trusted-proxies` (see [Behind a CDN](#behind-a-cdn)): the domain, the admin address, the mail settings, the certificate choice and where backups go are in `/var/lib/sibilla/install.env` and in the cluster, and the mail password and the S3 keys are in Secrets. Running it from the bundle the server already runs says the server is already at that version and changes nothing, unless it is given backup options or other trusted proxies.

What it does, in this order, and nothing before the checks:

1. Refuses a bundle of another architecture, one that does not match its own `SHA256SUMS`, and one whose k3s, operator chart or cert-manager differ from the installed ones. Moving those restarts every project's services, so it is not part of this.
2. Refuses a bundle older than the one the server was installed or last upgraded with, and an install it did not make.
3. Checks the date of the bundle, and that there is room for the images (three times `images.tar`).
4. Waits for the projects to settle: none may be coming up, going away or waiting for settings, because replacing the API under a Helm run leaves it pending. It gives up after ten minutes and changes nothing.
5. Dumps the platform database to `/var/lib/sibilla/backups/`, gzipped, in a directory only root may enter, and checks the dump is whole. The last five are kept. This is the way back if a migration ever breaks the rule that it leaves the version before it working.
6. Keeps the manifests the server runs in `/var/lib/sibilla/manifests.previous`, which is what going back applies. Each upgrade keeps its own; a run that finishes a cut one keeps the first run's.
7. Imports the new images, checks with backups that their prefix is this install's (and stops there with nothing applied when it is not), applies the HTTPS manifests and the platform's, and waits for the platform database, the API, the console, the sites server and the router.
8. Rewrites the version and the date in the install record, and waits for the projects to move to the new platform, one at a time, for as long as one more moves every ten minutes. Then it checks that every project's pods are ready.

The API's Deployment is `Recreate`, not rolled: two APIs at once are two reconcilers, and both would run Helm on the same project. The API and the console are away for the seconds that takes; the projects, their databases and their sites are not. What restarts inside a project depends on what changed, since the two images of ours a project runs are tagged by their content, not by the version:

- The API's code changed: each project's Edge Runtime rolls once, without a gap, because its sidecar runs the API image.
- The backup code, WAL-G or the backup image's base changed, or backups were turned on: each project's Postgres restarts once, and the project's REST API and Realtime are away for the minute or so that takes. The projects go one at a time, and the next one starts only when the one before serves again (its pods ready and its REST API answering), or after five minutes. The platform database restarts once too, before the projects move, and the API and the console are away for the seconds that takes; the upgrade says `the platform database restarts once` as it applies the platform, and its summary says it again.
- Neither: no project's pod restarts.

Nothing else of a project restarts unless its values changed. Open connections through the 5432 router are cut when its pod is replaced. The sites server finishes the requests it has before it stops, but a bundle built before `install.sh --upgrade` existed has no such pause, so the first upgrade from one of those can drop a site request or two while its pod is replaced (one in seventy in `make upgrade-test`).

When the new platform does not come up, the kept manifests are applied again, which puts the platform back on the bundle it ran just before, and the command fails saying what was put back, where the dump is and how to see why. The schema does not go back: a migration has to leave the previous version working, add in one release and remove in a later one.

The last lines say the two versions, how many projects moved, the ones left and the ones not serving, with what to look at. A project left or not serving is a warning, not a failure: the platform tries a project left again every five minutes.

An upgrade cut half way, by a lost connection or a reboot, is finished by running it again with the same bundle. It picks up where it stopped: the mark the first run left names its dump, and that run's dump and kept manifests are the ones it keeps pointing at.

What an upgrade does not do: move k3s, the operator chart, cert-manager, or a project's own service images. Each of those restarts every project's services, and each is its own task (decision 0022).

## Backups

Every project's Postgres is backed up continuously to an S3 bucket, encrypted with an OpenPGP public key before it leaves the server (decision 0024). The private key is never on the server: a stolen server cannot read old backups. Any S3-compatible store works.

What a project's backup holds: each WAL segment (Postgres closes one at least once a minute while the database writes), a base backup a day (a full one a week, deltas in between), and a copy of the project's keys whenever they or the backup key change (the JWT secret and signing keys, the operator's other keys, the database password, the function secrets, and `/etc/postgresql-custom` with the Vault root key). A restore reaches any second of the last 14 days. Storage files are backed up too, each content once and encrypted the same way, with a list of the whole tree at most once a minute while it changes. The platform's own database (the console's users, the sites, the domains, the functions' code, the apps) is backed up the same way as a project's, to the second, and is also dumped once a day, encrypted the same way; the dumps of the last 14 days are kept, and always the newest, with the install's settings next to them (`install.env`, which holds no secret).

Without the backup options nothing is backed up, and an install or an upgrade says so on its last line; each project's settings page in the console says `Off` under Backups. A server rebuilt from the backups asks Let's Encrypt for every certificate at once: read [the note on certificates](#rebuilding-a-server) before you rely on it.

### Setting it up

On your own computer, make the key pair once and keep the private key there (and somewhere safe besides: without it no backup can be read):

```sh
gpg --batch --passphrase '' --quick-gen-key "Sibilla backups" default default never
gpg --armor --export "Sibilla backups" > sibilla-backups-public.asc
gpg --armor --export-secret-keys "Sibilla backups" > sibilla-backups-private.asc
```

The restore takes a private key without a passphrase; keep that file encrypted at rest on your side (an encrypted disk or a password manager).

Copy the public key to the server, and write the bucket's credentials in a file only root can read, the access key id on the first line and the secret on the second:

```sh
sudo install -m 600 /dev/null /root/s3-credentials
sudo sh -c 'printf "%s\n%s\n" "<access key id>" "<secret access key>" > /root/s3-credentials'
```

Then pass the four options to the install, or to `--upgrade` on a server that is already installed:

```sh
sudo ./install.sh --upgrade \
  --backup-s3-endpoint https://s3.example.com --backup-s3-bucket <bucket> --backup-s3-region eu-west-1 \
  --backup-s3-credentials-file /root/s3-credentials --backup-public-key /root/sibilla-backups-public.asc
```

`--backup-prefix` sets where in the bucket this install's backups go, the domain by default, so two installs can share one bucket: a project's backups are under `<prefix>/projects/<ref>/`, the platform database's under `<prefix>/platform/archive/<its system identifier>/`, its dumps under `<prefix>/platform/dumps/`. The install refuses a credentials file others can read and a private key given as the public one.

One prefix is one install's. The install writes its id under the prefix (`<prefix>/platform/dumps/install-id`) and refuses a prefix that holds another install's, or another install's dumps from before ids were kept, before it writes anything there. A server rebuilt from an old one's backups takes its prefix over with `--backup-take-over` (see [Rebuilding a server](#rebuilding-a-server)); anything else gets a prefix of its own.

Turning backups on is `--upgrade` with these options because it is exactly what an upgrade already does: write the settings, re-render the platform and move every project to it one at a time. Each project restarts its Postgres once (archiving is a setting Postgres reads only at start), so REST answers 503 for the seconds that takes. The platform database restarts once as well, and the API and the console with it. A later `--upgrade` without the options keeps the backups as they are; running it again with other options (new credentials, another bucket, another key) moves the projects to those. Another key is a section of its own: [Changing the key](#changing-the-key).

### Is it working

Each project's overview in the console has a Backups card: whether backups work, when the newest WAL segment and the newest base backup reached S3, the key that base backup is encrypted with (the last 16 digits of its fingerprint, as `gpg --list-keys --keyid-format long` shows it), and the window a restore can reach. The same is `GET /platform/projects/<ref>/backups`. A push that fails for two minutes, a segment waiting five minutes in the spool, a base backup a day late, or a hole in the archive (checked with `wal-g wal-verify` every hour) turns the card red with the reason.

When S3 is away the project keeps working: Postgres hands each segment to a spool on the project's own volume, and the sidecar pushes the backlog as soon as S3 answers again. The spool takes about 16 MiB a minute while the database writes, so an outage of a day on a busy project is a few GB of disk.

### Changing the key

Change the key when the private key is lost or might be in someone else's hands, or when you simply want a new one. Make the new pair on your own computer as above, then run the upgrade with the same four backup options and the new public key:

```sh
sudo ./install.sh --upgrade \
  --backup-s3-endpoint https://s3.example.com --backup-s3-bucket <bucket> --backup-s3-region eu-west-1 \
  --backup-s3-credentials-file /root/s3-credentials --backup-public-key /root/sibilla-backups-public-new.asc
```

The install compares the fingerprint of the new key with the one the server has. When they differ, it says so, moves the projects to the new settings one at a time (Postgres does not restart for a key change), and then waits, for up to 30 minutes, for every project to take a full base backup and upload a copy of its keys with the new key, and for a dump of the platform database with it. It prints the new base backup of each project and the dump's name, or the projects that did not finish and why; those finish on their own once their backups work, and the Backups card shows when they did. From then on everything the server sends to the bucket is encrypted with the new key, and a restore to any second after the new base backup needs only the new private key. The same key again starts none of this.

The platform database's archive takes its own full base backup with the new key within a minute, without the upgrade waiting for it. The backups from before the change stay in the bucket, encrypted with the old key, until the retention removes them as it removes any old backup, after 14 days. They are unreadable without the old private key, so they are a cost in space, not a risk; a restore to a second before the new base backup needs the old private key, and refuses the new one by name. Before you rely on the new private key, test it: restore a project with it (below) to `latest` and look at its rows, then delete the restored project.

The first upgrade to a version that records keys takes one full base backup in every project even with the same key, since the base backups made before carry no key.

### Restoring a project

A restore makes a new project from a project's backups, at a second you choose or at the newest one, with the same keys: an app keeps working with only its URL changed. It runs on the server, with the private key handed in on stdin (it stays in the cluster only while the restore runs):

```sh
sudo k3s kubectl exec -i -n sibilla-system deploy/sibilla-api -- \
  /sibilla-api admin restore --project <ref> --to 2026-11-27T10:00:05Z --key - < sibilla-backups-private.asc
```

`--to latest` restores as far as the archive goes. It works on a fresh install pointed at the same bucket: pass `--org <slug>` (the source is not a project there) and `--prefix <the old install's prefix>` if the domain changed. It refuses, before creating anything, when no base backup is old enough, when the archive ends before the target, or when `wal-g wal-verify` finds a segment missing between the base backup and the target, and it names what is missing. Each fetch has a deadline (`--fetch-timeout`, 30 minutes for the base backup; `--wal-timeout`, 5 minutes for each segment), so a corrupted object fails the restore instead of retrying forever. A restore that fails removes what it made.

It prints the base backup it started from, the last commit it replayed, where its Storage files came from, and the new project's ref and URL. The new project has the old one's database, keys, Vault, function secrets and Storage files; its site and its functions are deployed again with `sibilla deploy` and `supabase functions deploy`.

A project whose backend is gone from the server and whose row is still there, as after a rebuild (below) or a removed backend, can get it back in its own ref instead, so nothing changes for its clients:

```sh
sudo k3s kubectl exec -i -n sibilla-system deploy/sibilla-api -- \
  /sibilla-api admin restore --into <ref> --to latest --key - < sibilla-backups-private.asc
```

The project keeps its URL, its keys, its site, its domains, its functions, its app, its sign-in addresses and its mail. It refuses a project whose backend is running, and says so before it creates anything when the archive has nothing to restore. The restored backend backs up to an archive of its own (`<ref>-2`, then `-3`), so the one it came from stays as it was.

### A removed backend's archive

Removing a project's backend (the project keeps its site) takes a final copy first: the last WAL segment is closed and pushed, and a restore to `latest` is planned on the archive, the same check `admin restore` makes, before the namespace goes. Before the switch the backend is fenced: its API host answers 503 with `project <ref> has no backend`, direct database connections are cut, pg_cron stops, and open connections are ended, so nothing the app writes after the copy closes is lost. The cluster must enforce NetworkPolicy, as k3s does by default; on one that does not, the fence fails and the removal waits. A copy that cannot be taken (S3 away, a hole in the archive) lifts the fence, leaves the backend running and is tried again every five minutes; the project stays `removing backend` until it works, and an `--upgrade` waits for it. The audit log has the copy as `project.backend_closed`, with the archive's path and its last segment.

Each backend of a project has its own archive: the first one at `<prefix>/projects/<ref>`, a backend added after a removal at `<prefix>/projects/<ref>-2`, then `-3`, and so on. The archive of a removed backend stays in the bucket for good, since the retention ran in the sidecar that went with it; delete it with an S3 client when you no longer need it. To bring it back, restore it into a new project as above: `--project <ref>` takes the project's newest backend, the removed one when the project has none now, and `--generation <n>` an older one.

### Restoring the platform database

There are two ways. From its archive, to any second of the last 14 days, on the server, with the `install.sh` of the version the server runs (`/opt/sibilla-<version>-<arch>/` after `sibilla-upgrade`):

```sh
sudo ./install.sh --restore-platform latest < sibilla-backups-private.asc
sudo ./install.sh --restore-platform 2026-11-27T10:00:05Z < sibilla-backups-private.asc
```

It plans first, as a project's restore does, and refuses with nothing changed when no base backup is old enough, when the archive ends before the target or when a segment is missing. When the bucket holds more than one archive of the platform database (one per database, after a rebuild), it names them and asks for one with `--restore-from <system identifier>`. Then it stops the API and the database, recovers on the side, and puts the result in place only once the recovery finished; a restore that fails leaves the database as it was. The database it replaced stays on the volume, in `data.before-restore`, until the next restore. The private key is in the cluster only while the restore runs. The API and the console are away for as long as it takes; the projects and their sites keep answering.

From a dump, a portable `pg_dump --format=custom` file encrypted with the public key, which any Postgres reads. On your computer, download the one you want with any S3 client and decrypt it with the private key:

```sh
aws s3 ls s3://<bucket>/<prefix>/platform/dumps/ --endpoint-url https://s3.example.com
aws s3 cp s3://<bucket>/<prefix>/platform/dumps/platform-<time>.dump platform.dump.gpg --endpoint-url https://s3.example.com
gpg --import sibilla-backups-private.asc
gpg --output platform.dump --decrypt platform.dump.gpg
```

Copy `platform.dump` to the server and load it into the platform's database, with the API stopped so nothing writes meanwhile:

```sh
sudo k3s kubectl scale -n sibilla-system deployment/sibilla-api --replicas=0
sudo k3s kubectl cp platform.dump sibilla-system/sibilla-db-0:/tmp/platform.dump
sudo k3s kubectl exec -n sibilla-system sibilla-db-0 -- pg_restore --clean --if-exists --no-owner -U sibilla -d sibilla /tmp/platform.dump
sudo k3s kubectl scale -n sibilla-system deployment/sibilla-api --replicas=1
```

A dump runs every day at 03:30, in the time zone of the server's Kubernetes; `sudo k3s kubectl create job -n sibilla-system dump-now --from=cronjob/sibilla-platform-dump` takes one now. Each dump also writes the install record, `/var/lib/sibilla/install.env`, to `<prefix>/platform/dumps/install.env`, in clear: the domain, the admin address, the mail server and user, the certificate choice and where the backups go, never a password or a key.

### Rebuilding a server

When the server is gone, a new one gets everything back from the bucket and the private key: every project on its own ref with its own keys, its database to the last WAL segment that reached the bucket (a minute or so before the server went), its Storage files to their last list, and the platform database to its own last segment, a minute or so before the server went too: the sites and their deploys, the domains, the functions' code, the apps, the sign-in addresses, the mail, and the console's users and organizations.

Make sure the old server is off for good first: two servers would both write to the bucket.

1. **The settings.** On your computer, read the old install's settings from the bucket. They are what the new install takes:

   ```sh
   aws s3 cp s3://<bucket>/<prefix>/platform/dumps/install.env - --endpoint-url https://s3.example.com
   ```

2. **The install.** On a new server with the DNS records pointing at it, install with the same `DOMAIN`, `ADMIN_EMAIL`, mail options and certificate choice, and the same four backup options with `--backup-prefix <BACKUP_PREFIX> --backup-take-over`. Without `--backup-take-over` the install refuses the prefix, since it holds the old server's backups. The new install's own database gets an archive of its own next to the old one's.

3. **The platform database.** Restore it from the old server's archive, to its newest second, from the folder where you unpacked the bundle:

   ```sh
   sudo ./install.sh --restore-platform latest < sibilla-backups-private.asc
   ```

   The bucket now holds two archives of the platform database, the old server's and the new install's, so the first run refuses and names both, marking the new one as `the database running now`; run it again with `--restore-from <the other one>`. A dump works too, as in [Restoring the platform database](#restoring-the-platform-database), but it loses what changed since 03:30. Sign in to the console with the old install's password from now on. The new install's first archive, `<prefix>/platform/archive/<its identifier>/`, is no longer written to: delete it with an S3 client. As it starts, the API finds every project whose backend is not on this server and marks it `waiting for restore`: its site and its domains answer already, its API host answers 503 with `the backend of project <ref> is waiting to be restored`, and nothing else touches it. An upgrade does not wait for it either.

4. **The projects.** List them, then restore each into its own ref, one at a time. Each one waits until its project is healthy:

   ```sh
   sudo k3s kubectl exec -n sibilla-system sibilla-db-0 -- \
     psql -U sibilla -d sibilla -tAc "select ref from projects where status = 'awaiting_restore' order by ref"
   sudo k3s kubectl exec -i -n sibilla-system deploy/sibilla-api -- \
     /sibilla-api admin restore --into <ref> --to latest --key - < sibilla-backups-private.asc
   ```

How long it takes was not measured yet; `make rebuild-test` prints each step's time. What decides it: the install takes as long as a first install; the platform database's restore fetches its newest base backup and replays up to a day of its WAL, seconds to minutes for a database of a few projects, since the sites' files are its largest part; a project's restore fetches its newest base backup, replays the WAL since it (up to a day of writes, since a base backup is taken daily), writes its Storage files, and then comes up as a new project does, a few minutes.

**Certificates.** With Let's Encrypt, a rebuild asks for every certificate at once: one for the platform, then the site's of every project when the platform database is back, then each project's own as it is restored, and one per custom domain. That is two per project against the limit of 50 a week for one registered domain (see [Certificates](#certificates)), so an install with more than 24 projects reaches it during the rebuild. Bring a wildcard certificate (`--tls-cert`, `--tls-key`) to the new install instead, which needs nothing issued per project, or restore at most 24 projects a week. Custom domains count against their own registered domain.

## Certificates

Pass exactly one of the two.

**Let's Encrypt** (`--acme-email`). The install adds cert-manager and an issuer for the Let's Encrypt production directory with the HTTP-01 challenge. One certificate covers `api.<domain>` and `console.<domain>` (and `mail.<domain>` on a test install); every project gets two when it is created, one for `<ref>.<domain>` and `<ref>.studio.<domain>` and one for its site, `<ref>.site.<domain>`, and loses them when it is deleted. cert-manager renews them. What it needs:

- the DNS records above, public, pointing at the server;
- ports 80 and 443 reachable from the internet: Let's Encrypt fetches the challenge on 80, follows the redirect to 443 and reads it there;
- at most 50 new certificates a week for one registered domain (Let's Encrypt's limit): two per project plus one for the platform. Create more than 24 projects in a week and bring a wildcard instead. The upgrade that gave every site its own certificate asks for two per existing project too, the site's and the project's without the site's name, so an install with more than 24 projects reaches the limit that week; a project whose site has no certificate yet is not moved, and its site keeps the one it had.

A project answers with a valid certificate a few seconds to a minute after it is created; until then the server presents its fallback certificate. When the platform certificate is not issued within five minutes the install still finishes, with a warning; `k3s kubectl describe certificate -n sibilla-system sibilla-platform` says why (usually DNS or a closed port 80).

**A site's custom domain** (`sibilla domains add app.example.com`, or the console's Site page) gets a certificate of its own from Let's Encrypt in the same way. What it needs, on top of the above:

- a DNS record for the host, set by whoever controls its domain: a `CNAME` from `app.example.com` to the project's `<ref>.site.<domain>`, or, for a zone's apex such as `example.com` itself, an `A` record (and an `AAAA` if the server has IPv6) to the server's public address. The platform does not check DNS itself: the certificate's state does, and `sibilla domains` shows `waiting` with Let's Encrypt's reason (`no such host` while the record is missing) until it is `ready`;
- the same 50 certificates a week, counted against the custom domain's own registered domain (`example.com` for `app.example.com`), not the platform's. A removed domain leaves its certificate's Secret behind (decision 0023), so adding it again should not cost a new certificate; that was not tried against Let's Encrypt.

`k3s kubectl get certificate -n sibilla-system` lists them, named `sibilla-domain-<digest>`, next to the sites' own, named `sibilla-site-<ref>`. A deleted project leaves its site's Secret behind in the same way. An install with its own certificate cannot issue one for a host it does not know, so it refuses a custom domain and says why.

**Your own certificate** (`--tls-cert`, `--tls-key`). A certificate wildcard covers one label, so it must carry three names, `*.<domain>`, `*.studio.<domain>` and `*.site.<domain>`: the install checks every name it needs and that the key belongs to the certificate, and refuses otherwise. It becomes the server's default certificate, so every project is covered with nothing issued per project. A wildcard from Let's Encrypt needs the DNS-01 challenge and your DNS provider's credentials: get it with your own tooling (certbot with your provider's plugin, for instance) and bring it. To renew, run the install again with the same arguments and the new files: it replaces the certificate and changes nothing else.

The script:

1. Checks the bundle against `SHA256SUMS`, that it is the architecture of this machine, and k3s and helm against the pins of that architecture.
2. Refuses a machine whose k3s it did not make, and one whose port 80, 443 or 5432 is already taken. With `--tls-cert`, refuses a certificate that does not cover the names or does not match the key.
3. Checks the host's firewall, and writes the kubelet's resolv.conf, without the host's search domains.
4. Installs k3s `v1.37.2+k3s1` as a systemd unit and waits for the node. On a cgroup v1 host it also tells the kubelet to accept it.
5. Imports `images.tar` into k3s's containerd.
6. Writes the mail credentials into the Secret `sibilla-smtp`, with a generation the reconciler uses to bring every project to them.
7. Installs the operator chart, then HTTPS (the redirect on port 80, the read timeout an upload needs, the certificate, and cert-manager with its issuer for Let's Encrypt), then the platform, after checking with backups that their prefix is this install's, and waits until the database, the API, the console, the sites server and the router are ready.
8. Runs `admin bootstrap` for `--admin-email` and writes its password to `/var/lib/sibilla/admin-password` (mode 600).
9. Prints the console URL, the API URL, where the password is, and the `test-mail` command, and a warning line when backups are off.

Run it a second time with the same arguments and it says the install is already there and changes nothing. From a newer bundle it says the command to upgrade instead. Run it with different arguments on a machine that already has Sibilla and it refuses, because changing the domain under a live install would break every project's URLs.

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
| What the install recorded | `/var/lib/sibilla/install.env`, with the version and the date of the bundle |
| What the last upgrade dumped | `/var/lib/sibilla/backups/`, root only, the last five |
| The manifests the last upgrade replaced | `/var/lib/sibilla/manifests.previous` |
| One test message, through the platform's own mail settings | `k3s kubectl exec -n sibilla-system deploy/sibilla-api -- /sibilla-api admin test-mail --to <address>`, with `--from <address>` to try a project's own sender |

The console signs in with the first user's address and that password. An access token for the CLI comes from the console's access-token page, or from `sibilla-api admin bootstrap` in the API pod.

## The resolv.conf the kubelet uses

k3s on a real host reads the host's `/etc/resolv.conf`, search domains included, and hands it to every pod. With `ndots:5`, a lookup of an in-cluster name from Go also tries `<name>.<host search domain>` against the host's resolvers first, so every query waits on DNS that knows nothing about the cluster. On a machine with a home router's and a VPN's search domains that was 68 ms per query here, and seconds on a slower resolver.

The install writes `/etc/sibilla/resolv.conf` with the host's nameservers and no search domains, and sets `resolv-conf` in `/etc/rancher/k3s/config.yaml` to that file. The pods then get only the cluster's own search domains.

## Uninstalling

There is no uninstall beyond taking the server away: stop `k3s.service`, remove `/var/lib/rancher/k3s`, `/var/lib/sibilla`, `/etc/sibilla` and `/etc/rancher/k3s`. A server that runs something else must not be installed on: the script refuses a k3s it did not make, but it cannot know about anything else.

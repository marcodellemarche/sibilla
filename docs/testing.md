# Testing

How to verify anything. This file grows with the harness; today it describes `make check` and the local environment.

## Local environment

`scripts/env.sh`, driven through Make targets, brings up everything a project needs on a development machine: a k3d cluster `sibilla-dev`, the pinned community operator, the Mailpit mail catcher, one namespace per project and one host name per project. `deploy/versions.env` holds every pinned version; scripts read it and nothing else.

Prerequisites: Docker, kubectl, helm, curl, awk, jq, openssl; `*.sibilla.localhost` resolving to the loopback address, which systemd-resolved does on this machine and the GitHub Actions runner does too; host ports 18443 (the ingress on HTTPS), 18000 (its redirect from HTTP), 12345 (the image registry) and 5432 (the database router) free. The GitHub runner ships a Postgres on 5432, so CI stops it before `make e2e`; `env-up` refuses to create the cluster when something already holds the port, instead of letting that Postgres take the traffic. k3d is downloaded into `.cache/`, verified by checksum, nothing is installed system-wide. Port 443 is taken on the host, which is why the ingress answers on 18443.

Every host is HTTPS (decision 0018). `env-up` makes a local CA once in `.cache/local-env/ca.crt` (kept across `env-down`, so a client that trusts it keeps trusting it), installs the pinned cert-manager with a `ClusterIssuer` of kind `CA` named `sibilla-local-ca`, and issues the platform certificate (API, console, Mailpit) as Traefik's default. Each project's Ingress asks the same issuer for a certificate covering `<ref>.sibilla.localhost` and `<ref>.studio.sibilla.localhost`: the Let's Encrypt path with another issuer. Port 18000 answers only with a redirect. curl needs `--cacert .cache/local-env/ca.crt`, Node and the CLI `NODE_EXTRA_CA_CERTS=.cache/local-env/ca.crt`.

| Target | What it does |
|---|---|
| `make env-up` | Creates the cluster and its components. Idempotent: when everything is healthy it says so and exits 0 without recreating. |
| `make env-status` | One line per component, non-zero when anything is unhealthy. |
| `make env-project-create NAME=<name>` | Creates the project through `POST /v1/projects` with a platform token (bootstrapping one with the fixed development address `sibilla-env@sibilla.localhost` when the cached token is missing or refused), waits until `ACTIVE_HEALTHY`, prints its ref, URL, publishable key and a keys file under `.cache/local-env/`. |
| `make env-project-delete NAME=<ref>` | Deletes the project through the API and waits for `GET /v1/projects/{ref}` to answer 404. |
| `make env-smoke` | Creates a project named `smoke` through the API, does a full magic-link login through Mailpit against it, deletes it through the API. One `PASS`/`FAIL` line per step. |
| `SIBILLA_E2E_SMTP_AUTH=1 make env-up` | The same environment with Mailpit requiring STARTTLS and a password, the way a real provider does: the certificate comes from an authority of its own, the password from the Secret `mailpit-tls`, and the platform's `sibilla-smtp` carries that authority as `ca.crt`. The default environment asks for no credentials, so `env-down` and `env-up` between the two. |
| `make env-api` | Rebuilds only the `sibilla-api` image and redeploys it, for development on a running environment. |
| `make env-console` | Rebuilds only the `sibilla-console` image and redeploys it. |
| `make env-bootstrap EMAIL=<e>` | Runs the admin bootstrap in the API pod and writes the token to `.cache/local-env/platform-token` (mode 600), the console password to `platform-password` and the address it belongs to to `platform-email`. `ORG_SLUG` and `ORG_NAME` default to `personal`/`Personal`, `EMAIL` to `admin@sibilla.localhost`. The password is generated once and kept, or set with `PASSWORD=`, and it reaches the pod on stdin so it is never in a command line. |
| `make platform-smoke` | Bootstraps, does one authenticated and one refused request, checks the RBAC, creates a project through `POST /v1/projects` and waits for `ACTIVE_HEALTHY`, reads its keys, probes the project's auth, checks another organization gets 404 and cannot mint a login role, deletes it and waits for the namespace to go, checks the audit log, restarts the API and database pods, checks the same token still works. One `PASS`/`FAIL` line per step. |
| `make mcp NAME=<ref> FEATURES=<groups>` | Starts the pinned MCP server (the `@supabase/mcp-server-supabase` npm package, `MCP_SERVER_VERSION` in `deploy/versions.env`, installed by the e2e suite's dependencies) in stdio mode against the local environment with the platform token, scoped to one project: the first healthy one, or `NAME=<ref>`. The groups default to `account,database,development,functions`. Point an MCP client at stdio and it talks to the platform; `Ctrl-C` stops it. |
| `make cli` | Builds the `sibilla` CLI of this host into `.cache/bin/sibilla`, with the version written at link time. `make dist` builds the four platforms into the bundle instead. |
| `make env-down` | Deletes the cluster and everything it created, restores the host, removes the cache entries of the environment. |

The host change: the environment raises `fs.inotify.max_user_instances` to 512 through a throwaway privileged container of the k3s image, before it creates the cluster, when it is lower (Envoy aborts at the Linux default 128, k3s itself fails to start with "too many open files" when another cluster on the host holds the instances, and the limit is per user on the whole host, not namespaced). It prints `HOST CHANGE`, saves the original value under `.cache/local-env/inotify-original`, and `make env-down` restores it. After `env-down` the value is what it was before, and no container, volume or network named `sibilla-dev` is left.

Projects answer at `https://<ref>.sibilla.localhost:18443`: the platform generates the ref (20 lowercase letters) at `POST /v1/projects`, and every later step addresses the project through it. A client on the host uses the publishable key as `apikey`. Mailpit's UI and query API are at `https://mail.sibilla.localhost:18443` (`/api/v1/messages`), and every project's auth sends its mail there with `GOTRUE_MAILER_AUTOCONFIRM=false`, so sign-ups and magic links really produce an email whose links point back at the project URL. The keys file `.cache/local-env/project-<ref>.env` holds `PROJECT_REF`, `PROJECT_URL`, `PUBLISHABLE_KEY` and `SECRET_KEY` for tests, all from `GET /v1/projects/{ref}/api-keys?reveal=true`. No database password is in it: a test that needs one mints a login role through `POST /v1/projects/{ref}/cli/login-role`, which is what the CLI does too.

A project's database is reachable from the host at `db.<ref>.sibilla.localhost:5432`, the platform's router. TLS is on in every project's Postgres, with a self-signed certificate the engine generated for that name, and the router picks the project from the server name in the handshake. A plaintext connection gets `this port needs TLS and the server name of a known project`.

Each project's Studio answers at `https://<ref>.studio.sibilla.localhost:18443`: a wildcard Ingress for `*.studio.sibilla.localhost` sends those hosts to the API, which routes them by the `Host` header. The tenant hosts `<ref>.sibilla.localhost` do not match it.

Each project's site answers at `https://<ref>.site.sibilla.localhost:18443`: a wildcard Ingress for `*.site.sibilla.localhost` sends those hosts to `sibilla-sites`, the `sibilla-api` image with the `serve-sites` argument. It reads the platform database with a read-only session, has no Kubernetes account, and `GET /healthz` on any other host says whether the sites tables can be read, so its line in `make env-status` is green only after the API has migrated. `make env-api` rebuilds the image and rolls both Deployments. The routes, the limits and the lookup are in `spec/sites.md`; a site is deployed with one gzipped tar:

```bash
tar -czf site.tar.gz -C dist .
curl --cacert .cache/local-env/ca.crt -X POST -H 'Content-Type: application/gzip' \
  -H "Authorization: Bearer $(cat .cache/local-env/platform-token)" \
  --data-binary @site.tar.gz \
  "https://api.sibilla.localhost:18443/platform/projects/<ref>/site/deploys"
```

Traefik reads a whole request, body included, within its entrypoint's read timeout, 60 seconds by default; `deploy/https.yaml` sets `websecure`'s to ten minutes so a slow upload is not cut. The site tests are `go test ./cmd/sibilla-api -run 'TestSite|TestHostRef'`: they run the routes against a real store and a fake engine, and the serving against a fake site store, covering every refusal, the lookup table, the headers, a range, a 304, the redirect that cannot leave the host and the host parsing. The path rules are `go test ./internal/siterules`, shared by the API and the CLI. The store's own are `go test ./internal/store -run 'TestDeploySite|TestRollbackSite|TestSite'`.

`sibilla deploy` and `sibilla rollback` are tested twice. `go test ./cmd/sibilla -run 'TestDeploy|TestRollback|TestLinked|TestArchive|TestARedirect'` runs them against a fake platform that keeps the deploys a real one would: the archive the CLI builds is read back and every path of it is checked against `internal/siterules`; the same folder twice is the same bytes; every local refusal sends no request with a body; a FIFO does not hang; an upload longer than the ordinary client timeout passes and a stalled one fails; a redirect is not followed; `--json` holds exactly one document; no temporary file is left after a success, a refusal or a failed upload; and the linked-project search is covered directory by directory. `e2e/test/sibilla-deploy.test.ts` runs the milestone's exit on the environment: a linked directory and an unlinked one with `--project`, the fixture app of `e2e/site-app/` built with the project's URL and key, its files fetched from the site and run in `node:vm` with the smallest stand-in for a browser, a magic link asked for by the app and followed to the address it lands on, the app saying who is signed in and reading back its own row, a rollback and the sign-in of the deploy it brings back, and the refusals with the live site unchanged. Run that file alone against a kept project with `SIBILLA_E2E_KEEP=1`.

The environment exists for `make e2e` (below) and local development; the ingress is a convenience until the front proxy exists. `env-up` takes about 10 minutes with the images already in the host's Docker, and about a minute more otherwise, most of it image import.

### Mail through credentials

`SIBILLA_E2E_SMTP_AUTH=1 make e2e` runs the whole suite against the environment above, so every magic link in it goes out over STARTTLS and an `AUTH` the catcher checks. `e2e/test/smtp-credentials.test.ts` is the file that names it: it reads the project's own `sibilla-smtp` Secret and checks the user is the one the catcher wants, signs a user in through a magic link (which only works if the credentials reached the project's auth), and runs `sibilla-api admin test-mail` in the API pod, checking its output carries no password. Without the variable it skips with a reason and the default run is what it was.

The Go side is `go test ./internal/mail`, which runs a fake server that offers STARTTLS and refuses `MAIL` before `AUTH`: the message goes through it, the order is EHLO, STARTTLS, EHLO, AUTH, `MAIL FROM`, a wrong password gives the server's own `535` and no password in the error, a refused recipient gives its `550`, a server that offers no STARTTLS still takes a message with no credentials, port 465 speaks TLS from the first byte and no other port does. `go test ./internal/engine -run 'TestValues|TestEnsureSMTP|TestNoPod'` is the values with and without credentials, the odd characters in a user, a password and a sender address, the Secret written, replaced and dropped, and the functions' pod never naming it. `go test ./cmd/sibilla-api -run 'TestReconcilerBrings|TestAProjectWhose|TestBothSettings|TestReadSMTP|TestTestMail'` is a project created before the credentials picking them up, a failed upgrade retried, both settings in one upgrade, the credentials read from the mounted Secret, and `test-mail` against a fake server. `go test ./internal/store -run 'TestSMTP|TestOnlyAHealthy|TestAProjectBehind'` is the generation, the revisions and the pending list. `scripts/install-test.sh` is the install's own rules: the flags, the password file's mode, the record with no password in it, and the same arguments changing nothing.

## A real browser

`e2e/test/studio-frame.test.ts` is the only test that drives a real browser: Playwright's Chromium, pinned in `e2e/package.json`, installed into `.cache/ms-playwright` by the suite's own run (`e2e/src/browser.ts`) the first time, so nothing is downloaded twice and nothing lands in a home directory a CI run does not keep. It needs the network once, like `npm ci`. Chromium on a Nix host dies at launch with `LD_LIBRARY_PATH` set to another libc, so a run that fails with a symbol lookup error wants `env -u LD_LIBRARY_PATH`.

It frames Studio from a page of the console's origin through a ticket: the table editor lists a table the test made through Studio's own SQL route, no visible element is Studio's header, icon rail or promotion card, the menu inside a section is still there, the frame loads the proxy's stylesheet with a hash in its name, and the primary button's computed color is `#7fb2e5`. It opens each of the seven pages in the frame and checks the frame's final path and a word only that page's content holds (not one of its menu, which would pass everywhere), opens the same address in a tab and finds the header and the rail, and frames Studio from a tenant host of the project, where the browser refuses the frame and says so.

Removing the stylesheet's `display: none` rules makes the first of those fail, which is how the check for what is hidden is proven to be able to fail.

## The console

The console runs in the cluster next to the API, at `https://console.sibilla.localhost:18443`, and is built and deployed by `env-up` like the rest; `make env-console` rebuilds only it. It has its own line in `make env-status`. `docs/spec/console.md` has the pages and the `/platform/` routes.

The Studio proxy's tests are `go test ./cmd/sibilla-api -run TestStudio`: they run the ticket route and the Studio host against a fake upstream and a real store, and cover the wrong ref, a reused ticket, an expired ticket, a revoked console token, a missing cookie, a forged cookie, another organization's user and the credential never reaching the browser.

`studio-frame_test.go` is Studio in a frame and the page a ticket asks for: each refused path one by one and the longest one accepted, a path in the query of the ticket route or of the enter changing nothing, `frame-ancestors` with a policy, without one and with two, `X-Frame-Options` gone from the API's own refusals on the host, the tags right after a `<head>` with attributes, a `<header>` that is not a `<head>`, two chunks that split the `<head` tag, a page with no head and one whose head is past 64 KiB, a compressed upstream coming back plain, a 304 and a redirect left alone, a `document` request untouched byte for byte, a stream passed through, the two files' names, types and cache headers, and that the stylesheet's colors are the dark values of `docs/design/tokens.css`. The browser half is `e2e/test/studio-frame.test.ts`, below.

The console's own tests are `go test ./cmd/sibilla-console`: they run the pages against a fake platform API with a cookie jar, so they cover the sessions, the forgery check, every page's happy path, an API failure shown instead of swallowed, and that no password, token or session id reaches the console's log. `site_test.go` is the Site page and what it brought: the list with a live deploy, with none live, with a live one outside the list and empty, both button labels, 100 rows, a null `created_by`, a project that is not healthy, an unknown ref, a name with markup escaped; the rollback done, refused with 400, 404 and 409, a 5xx, no answer, a 2xx about another deploy, a 307 (which is never followed, so the rollback is not sent twice), a 401, without the forgery token and with a number that is not one; a notice shown once and only to its session and to one page under `go test -race`, nothing from the query string on any page, and the error page's message once; the static files with and without `If-None-Match`; and a console URL of each refused kind, an underscore or a doubled dot in the domain and an IP address included. `make check`'s `design tokens` step holds `console.css` to the tokens, refuses a `<style>` or a `style` attribute in a template, and fails when a status word `system.md` lists has no `.status-<word> i` rule.

Signing in needs a password. `make env-bootstrap` sets one and keeps it in `.cache/local-env/platform-password` (mode 600), with the address it belongs to in `platform-email`. A person can sign in with those two; the e2e suite does.

## The platform in the local environment

The platform itself runs in the cluster: its Postgres (`sibilla-db`, a StatefulSet with a volume) and the `sibilla-api` image built from `deploy/api/Dockerfile`, both in `sibilla-system`, deployed by `deploy/dev/platform.yaml`. The image builds statically on the pinned Go image and runs as non-root in a distroless static image pinned by digest; every pin lives in `deploy/versions.env`.

A k3d registry (`sibilla-dev-registry`, host port 12345) receives the built image, so `env-api` is a build, a push and a rollout restart, seconds when the caches are warm. The database password is generated at `env-up` into the `sibilla-db` Secret and never written to the repository or printed; `env-bootstrap` writes the bootstrap token to `.cache/local-env/platform-token` with mode 600.

The API is reachable at `https://api.sibilla.localhost:18443`: `GET /healthz` answers `ok` when the store answers a ping, and `GET /v1/organizations` with `Authorization: Bearer <token>` answers the token's organizations as `[{"id": <slug>, "name": <name>}]`; every refusal, missing, malformed, unknown, revoked or expired, is 401 with a JSON `message` body. Requests are logged one line each (method, path, status, duration) and the token never appears in a log.

`make env-bootstrap EMAIL=<e>` runs `sibilla-api admin bootstrap` in the API pod: it creates the user and the organization if they do not exist (as `store.SystemActor`), sets the user's password from stdin, issues a new token as that user and prints only the token on stdout, which the script captures. Running it twice issues a second token, keeps the first working and sets the password again to the same one.

`POST /platform/sign-in` with that address and password answers a console token valid 12 hours; an unknown email and a wrong password get the same 401 with one message, and a wrong one is the same shape as an unknown one. `POST /platform/sign-out` revokes the calling token, and `GET`, `POST` and `DELETE /platform/access-tokens` list, create and revoke the caller's own tokens, with the plaintext only in the create answer. Another user's token is 404. The sign-ins, the refusals and the token changes are in the audit log without a secret.

### Projects through the API

A project created with `POST /v1/projects` becomes `ACTIVE_HEALTHY` on its own: a reconciler inside the API process reads the projects in `creating` and `deleting` from the platform database every five seconds and calls the engine. The routes, the status mapping and what the reconciler does are in `spec/projects.md`.

`make platform-smoke` proves the lifecycle end to end: it creates a project, restarts the API pod while the project is installing (the new pod resumes from the store), waits for `ACTIVE_HEALTHY` through `GET /v1/projects/{ref}`, reads `api-keys?reveal=true`, checks `GET https://<ref>.sibilla.localhost:18443/auth/v1/health` with the publishable key is 200, checks a user of another organization gets 404, `DELETE`s the project, waits for `GET` to be 404 and the namespace to be gone, and reads the audit log. A project a failed run leaves behind is deleted through the API on exit.

The engine's permissions are two ClusterRoles plus an admission policy (decision 0012). `sibilla-engine` is bound to the API's ServiceAccount and is the cluster-wide part: namespaces, creating RoleBindings, and `bind` limited by `resourceNames` to the other role. That other role, `sibilla-project`, holds everything the Helm SDK and the readiness rules need inside one project namespace (secrets, pods, jobs, ingresses, the operator's custom resources) and is never bound by the manifest: the engine creates a RoleBinding in each project namespace, labeled `sibilla.dev/project=true` at creation, when it creates that namespace. A ValidatingAdmissionPolicy denies the account's RoleBinding and namespace-deletion requests outside such labeled namespaces, so it cannot grant itself more anywhere else. `make platform-smoke` proves the split with `kubectl auth can-i`: no secret access in `sibilla-system`, `kube-system` or `supabase-operator`, the self-binding and a foreign namespace deletion are denied, and the account itself creates a labeled namespace with its RoleBinding and reads secrets only there.

## Today

`make check` is the one fast command that says whether the code is fine. It runs every step, even when an earlier one fails, prints a header and the tool's own output for each, then one `PASS` or `FAIL` line per step, and exits non-zero if any step failed.

| Step | What it runs | Covers |
|---|---|---|
| `gofmt` | `gofmt -l` on the Go files of the root module | formatting |
| `go vet` | `go vet ./...` | suspicious constructs, including code that does not compile |
| `staticcheck` | `staticcheck ./...`, pinned | static analysis `go vet` does not do |
| `shellcheck` | every tracked `*.sh` outside `spikes/`, pinned | shell scripts |
| `install preflight` | `scripts/install-test.sh` | the install's architecture refusal, its pins, the cgroup decision and the firewall reading, all without root |
| `go test` | `go test ./...` | unit tests |
| `e2e typecheck` | `tsc --noEmit` over `e2e/` | the types of the end-to-end suite |
| `design tokens` | `node docs/design/check.mjs` | the design system's contrast rules, its hue distance from Supabase's green, and that `tokens.css`, `system.md` and `preview.html` agree |

`spikes/` and `.worktrees/` are not checked: the spikes are throwaway and have their own modules.

The `e2e typecheck` step installs the suite's dependencies from `e2e/package-lock.json` into `e2e/node_modules` when they are missing, so the first `make check` on a fresh clone needs the npm registry and every run after that does not. The versions are exact and live only in `e2e/package.json`: `@supabase/supabase-js` 2.119.0, the `supabase` CLI 3.2.0, the MCP server `@supabase/mcp-server-supabase` (`MCP_SERVER_VERSION` in `deploy/versions.env`, and a test in `deploy` keeps the two pins equal) and the official MCP client `@modelcontextprotocol/sdk`, plus `typescript` 5.9.3 and `@types/node` 24.19.2. `node_modules` is gitignored.

The pinned versions are `SHELLCHECK_VERSION`, `SHELLCHECK_SHA256` and `STATICCHECK_VERSION` at the top of the `Makefile`, and nowhere else. They live in `.cache/`, which is gitignored: the first `make check` fetches staticcheck through the Go module proxy and the shellcheck release from GitHub, verifies its SHA-256, and every run after that reuses the cache without network access.

## The charts

Two charts ship in the repository, both embedded and both loaded from an archive so no chart repository has to be reachable:

- `deploy/charts/supabase-project.tgz`, the upstream `supabase-project` chart the engine installs a project from (`deploy/charts.go`, `loader.LoadArchive`).
- `deploy/charts/supabase-operator.tgz`, the operator chart. `scripts/env.sh` installs it with the Helm CLI, and the bundle carries it so a server install needs no chart repository either.

Three things have to agree for each chart: the archive, its pinned checksum and `CHART_VERSION` in `deploy/versions.env`. `deploy/charts_test.go` fails when an archive's checksum is not the pinned one or when its `Chart.yaml` name and version are not the chart's and `CHART_VERSION`, and the engine refuses to install a project chart whose checksum differs from the pin.

To bump the charts:

1. Set `CHART_VERSION` in `deploy/versions.env` to the new version.
2. Run `scripts/fetch-project-chart.sh`. It downloads both pinned charts, compares them with `PROJECT_CHART_SHA256` and `OPERATOR_CHART_SHA256`, and writes them; on a bump it fails and prints the new checksum.
3. Put the new checksums into `deploy/versions.env` and run the script again.
4. `make check`, then `make env-up` and `make env-smoke`: the new chart has to install a project on the local environment.

## A fresh server: the bundle and the VM

`make dist` builds the bundle a server installs from (`docs/install.md`), and four targets run that install on a throwaway QEMU VM on this machine. Everything the VM leaves lives under `.cache/vm` and goes with `make vm-down`.

| Target | What it does |
|---|---|
| `make dist` | Builds our three images and writes `dist/sibilla-<git describe>-<arch>.tar.gz` for this host's architecture, or for `ARCH=amd64` / `ARCH=arm64`. |
| `make vm-up` | Creates the VM and waits for SSH. Idempotent: when it is already running it says so. |
| `make vm-install` | Makes a CA and a wildcard certificate for `*.vm.sibilla.localhost` and `*.studio.vm.sibilla.localhost` in `.cache/vm` (once per VM), copies them and the newest amd64 bundle to the VM and runs `install.sh --tls-cert --tls-key` on it, the bring-your-own path. The second run changes nothing. |
| `make vm-smoke` | From this machine through the VM's forwarded ports: reads the install's token, creates a project through the API, waits for `ACTIVE_HEALTHY`, checks the publishable key answers the project's auth health, checks Mailpit, links the project with the pinned CLI and pushes a migration through the 5432 router, then deletes the project. One `PASS`/`FAIL` line per step. |
| `make vm-status` | What is running, what the install recorded, and the node. |
| `make vm-kubeconfig` | Copies the VM's k3s kubeconfig to `.cache/vm/kubeconfig` with its server on the forwarded port 6443, for the suite and for kubectl by hand. |
| `make vm-down` | Stops the VM and removes `.cache/vm`. The pinned Ubuntu image stays in `.cache/vm-base`. |
| `make vm-e2e` | The whole end-to-end suite against the VM: `dist ARCH=amd64`, `vm-up`, `vm-install`, then the suite with `SIBILLA_E2E_TARGET=vm`. The VM goes away at the end also when the suite fails; `VM_KEEP=1` keeps it. |

The VM is Ubuntu 24.04 (the dated cloud image pinned in `deploy/versions.env`, checked by SHA-256, amd64), 4 CPUs and 8 GiB of RAM, with QEMU from one pinned nixpkgs revision and user-mode networking. The host forwards 2222 to the VM's SSH, 18443 to its port 443, 18080 to its port 80, 5432 to the router and 6443 to the Kubernetes API. A per-VM SSH key and a cloud-init seed are generated under `.cache/vm`.

The domain is `vm.sibilla.localhost`. Every name under `.localhost` resolves to loopback on the host with no DNS server involved, so this machine reaches the VM without a hosts-file edit and without depending on a public resolver: one smoke run failed when a lookup through the home router briefly gave no IPv4 answer and the CLI took the database host for an IPv6-only one (`DbConfigIpv6Error`).

QEMU's user-mode networking takes an IPv4 host address only, so its forwards listen on `127.0.0.1`. A name under `.localhost` resolves to `::1` first here, so `scripts/vm.sh` runs `scripts/vm-forwards.mjs`, which listens on the same ports on `::1` and passes each connection to `127.0.0.1`: no client has to fall back from one address family to the other. Nothing inside the cluster resolves the platform's own names: the console reaches the API as `sibilla-api.sibilla-system.svc`, the router computes a project's Postgres from the TLS server name, and a project's URLs are only ever printed for the outside world.

The pinned Ubuntu image is kept in `.cache/vm-base`, outside the VM's own directory, so `make vm-down` costs the next run no 600 MB download.

The local environment and the VM both use host port 5432: never run both at once.

To add a step, add a block to the `check` recipe in the `Makefile`: print a header, run the tool so its own output reaches the terminal, then call `record <step name> <exit code>`. The summary line and the exit code follow from that. A tool that has to be downloaded goes in `.cache/` with its version at the top of the `Makefile`.

`make install-test` runs the install's preflight alone, which `make check` runs too. It sources the functions of `scripts/install.sh` out of a copy with `main` cut off, against bundles it makes in a temporary directory: the architecture refusal both ways, a bundle that records none, the two pins of each architecture and a wrong one of each, the two architectures swapped in `bundle.env`, a bundle that does not match its `SHA256SUMS`, the cgroup decision against the kernel, and the firewall reading of `iptables -S` on the chains of a clean Ubuntu server, of the arm64 test machine this was written for, of a host with ufw on and of one with Docker. It also checks that `--fix-firewall` writes four `INSERT`s and no other change, that a second run adds nothing, and that the refusal changes no rule. The last three cases are breaks: a firewall check that always passes, a pin check that reads the amd64 pin for arm64, and an architecture check that trusts `bundle.env` over the machine. Each must make its case fail, which is how the cases are shown to be able to fail.

`make check-selftest` proves the checks can fail. It copies the repository into a temporary directory, checks that `make check` passes on the unchanged copy, then applies one break at a time to a fresh copy: wrong formatting, a wrong `Printf` verb, an unused function, a failing test, an unquoted variable in a shell script, a file that does not compile, a test file in `e2e/` with a type error, and a design token that stops being readable. For each it asserts that `make check` exits non-zero, that the summary marks the expected step `FAIL`, and that the output names the broken file. It prints one `PASS` or `FAIL` line per case, prints the whole `make check` output of a failing case, removes its temporary directories on exit, and exits non-zero if any case failed. Each copy links the real `e2e/node_modules`, so the self-test typechecks without the network.

Spikes verify themselves with one script each, `spikes/<name>/verify.sh`, which exits 0 only when every pass criterion holds and prints which criterion failed otherwise. They are not part of `make check`.

The MCP routes' tests are `go test ./cmd/sibilla-api -run 'TestDatabaseQuery|TestDatabaseMigrations|TestLegacyAPIKeys|TestFunctionBodyRoute|TestOrganizationBySlug|TestProfile'`: they run every route against a real store and a fake engine, and cover another organization getting 404 on each route, the upstream answer shapes (an array of row objects for a query, the migration history, the multipart function body), the read-only refusal, bound parameters not splicing into the text, and the audit rows holding that SQL ran with never the text, the results or the migration name. The function body test reads the `Content-Disposition` header directly because Go's multipart reader strips the directory part of a filename, which the tools' parser keeps.

The functions routes' tests are `go test ./cmd/sibilla-api -run TestFunctions`: they run every route against a real store, and cover another organization getting 404, the 400 cases (a slug that is a path or has a dot, a body with no `EZBR` magic, an uploaded file named `../../etc/x.ts`, `/etc/x.ts` or with a backslash), 413 over 20 MiB, 409 on a project that is not healthy, the duplicate-slug path with the message the CLI looks for, the version bump on an update and on a `--use-api` redeploy, the list echoing `ezbr_sha256`, an uploaded file stored under its cleaned name and two parts that clean to the same name refused. One test checks that no bundle or source bytes reach the request log or the audit log.

The auth URL settings' tests are `go test ./cmd/sibilla-api -run 'TestAuthConfig|TestReconciler.*Auth|TestReconcilerCreate|TestReconcilerInstall'`: they run both routes against a real store and a fake engine, and cover the answer before any change (the project URL for both, the six fixed settings, and the fields the platform does not set left out), the PATCH answer agreeing with the GET, the list trimmed and the empty entries dropped, every 400 case (a relative `site_url`, another scheme, no host, a comma, an entry that is not a URL, an entry GoTrue cannot compile, one unsupported field and two), a refused PATCH changing nothing and moving no revision, a field at the value GET reports and a `null` both accepted, a no-op not moving the revision, 409 on a project that is not healthy, 404 for another organization and for an unknown ref, and 401 with no token. The reconciler tests cover a newer revision applied once and not again, a failed apply left pending with the project still `healthy` and retried on the next pass, a change landing while the first is being applied not recorded as done, and the install carrying the settings.

`go test ./internal/engine -run TestValuesSurviveHostileAuthSettings` renders the values with a quote, a newline, a template's own braces, a YAML tag and a backslash in both settings, and checks the value arrives whole and no other key of the document moves: the template puts them in as YAML double-quoted scalars (`yamlString` in `internal/engine/values.go`), never pasted as text. `go test ./internal/engine -run TestUpgradeDecision` checks what the engine does about a release before applying settings: an upgrade or rollback left pending for longer than the install timeout is rolled back to the last deployed or superseded revision, a younger one is `ErrUpgradeInProgress`, a release that never deployed is `ErrNotDeployed`. `make engine-test` runs `TestApplyAuthSettingsAgainstTheLocalEnvironment` with the rest of the engine's integration tests: it creates a project, applies new settings, and checks the release moved exactly one revision.

The store's tests are `go test ./internal/store -run 'TestProjectAuthSettings|TestPendingAuth'`: a new project has nothing stored, every write bumps the revision, an empty list is kept as a setting, the audit rows name the fields and never the values, an empty `site_url` and an outsider are refused, and the pending list follows the applied revision (a project that is still `creating` is not on it).

The internal sync route's tests are `go test ./cmd/sibilla-api -run TestSync` (in the same package): they run the route against a real store and a fake engine, and cover the answer holding one function of each deploy shape with its bytes, the sync token refused on another project's ref and on an unknown one, an access token refused both ways (it never authenticates the sync route, a sync token never authenticates a user route), the `unchanged` answer for a sidecar whose revision is current, the body route answering exactly what was stored and refusing another project's token, and a check that no function code and no sync token reach the API log.

The sidecar's tests are the `TestSync*` tests of `cmd/sibilla-api/functions-sync_test.go`, against a fake API: a function's code is on disk and named by the manifest only complete (the `EZBR` brotli layer removed for a bundle, the workdir layout kept for sources), what no manifest names is swept, a failed download switches nothing, the secrets land in the manifest a worker reads, five failed polls against a down API change nothing, an empty volume fills on the first sync, and an unchanged revision writes nothing at all. The store's `TestSyncTokenSticksToItsProject` covers the token's life: stored once, resolved to its own project, another ref and a deleted project not found.

The engine's values tests check what the Edge Runtime overlay carries: the component enabled, the runtime image equal to the pin in `versions.env`, the operator's `start` flags repeated with `--main-service` pointing at our ConfigMap, the `functions-sync` container with the API image, and the two shared volumes.

The key routes' tests are `go test ./cmd/sibilla-api -run 'TestProjectAPIKeys|TestProjectAPIKeyRoutes|TestSigningKeyRoutes|TestKeyIDs'` and `go test ./internal/engine -run TestParseSigningKeys`: the id derivation is stable per project and key, distinct across refs, types and key ids, and a version-8 UUID the Management API's pattern accepts; the signing-key parser reads a `jwt-keys` value built the way the operator builds one and answers the public part of the EC key only (the raw `x` and `y`, no `d`, no `k`, no `ext`, `key_ops` reduced to `verify`), and refuses an empty array, a non-array, an unsupported `kty`, a missing `kid`, a wrong curve, a point off the curve and short coordinates. The route tests cover the `{id}` answers for both key kinds, the reveal rule, the timestamps, a foreign user, the unknown id, 409 on a project that is not healthy and 503 when the cluster does not answer.

`go test ./deploy` holds the check of decision 0016: `EDGE_RUNTIME_IMAGE` has to be the tag the pinned CLI bundles functions with, read out of `e2e/node_modules/@supabase/cli-linux-*/bin/supabase`. It skips with a message when the CLI is not installed, and fails with both values when the two disagree.

## Store tests

The platform store (`internal/store`) is tested against a real Postgres, so `make check` and `go test ./internal/...` need Docker. `internal/pgtest` starts one container per test binary from `PLATFORM_POSTGRES_IMAGE` in `deploy/versions.env`, on a random local port, gives each test a fresh database, and removes the container when the binary ends, also when a test fails. Container names start with `sibilla-pgtest-`. When Docker is not reachable the tests fail at once with a message that says so, instead of timing out.

## End to end

`make e2e` runs `env-up` first, so it works on a machine where the environment is not up yet, then installs the suite's dependencies when they are missing and runs `e2e/run.ts` with `SIBILLA_E2E_TARGET=local`. `make vm-e2e` runs the same suite against the VM with `SIBILLA_E2E_TARGET=vm`. From no environment it takes about 15 minutes, most of it `env-up` and the project becoming ready; on a running environment it takes about 3 minutes, of which about a minute and a half is the project being created and deleted.

### The target

`e2e/src/target.ts` is the one place that knows where the platform is. `SIBILLA_E2E_TARGET` picks it: `local` (the default) or `vm`. A target gives the suite the domain, the port it reaches the platform on, the kubeconfig, the platform token, the console address and password, the Mailpit address, the project and Studio addresses, and the CLI profile. No test file knows which one it runs against.

| | `local` | `vm` |
|---|---|---|
| domain | `sibilla.localhost` | `vm.sibilla.localhost` |
| HTTPS port the suite uses | 18443 | 18443 (the VM's 443) |
| port in the platform's own URLs | 18443 | none |
| HTTP port, a redirect only | 18000 | 18080 (the VM's 80) |
| the CA every host is signed with | `.cache/local-env/ca.crt`, cert-manager's CA issuer | `.cache/vm/ca.crt`, the certificate `make vm-install` brought |
| router | host 5432, `env-up`'s port mapping | host 5432, the VM's forward |
| kubeconfig | `.cache/local-env/kubeconfig` | `.cache/vm/kubeconfig`, written by `scripts/vm.sh kubeconfig` |
| a user | `make env-bootstrap`, which writes the token and the password to `.cache/local-env` | `sibilla-api admin bootstrap` in the API pod through that kubeconfig, the same command |
| where the token and password are kept | `.cache/local-env/platform-*` | `.cache/vm/platform-*` |

`e2e/run.ts` starts itself again with `NODE_EXTRA_CA_CERTS` set to the target's CA when it is not already, because Node reads it only at startup; the test runner, the CLI and the MCP server inherit it. `e2e/test/https.test.ts` checks that the API, console, project and Studio hosts present a certificate the CA verifies for that name, that port 80 redirects permanently to HTTPS, and that the console's session cookie is `Secure`.

The VM's install puts no port in its URLs, because it is on 443 there. The console builds a Studio hand-off from the platform's own URL, so the suite takes the path and query out of that URL and asks its own Studio origin for it. That is the only place the two addresses differ, and `target.hostUrl` is what bridges them.

The suite bootstraps one user for itself (`sibilla-e2e@<domain>`) and keeps its token and password in the target's cache. A cached token the platform refuses (a cluster that was thrown away) is bootstrapped again. A test that needs a second user of another organization calls `target.bootstrapUser`, which leaves the suite's own user and its cached files as they were.

The run creates one project with a unique name through the platform API (`POST /v1/projects` with the suite's token, waiting for `ACTIVE_HEALTHY` and reading the keys from `api-keys?reveal=true`). There is no port-forward: the CLI reaches the project's database through the platform's 5432 router at `db.<ref>.<domain>:5432`, which `env-up` maps to the host and the VM forwards. At the end, also when a test fails or the run is interrupted, the project is deleted through the API. `SIBILLA_E2E_KEEP=1 make e2e` keeps the project instead and prints the ref to delete it with.

The suite is a Node package in `e2e/` with the built-in `node:test` runner. Node 24 runs the TypeScript files directly. Each file is its own `node --test` run, one after the other in the order `e2e/run.ts` lists: the runner sorts a list of files itself, and `sites.test.ts` starts from a project with no deploys. The run prints one line per test with its name, and every file runs even when one fails; the last line says which files failed, or that all passed, and how many tests ran and passed in all.

`functions deploy` in its default mode bundles with an image the CLI pulls on the host's Docker: `public.ecr.aws/supabase/edge-runtime:v1.79.1`, the first registry of the CLI's own order, pinned by digest as `CLI_BUNDLER_IMAGE`. `env-up` preloads it the way it preloads the CLI's shadow Postgres, and CI caches both tars.

The suite drives the official CLI through `sibilla`: `e2e/run.ts` builds it with `make cli` before the tests, and `e2e/src/cli.ts` runs `.cache/bin/sibilla` with `SIBILLA_SUPABASE_CLI` at the copy of the official CLI the npm package carries, so nothing is ever downloaded. Each token gets its own private configuration directory (`sibilla login --address --token-stdin --ca`), removed when the run ends. Three tests in `e2e/test/api.test.ts` still run the official CLI alone, with a profile (`name`, `api_url`, `dashboard_url`, `project_host`; the CLI fails on unknown keys) and the suite's token in `SUPABASE_ACCESS_TOKEN`: the two that prove the profile path and the one on a refused token. `e2e/run.ts` writes that profile for the target into a temporary directory, so no profile is kept in the repository. There is no database password anywhere: `db push` and `migration list` mint a login role through the Management API, which is the route this suite is here to prove. `link` probes `https://<ref>.<domain>` on 443, which nothing answers on either target; those probes are best effort, `link` exits 0 and writes no version files. The e2e runs the CLI with `--agent yes` so its output survives inside CI.

| Test | What it proves |
|---|---|
| `the CLI lists the project created through the platform` | `supabase projects list` with the profile `run.ts` wrote for the target and the suite's token contains the project's ref and name |
| `the CLI links the project` | `supabase link --project-ref <ref>` exits 0 in a temporary working directory and writes `supabase/.temp/project-ref` |
| `the CLI refuses a token the platform does not know` | `projects list` with a well-formed unknown token exits non-zero with an authorization error, through the official CLI alone and through sibilla |
| `login with a wrong token exits 1, writes nothing and prints nothing on stdout` | `sibilla login` with an unknown token exits 1, its stdout is empty, its stderr names the console's access-token page, and the configuration directory stays empty |
| `projects --json lists the suite's project with its ref, its status and a URL that answers` | the array holds the project with `healthy` and its URL, and the project's own `/auth/v1/.well-known/jwks.json` answers 200 |
| `login with the right token writes a private configuration and whoami reads it back` | from a directory of mode 0755 holding a `token` file of 0644, `sibilla login` writes `platform.json`, `profile.yaml`, `token` and `ca.crt`, puts the directory back to 0700 and every file to 0600, and `sibilla whoami --json` answers the suite's address and email |
| `a second login without --ca fails on the local authority and leaves the first sign-in working` | a second `sibilla login` with no `--ca` against the local CA exits 1 with the `--ca` hint, and `whoami` after it answers what it answered before |
| `projects piped has no escape sequence` | `sibilla projects` with stdout on a pipe holds no `ESC [`, and its header is the design system's |
| `link by project name links it, and an unknown name exits 1` | `sibilla link <name>` writes `supabase/.temp` in a copy of `e2e/supabase`, and an unknown name exits 1 with a hint to `sibilla projects` |
| `a passed-through command exits and prints what the official CLI does` | `projects list` through sibilla exits 0 with the official CLI's own stdout, and a bad `link` exits with the official CLI's own code |
| `--profile is refused with 2` | `sibilla projects list --profile ...` and `sibilla db push --profile=...` both exit 2 |
| `signed out, db push exits 1 and runs nothing` | with an empty configuration directory, `sibilla db push` exits 1, names `sibilla login`, and writes no `supabase/.temp` |
| `the caller's token and profile pointing elsewhere change nothing` | `SUPABASE_ACCESS_TOKEN` and `SUPABASE_PROFILE` of the caller set to another platform still list our project |
| `sibilla whoami and the official whoami both succeed` | the second proves `GET /v1/profile` answers `V1ProfileResponse_Output` |
| `the CLI applies the migrations and a second push finds nothing to apply` | `link` in a temporary copy of `e2e/supabase`, then `supabase db push --remote --yes` with no database password applies `e2e/supabase/migrations/` through the router as the login role the API minted, and the second push reports the database as up to date. A bare `--remote` is the linked project: without it CLI 3.2.0 targets a local stack on 127.0.0.1:54322 |
| `the CLI lists the migration as applied on the database` | `supabase migration list --remote` has a row with both sides filled for the migration |
| `the CLI pulls the linked project's schema` | in a temporary copy of `e2e/supabase` with the migration removed, `migration repair --status reverted` clears the history entry (the pull refuses while local files and the remote history disagree), then `db pull --remote --yes` exits 0, writes one migration file that creates the `notes` table, and `migration list` then shows the pulled file's version in the remote history. The pull runs the CLI's bundled pg-delta engine, which starts the shadow Postgres pinned as `CLI_SHADOW_POSTGRES_IMAGE` on the host's Docker, so `env-up` preloads it like the others |
| `the CLI deploys both functions in the default mode, and a second deploy uploads nothing` | `functions deploy --yes` in a temporary copy of `e2e/supabase` bundles both functions with the CLI's Docker bundler and exits 0, `functions list` shows both with a version and the SHA-256 of their bundle, and a second `functions deploy --yes` of the same code moves no version: the CLI compares its digest with the list's and uploads nothing |
| `the CLI deploys with --use-api and the versions move` | after a bundled deploy, `functions deploy --use-api --yes` uploads the sources as multipart and exits 0, and each function's version is one more than before |
| `the CLI deploys one changed function and only its version moves` | a change in `e2e/supabase/functions/_shared/greeting.ts` then `functions deploy withshared --yes` moves `withshared`'s version by one and leaves `withsibling`'s alone |
| `the CLI deletes a function and the list no longer shows it` | `functions delete withsibling --yes` exits 0 and `functions list` has the other function only |
| `both functions answer after a bundled deploy, through supabase-js and fetch` | after a default-mode deploy, `functions.invoke` on the sibling-import function answers through its sibling module and a plain fetch with the anon key on the `_shared`-import one answers its shared module, within 30 seconds |
| `a --use-api redeploy of changed code is served without a restart` | changed code in `_shared/greeting.ts`, deployed with `--use-api`, is what the function answers within 15 seconds: the pool key makes the new version run on the next request |
| `a secret set is visible to a function within seconds` | `secrets set SEEN_BY_FUNCTION=... --yes` and the function answering the secret's value within 15 seconds: the value crossed to the worker environment through the manifest |
| `verify_jwt is honoured per function` | `withsibling` (`verify_jwt = false` in `config.toml`) answers with no credentials at all; `withshared` answers 401 with no credentials and 200 with the anon key |
| `functions delete makes the function 404` | the deleted slug answers 404 within 15 seconds, while the other functions keep answering |
| `another organization cannot list or deploy the project's functions` | a user of another organization gets 404 from `GET /v1/projects/{ref}/functions` and a non-zero `functions deploy`, and the project's own functions are untouched |
| `the public JWKS is public and holds only the ES256 public key` | the project URL's `/auth/v1/.well-known/jwks.json` answers 200 with no apikey at all and holds exactly one key: `EC`, `ES256`, no `d` and no `k` member anywhere in the document |
| `the signing-keys routes answer the ES256 key in use and the HS256 one previously used` | the platform's `signing-keys` list answers the ES256 key `in_use`, whose `public_jwk` has the same `kid`, `x` and `y` as the public JWKS, and the HS256 key `previously_used` with `public_jwk` null; `signing-keys/{id}` and `signing-keys/legacy` agree with the list, an unknown UUID is 404, another organization's user gets 404 on all three, and no answer carries a `d` or a `k` |
| `a signed-in user gets an ES256 token that verifies with the public JWKS` | a user signed in through supabase-js with the publishable key gets an access token whose header says `ES256` with the JWKS key's `kid`, it verifies with WebCrypto (`crypto.subtle`, ECDSA P-256 with SHA-256) against that JWKS key, and `auth.getClaims()` returns the user's `sub` with no error |
| `the secret key acts as service_role and the publishable key does not` | a supabase-js client with `sb_secret_...` lists users through `auth.admin.listUsers()` and reads every row of the RLS table, including one written after sign-in; with `sb_publishable_...` the admin call is refused with 401 or 403 and the table reads nothing |
| `a forged ES256 token is refused by the API, by auth and by a verify_jwt function` | an ES256 JWT with the same claims, signed with a fresh P-256 key made in the test and the real `kid` in the header, gets 401 from `/rest/v1/notes` (publishable key as apikey), 403 `bad_jwt` from GoTrue on `/auth/v1/user`, and 401 from a deployed `verify_jwt` function that answers 200 to the signed-in user's real token |
| `api-keys/{id} answers the list entry, and an unknown id is 404` | both the publishable and the secret id answer the list's own entry with `reveal=true`, the values stay null without it, an unknown UUID is 404, and the list carries timestamps and the right prefixes |
| `the CLI sets, lists and unsets secrets` | `supabase secrets set FOO=...` exits 0, `secrets list` shows the name and the SHA-256 digest of the value and never the value, `secrets unset` removes it |
| `the MCP server lists the suite's project and its organization, unscoped` | `@supabase/mcp-server-supabase` (pinned, `MCP_SERVER_VERSION`) spawned over stdio with `--api-url` and the suite's token, `--features account`: `list_projects` contains the suite's project, `get_project` answers it, `list_organizations` and `get_organization` answer, and a refused token fails `list_projects` with the server's 401 message |
| `the scoped server answers the database, development and functions tools` | the same server with `--project-ref` and `--features database,development,functions`: `apply_migration` creates a table, `list_tables` shows it, `list_migrations` shows the migration and `supabase migration list` through the CLI shows it too, `execute_sql` reads a row back, `execute_sql` with `--read-only` refuses an insert, `get_publishable_keys` answers, `generate_typescript_types` contains the new table, and a `--use-api` deploy's `list_edge_functions` and `get_edge_function` show the function and its files |
| `a wrong password is refused with the sign-in page and no session` | posting the sign-in form with a wrong password answers 401 with the one message and sets no session cookie |
| `a form posted without the forgery token is refused` | a signed-in form post with no `csrf` field answers 403 and changes nothing |
| `the console lists the deploys, brings an earlier one live and back` | two deploys made with `sibilla deploy`, the project page's link to the Site page and the project's own URL, the page listing both deploys by number with the person's email in each row and linking the site's address, the CLI's newest deploy already live, the earlier one brought live by pressing the button the page offers (its action and its own hidden fields) with the site serving its bytes, the notice once and gone after a reload, the newer one back the same way, a post without the forgery token 403 and moving nothing, and a stylesheet of the console answering without a session. It leaves the newest deploy live |
| `the console signs in, shows the organization and creates a project that becomes healthy` | through the forms with a cookie jar: sign in, see the organization, create a project, reload its page until `ACTIVE_HEALTHY`, read the publishable key and check it answers `/auth/v1/health`, make an access token, run `supabase projects list` with it, revoke it and see the CLI refused, delete the project and watch it leave the list, sign out and get the sign-in page back. Signing out is also checked against the API: the user has one console token fewer afterwards |
| `the CLI generates types for the linked project` | `supabase gen types typescript --linked` with no password and no version file prints the types the project's postgres-meta generated, including the `notes` table the migrations create |
| `a TLS connection through the router reaches the project's own database` | `psql` in the project's Postgres pod reads the instance's `system_identifier` directly and through the router with `sslmode=require`, logging in with a login role the platform minted: the same value can only come from that project's database |
| `a plaintext connection through the router is refused with its message` | the same `psql` with `sslmode=disable` exits non-zero with the router's `this port needs TLS and the server name of a known project` |
| `two new users sign in with a magic link caught in Mailpit` | the mail reaches each recipient in Mailpit, its link gives a session through supabase-js, and `auth.getUser()` returns that address |
| `each user reads back only its own notes` | row-level security: each user inserts a note and reads back only its own, never another user's |
| `a client with only the publishable key reads no notes` | the publishable key alone sees nothing in a table behind row-level security |
| `a user round-trips a file under its own prefix and the other user cannot read it` | the storage policies: a user uploads and downloads its own bytes, and the other user's download fails |
| `a user receives its own insert and the other user does not` | Realtime `postgres_changes` delivers an insert to its owner's subscription and not to the other user's |
| `GET answers the project URL before any change` | the auth config answers the project URL as `site_url` and as the only entry of `uri_allow_list`, and the six fixed settings with the values the values template really gives them |
| `PATCH changes the settings and GET agrees` | a PATCH with `site_url` `https://app.example.test` and `uri_allow_list` `https://app.example.test/**` answers 200 with those values, and a GET answers the same body |
| `the settings reach the project auth within two minutes` | the project's auth pod runs with `GOTRUE_SITE_URL` and `GOTRUE_URI_ALLOW_LIST` at the new values and is the only one serving: the reconciler applied the revision and the operator rolled the Deployment |
| `a frontend on another origin finishes a magic link` | a magic link requested through supabase-js with `emailRedirectTo: https://app.example.test/welcome` arrives in Mailpit, and following it without following redirects answers a 303 whose `Location` starts with that address and carries an `access_token` and a `refresh_token` |
| `an origin that is not allowed lands on the site URL` | a magic link with `emailRedirectTo: https://evil.example.test/` answers a 303 whose `Location` is the site URL, not that origin |
| `PATCH refuses what it cannot set and changes nothing` | a relative `site_url`, an entry that is not a URL and `jwt_exp` each answer 400 naming the field, and a GET after each still answers the earlier values |
| `another organization gets 404 on both routes` | another organization's user gets 404 from `GET` and from `PATCH` on the config |
| `the console opens the project's Studio with no second login` | the project page has the Open Studio link, the console's `/projects/{ref}/studio` answers a redirect to `<ref>.studio.<domain>/_sibilla/enter?ticket=...`, the ticket is spent for a host-only cookie, and `/project/default` comes back as a 200 Studio page |
| `Studio runs a query through its own API and the answer is 42` | with that cookie, a `POST /api/platform/pg-meta/default/query` of `select 6 * 7 as answer` reaches the project's own postgres-meta and answers a row holding 42, which appears nowhere in the query |
| `no Studio answer carries the basic auth password or a WWW-Authenticate` | the password from the project's `<fullname>-envoy-auth` secret is read with kubectl and searched for in every Studio answer's headers and body, and no answer carries a `WWW-Authenticate` header |
| `the same ticket a second time is refused` | redeeming one ticket twice answers 303 then 403 |
| `a forged Studio cookie gets 403` | a request with no cookie and one with a made-up session id both answer 403 |
| `a user of another organization cannot get a Studio ticket` | `POST /platform/projects/{ref}/studio-ticket` with another organization's token answers 404 |
| `signing out of the console ends the Studio session within 30 seconds` | after `POST /sign-out`, the Studio host answers 403 within the 30 second recheck window |
| `a linked directory deploys the built app with no --project` | `sibilla link <name>` in a temporary working directory, then `sibilla deploy <dist>` from it with no `--project` exits 0, stderr is exactly the two lines of `docs/design/system.md` (the step, then the project, the deploy number and the site's address), stdout is empty, and the site serves the marker the folder was built with |
| `an unlinked directory deploys with --project` | the same folder from a directory that is not linked, with `--project <name>`, and the site serves the new marker on the next request |
| `the deployed app signs in with a magic link and reads its own row` | the app's own files are fetched from the site and run in `node:vm` with supabase-js's own defaults: the app asks for the magic link itself, the mail's link is followed to the site with an `access_token`, the app is loaded again at the address the link lands on and says who is signed in, a note written through the app's form comes back through the app, and a second user signed in the same way sees none of it (row-level security from the site's own origin) |
| `a rollback serves the earlier deploy on the next request and its sign-in still works` | `sibilla rollback` prints the deploy it moved to, the site serves the earlier marker at once, that deploy's app signs in too, and `sibilla rollback <number>` goes forward again |
| `the refusals leave the live site and the deploys as they were` | a dot file, a symlink, a folder without `index.html`, an unlinked directory and a project of another organization, each with a folder that is otherwise fine so it fails for its own reason: exit 1, an empty stdout, the sentence that names the reason, and `GET .../site` and the served bytes the same afterwards |
| `the deployed app is the same bytes the folder holds` | `sibilla deploy --json` prints one document with the project, the number, the address and the counts and no step line, and every file the site serves has the folder's own SHA-256 |
| `the official CLI has no deploy and no rollback of its own` | the pinned CLI's `--help` lists neither command, so ours shadows nothing |

Realtime on a fresh project sometimes drops the first change for a few seconds. The fixture subscribes, then inserts probe rows until one arrives, with a 60 second deadline and a failure that says how many probes arrived. Once a probe has arrived the real test runs once: no retry hides a broken subscription.

To read a failure, look at the line the runner printed for the test: it carries the assertion message, and where the assertion is about a response it carries the error or the rows that came back. A failure that says the project was not created, or that a psql or the CLI cannot reach the database, is the environment, not the suite, and the message shows the command and its output. A mail that never arrives lists the recipients Mailpit saw, and a magic link that is refused prints the auth error.

## Engine tests

`make engine-test` runs `env-up` and then the `internal/engine` integration tests, which are behind the build tag `engine` because they need a cluster. `make check` never runs them. The first creates a project with a random ref, waits for `Status` to be `Ready`, checks the keys, a 200 from `GET https://<ref>.sibilla.localhost:18443/auth/v1/health` with the publishable key, and that the project's Postgres answers `ssl = on` through the 5432 router with the certificate the engine wrote, checks that a second `Create` leaves the release revision alone, deletes the project and checks the namespace is gone. The second, `TestApplyAuthSettingsAgainstTheLocalEnvironment`, applies new auth settings to a project of its own and checks the release moved exactly one revision, and that a ref with no release is refused. The projects are deleted also when a check fails. From no environment the run takes about 5 minutes, on a running one about 3.

## Planned

| Layer | Command | Covers |
|---|---|---|
| Everything fast | `make check` | format, lint, typecheck, unit tests, fast integration tests |
| CI | same two commands | nothing CI-only |

## CI

GitHub Actions runs the same two commands, from `.github/workflows/ci.yml`.

| Job | What it runs | When |
|---|---|---|
| `check` | `make check` | every push, every pull request |
| `e2e` | `make e2e`, then `make env-down` even after a failure | push to `main`, pull requests, manual (`gh workflow run ci.yml --ref <branch>`) |

Tool versions are written once at the top of the workflow (Go comes from `go.mod`), every third-party action is pinned to a commit SHA, and the caches are keyed with `hashFiles` on the files that pin what they hold (`e2e/package-lock.json`, `Makefile`, `deploy/versions.env`). Changing one of them only costs a cache miss.

Before `make e2e` the workflow frees runner disk: the images the runner ships with are not needed and `k3d image import` needs room for the tar. On `ubuntu-24.04` everything `make env-up` needs is there; `*.localhost` resolves without any extra step.

When `e2e` fails, `scripts/ci-diagnostics.sh` runs before `make env-down` and is uploaded as the artifact `e2e-failure`: the output of `make env-status`, `kubectl get pods -A`, and when the project still exists its pods' logs (tail 500 lines each). No keys file is ever included.

To read a failure, open the run and read the tests' own messages first; the artifact is for what the messages do not show. To rerun a job: `gh run rerun <run id> --failed`, or `gh workflow run ci.yml --ref <branch>` for a fresh run; the Actions page has a button for both.

## Rules for failure output

- A failing check names what failed and shows the relevant output, not just an exit code.
- A test that needs a service says which one was unreachable.
- No retries that hide a flaky test.

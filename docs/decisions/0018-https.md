# 0018: HTTPS on every public host

Date: 2026-11-22. Status: accepted by the planner, built in task 033; Marco to review.

## Decision

Every HTTP host the platform serves (console, API, each project `<ref>.<domain>`, each Studio `<ref>.studio.<domain>`, Mailpit on a test install) answers on HTTPS, port 443, through the Traefik that k3s ships. Port 80 answers only with a permanent redirect to HTTPS. Plain HTTP is no longer an install option. The 5432 router is unchanged: Postgres keeps its own certificates (decision 0013).

Certificates come from one of two sources, chosen at install:

- **The operator brings one** (`install.sh --tls-cert <file> --tls-key <file>`). It must cover `console.<domain>`, `api.<domain>` and `*.studio.<domain>` besides `*.<domain>`, which in practice means a wildcard certificate with the two names `*.<domain>` and `*.studio.<domain>`. It becomes Traefik's default certificate (a `TLSStore` named `default`), so every host, present and future, is served with it and nothing is issued per project. Renewing it is the operator's job: run `install.sh` again with the new files.
- **Let's Encrypt** (`install.sh --acme-email <email>`). cert-manager, pinned, with a `ClusterIssuer` for the Let's Encrypt production directory and the HTTP-01 challenge through Traefik. One certificate covers the platform hosts (console, API) and is Traefik's default; each project gets its own certificate for its two hosts (`<ref>.<domain>` and `<ref>.studio.<domain>`), requested by the project's Ingress (`cert-manager.io/cluster-issuer` annotation and a `tls` entry, both supported by the project chart). It goes away with the project's namespace. cert-manager renews.

Exactly one of the two is required; `install.sh` refuses to run with neither or both. A wildcard from Let's Encrypt needs the DNS-01 challenge, which needs credentials for the operator's DNS provider: not built now. An operator who wants a wildcard gets it with their own tooling and brings it.

The engine knows only an issuer name (`SIBILLA_TLS_ISSUER`): when it is set, a project's Ingress asks that issuer for the project's certificate; when it is empty, the project relies on the default certificate. This is the same mechanism a custom domain would use later (one more host in a `tls` entry, or one more Ingress with the annotation), so per-site custom domains need no new design, only HTTP-01 for a host the operator does not control the DNS of, which is exactly what HTTP-01 is for.

Cookies: the console's session cookie and the Studio cookies are always `Secure` (they already follow the public scheme, decision 0014), so nothing changes in their code; `SIBILLA_CONSOLE_SECURE_COOKIES` becomes `true` in the manifest.

Testing, where Let's Encrypt cannot be reached:

- The local environment uses the cert-manager path with a `ClusterIssuer` of kind `CA` instead of ACME: `make env-up` makes a local CA in `.cache/local-env/ca.crt` and the issuer signs every host with it. Everything but the ACME exchange itself is the Let's Encrypt path (per-project certificates through the Ingress, the platform certificate as default).
- The VM uses the bring-your-own path: `scripts/vm.sh` makes a local CA and a wildcard certificate signed by it and passes them to `install.sh`, exactly as an operator would. Its CA goes in `.cache/vm/ca.crt`.
- The suite, the CLI and the MCP server trust that CA through `NODE_EXTRA_CA_CERTS`; scripts pass `--cacert` to curl.

## Why

- Traefik is already there and terminates TLS on its `websecure` entrypoint; a default certificate covers every host we will ever add, including projects created after the install, with zero per-project work.
- HTTP-01 per host works with any DNS provider and needs no credentials, which keeps the install one command; the wildcard DNS record the platform already requires is all it needs. Let's Encrypt limits new certificates to 50 per registered domain per week, and each project takes one: enough for a self-hosted platform, and an operator who creates more brings a wildcard.
- cert-manager is the standard way to get certificates on Kubernetes, renews on its own, and its Ingress annotation is the hook custom domains will use. Traefik's own ACME client keeps its state in a file of one pod and cannot request a certificate for a host that only appears in a `tls` list.
- Testing the cert-manager path locally with a CA issuer and the operator path on the VM covers both sources with the suite; only the ACME exchange is not exercised before a real server.

## Consequences

- `install.sh` takes `--acme-email` or `--tls-cert`/`--tls-key`; `docs/install.md` documents both, with the DNS records and the open port 80 that Let's Encrypt needs.
- The bundle carries the cert-manager chart (`deploy/charts/cert-manager.tgz`, checksum pinned like the others); its images are pulled at install, like the operator's.
- A project's certificate is issued after its namespace exists. With Let's Encrypt the project is reachable over HTTPS a few seconds to a minute after it is created; until then Traefik answers with its default certificate. The project status does not wait for the certificate.
- The API and the console URLs, the CLI profile and the URLs the platform prints are `https://`. The local environment answers on host port 18443 (HTTPS) and 18000 (redirect), the VM on 18443 (forwarded to 443) and 18080 (forwarded to 80).
- The redirect on port 80 is Traefik's entrypoint redirect, which also catches the HTTP-01 challenge; Let's Encrypt follows a redirect to HTTPS on 443 and does not check the certificate there, so the challenge still succeeds. This is the part the suite cannot prove; the first real install proves it.

## Update, task 050: custom domains

A site's custom domain gets its certificate through the mechanism this decision foresaw: one more Ingress with the issuer's annotation and a `tls` entry, through HTTP-01. The Ingress is in `sibilla-system`, not in the project's namespace, because it has to reach the sites server (decision 0023). An install with the operator's own certificate has no issuer and refuses a custom domain.

## Update, task 063: the site's own certificate

A project's site host, `<ref>.site.<domain>`, is no longer on the project's certificate. Every live project has one more Ingress in `sibilla-system`, `sibilla-site-<ref>`, which asks the issuer for a certificate for that host alone (decision 0026), so the site does not depend on the project's stack. A project is now two certificates with Let's Encrypt. An existing project is moved only once its site's certificate is ready, so the site never goes without one.

## Update, task 081: proxies in front

An install behind a CDN names it with `install.sh --trusted-proxies` (`cloudflare`, address ranges, or both). Traefik keeps `X-Forwarded-For` from those ranges on both entrypoints (`forwardedHeaders.trustedIPs`) and drops it from anybody else, as before; the API, the console and the sites server trust the same ranges as one more hop. Cloudflare's ranges are pinned in `scripts/install.sh` with the date they were fetched, and an upgrade applies the bundle's. `X-Forwarded-For` is enough: it works for any proxy and Traefik reads it natively, while `CF-Connecting-IP` is Cloudflare's alone and would need its own trust in Traefik and in our code to be safe from a client that reaches the server directly.

## Update, task 084: the ACME challenge on port 80

Port 80 answers one request instead of redirecting it: a pending HTTP-01 challenge, `/.well-known/acme-challenge/<token>` on a host that has one. Behind Cloudflare in Full (strict) the redirect broke the first certificate of a proxied host: Cloudflare forwards an HTTP request over HTTP, Let's Encrypt follows the redirect, and Cloudflare then refuses the origin's provisional certificate with 526 (`docs/research/acme-behind-cdn.md`). The consequence above, that Let's Encrypt follows the redirect, holds only with nothing in between that checks the certificate.

Traefik's entrypoint redirect gets priority 100000, above every Ingress (rule length, or 10000 at most for a stack's), and the Let's Encrypt issuer's `ingressTemplate` gives the solver's Ingress 100001. Every other request on port 80, the challenge path of a host with no pending challenge included, still gets the permanent redirect. Traefik's own `allowACMEByPass` would leave the path to the Ingresses of every host, which serves sites over plain HTTP, so it is not used. An upgrade applies both manifests again.

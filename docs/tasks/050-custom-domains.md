# 050: Custom domains for sites

## Goal

A project's site answers on a domain its owner brings, such as `app.example.com`, with its own HTTPS certificate, next to `<ref>.site.<domain>`. A person adds and removes the domain in the console or with `sibilla domains`, and the site keeps working on it across a platform upgrade.

## Context

The owner wants to move an app whose frontend lives at `notes.example.com` onto a Sibilla install whose domain is `sibilla.example.com`. Today a site answers only on `<ref>.site.<domain>`, so the app would change address.

- Sites: `docs/spec/sites.md` and decision 0020. `sibilla-sites` (a Deployment in `sibilla-system` running the API image with `serve-sites`) finds the project from the host `<ref>.site.<domain>`. One wildcard Ingress `*.site.<domain>` in `sibilla-system` routes to it (`deploy/platform.yaml`).
- HTTPS: decision 0018. With Let's Encrypt the engine knows an issuer (`SIBILLA_TLS_ISSUER`) and each project's Ingress asks it for a certificate through the `cert-manager.io/cluster-issuer` annotation; HTTP-01 through Traefik. The decision already says a custom domain is "one more Ingress with the annotation". The local environment uses a `CA` ClusterIssuer that signs any name, so the same path runs there. An install with a certificate the operator brought has no issuer.
- Permissions: decision 0012. The API's account may manage a project's Ingress inside that project's namespace, nothing in `sibilla-system`, and an admission policy guards what RBAC cannot scope. An Ingress in a project namespace can only point at a Service of that namespace.
- Upgrades: decision 0022 and `install.sh --upgrade`. Projects are moved by the reconciler, one at a time; anything a domain needs in the cluster must survive an upgrade and be put back by the reconciler if it goes missing.
- Auth: a project's sign-in addresses (`site_url`, `uri_allow_list`) are set in the console's Settings (`docs/spec/console.md`); a magic link to a custom domain needs that domain in the allow list.
- The console is React (`cmd/sibilla-console/web/`), its Site page is task 039 and 042. The CLI is `cmd/sibilla`, `docs/spec/cli.md`.
- `*.localhost` resolves to the loopback address on this machine, so a local test can use a host like `app-<random>.localhost` on port 18443 as its custom domain.

## Scope

1. **The model.** A domain belongs to one project; a host belongs to at most one project in the whole platform. Refuse: a host under the platform's own domain, an IP address, a wildcard, an invalid name, more than a small number per project (say 5). Store domains in the platform database with an audited write, deleted with the project.
2. **Routing and certificates.** Choose how a custom host reaches `sibilla-sites` with its own certificate, within decision 0012's limits, and write it as decision `0023`. Two shapes to weigh, and say why you pick one: an Ingress in the project's namespace with an `ExternalName` Service pointing at `sibilla-sites` (Traefik's `allowExternalNameServices` is off by default in k3s and would need a `HelmChartConfig` from the install), or an Ingress in `sibilla-system` that the API may write with a narrow new permission guarded like 0012 does. The certificate comes from the install's issuer; on an install without one, refuse to add a domain with a message that says why. The reconciler keeps the cluster objects in line with the database, so a domain survives an upgrade and a deleted object comes back.
3. **Serving.** `serve-sites` finds the project from a custom host too, from the database, with no restart when a domain is added. The rest of the sites spec (lookup, headers, 404s, `_sibilla`) is unchanged on a custom host.
4. **Status.** A domain's state is visible: waiting for DNS or the certificate, ready, or failed with cert-manager's reason. Say what the person must set in DNS (a CNAME to the platform's host, or an A record to its address).
5. **Routes.** `GET`, `POST` and `DELETE` under `/platform/projects/{ref}/site/domains`, behind the token and organization check like the other site routes. Spec in `docs/spec/sites.md`.
6. **Console.** On the Site page: the list with each domain's state and the DNS record to set, add, remove with a confirmation. Follow `docs/design/system.md`.
7. **CLI.** `sibilla domains [--project p]`, `sibilla domains add <host>`, `sibilla domains remove <host>`, with `--json`, in `docs/spec/cli.md`.
8. **Auth.** Adding a domain does not change the sign-in addresses by itself; the console says, next to a ready domain, that it has to be added to them in Settings to sign in from it, with a link.

## Out of scope

Custom domains for a project's API or Studio host. DNS-01 and wildcard certificates. Checking DNS from the API (cert-manager's state is the check). Redirects between the custom host and `<ref>.site.<domain>`. Changing an upstream image.

## Acceptance criteria

- [ ] Decision `0023` records the routing choice and why; `0018` and `0012` say what changed, if anything did.
- [ ] Unit tests for the host rules (taken, under the platform domain, invalid, the limit) and for the lookup of a custom host in `serve-sites`.
- [ ] An e2e test on the local environment: add `app-<random>.localhost` to a project, wait until ready, deploy a site, read it over HTTPS on that host with the local CA, see it on the console's Site page, remove the domain, and the host answers the platform's 404 or no certificate for it.
- [ ] The same domain cannot be added to a second project; removing a project removes its domains and their cluster objects.
- [ ] `make upgrade-test` still passes, and a domain added before the upgrade still serves after it (add it to that test).
- [ ] `docs/spec/sites.md`, `docs/spec/cli.md`, `docs/spec/console.md` and `docs/install.md` (DNS for a custom domain, the Let's Encrypt limit of 50 certificates a week per registered domain) are updated.

## Verification

```sh
make check
make e2e
make upgrade-test
```

All from scratch (`make env-down` first). Run anything that starts Chromium with `env -u LD_LIBRARY_PATH`. Before every build `df -BG /` must show at least 30 GB free; below 15 GB stop and say so. Other containers on this machine are not yours: `sibilla-backup-*` belongs to a spike running at the same time, and `kind-control-plane`, `cele-*` are the owner's. Never prune Docker.

## Report

What was built, the routing choice in two lines, the result line of each verification command, what you did not do, and anything that surprised you.

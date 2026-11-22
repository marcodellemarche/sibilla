# 033: HTTPS on every public host

## Goal

The console, the API, every project and every Studio answer on HTTPS with a certificate a client can verify, port 80 redirects to HTTPS, and `install.sh` takes either a certificate the operator brings or an email for Let's Encrypt. The e2e suite passes over HTTPS on the local environment and on a fresh VM.

## Context

- Read `AGENTS.md`, `docs/testing.md`, `docs/install.md` and `docs/decisions/0018-https.md` (the design this task builds), decisions 0013, 0014 and 0015.
- k3s ships Traefik 3.7.15 (chart 41.6.1, `rancher/mirrored-library-traefik`). Its `websecure` entrypoint already has `http.tls=true`, so every Ingress router on it is served with TLS; without a configured certificate it is Traefik's self-signed one. The chart takes `ports.web.http.redirections.entryPoint` (to, scheme, permanent) for an entrypoint redirect; k3s reads chart values from a `HelmChartConfig` named `traefik` in `kube-system`. A `TLSStore` named `default` (CRD `tlsstores.traefik.io`) sets the default certificate from a Secret in its own namespace.
- The project chart 0.8.4 renders its Ingress with `ingress.annotations` and `ingress.tls` (`templates/ingress.yaml` inside `deploy/charts/supabase-project.tgz`), so the engine can ask cert-manager for a certificate per project through `internal/engine/values-project.yaml.tmpl`; a test keeps that template and `deploy/dev/values-project.yaml` in step.
- cert-manager v1.21.3 (released 2026-10-23, https://github.com/cert-manager/cert-manager/releases/tag/v1.21.3), chart `cert-manager` from `https://charts.jetstack.io`, images multi-arch. Its Ingress shim reads `cert-manager.io/cluster-issuer` and the Ingress `tls` hosts. A `ClusterIssuer` of kind `CA` signs with a key pair in a Secret of the cert-manager namespace.
- The API already builds URLs from `SIBILLA_PUBLIC_URL_SCHEME` and `SIBILLA_PUBLIC_URL_PORT`; Studio cookies are `Secure` when the scheme is `https`; the console has `SIBILLA_CONSOLE_SECURE_COOKIES`.
- The suite reads the target's CA from `ca.crt` next to its kubeconfig (`e2e/src/mcp.ts`). Node reads `NODE_EXTRA_CA_CERTS` only when it starts. The pinned CLI trusts `NODE_EXTRA_CA_CERTS` too (spike 1, part 4).

## Scope

1. Decision 0018 as written; pin cert-manager (chart version and checksum in `deploy/versions.env`, the archive in `deploy/charts/`, fetched by `scripts/fetch-project-chart.sh`).
2. Manifests: the Traefik `HelmChartConfig` with the redirect, the `TLSStore` default on Secret `sibilla-tls` in `sibilla-system`, the platform `Certificate` (issuer mode) for the platform hosts written into that Secret, and the Let's Encrypt `ClusterIssuer` (ACME production, HTTP-01 through class `traefik`, email filled in). Platform ConfigMap: scheme `https`, the issuer name, Secure console cookies.
3. Engine: `SIBILLA_TLS_ISSUER`; when set, the project's Ingress has the issuer annotation and a `tls` entry for `<ref>.<domain>` and `<ref>.studio.<domain>`. Unit tests for both cases.
4. Local environment: a local CA under `.cache/local-env/`, cert-manager with a CA `ClusterIssuer`, host port 18443 for HTTPS next to 18000, every URL the scripts and the suite use in `https://`, curl with `--cacert`.
5. `install.sh`: `--acme-email` or `--tls-cert`/`--tls-key` (exactly one), certificate checked against the names it must cover, cert-manager installed only for ACME; the bundle carries the chart. The VM: `scripts/vm.sh` makes a CA and a wildcard certificate and installs with them, forwards 18443 to 443.
6. e2e: the targets speak HTTPS with the CA, run.ts and the test runner trust it; a test that port 80 redirects to HTTPS and that the certificate verifies on the API, the console, the project and Studio hosts; the console cookie is `Secure`.
7. Docs: `docs/install.md` (both certificate sources, DNS records, ports 80 and 443 open), `docs/testing.md`, `docs/spec/console.md` if the cookie text changes.

## Out of scope

- DNS-01 and wildcards from Let's Encrypt, the Let's Encrypt staging directory, custom domains per site, HTTP/3.
- `docs/vision.md`, `docs/roadmap.md`, `AGENTS.md`, decisions 0002, 0003, 0014.

## Acceptance criteria

- [ ] `make e2e` passes from scratch on the local environment over HTTPS.
- [ ] `make vm-e2e` passes on a fresh VM installed with `--tls-cert`/`--tls-key`.
- [ ] A plain HTTP request to the API answers a permanent redirect to `https://`.
- [ ] `make check` passes; `make dist` builds a bundle with the cert-manager chart.

## Verification

```sh
make check
make env-down; make e2e
make env-down
make vm-e2e
```

## Report

What was built, both runs' summary lines, what could not be verified (the ACME exchange), anything in decision 0018 that turned out wrong.

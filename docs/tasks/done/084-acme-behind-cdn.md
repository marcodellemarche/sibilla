# 084: A custom domain's first certificate through a CDN proxy

## Goal

A custom domain whose DNS record is proxied by Cloudflare with SSL mode Full (strict) gets its first Let's Encrypt certificate without the owner switching the record to DNS only.

## Context

- Custom domains: `internal/engine/domains.go`, `docs/spec/sites.md`, the ClusterIssuer in `deploy/letsencrypt.yaml` (HTTP-01 through an Ingress of class `traefik`), the admission policies in `deploy/platform.yaml` that check Ingresses and their annotations. Proxies in front of an install are documented since task 081 (`docs/tasks/done/081-trusted-proxies.md`).
- Port 80 only redirects (decision 0018): `deploy/https.yaml` sets Traefik's entrypoint redirection `web` to `websecure`, permanent.
- What we saw on the owner's server: with the zone in Full (strict) and the record proxied, the challenge stayed at `wrong status code '526', expected '200'`. A plain `curl http://<origin>/.well-known/acme-challenge/<token>` got a 308 straight from Traefik. The likely chain: Let's Encrypt asks over HTTP, Cloudflare forwards over HTTP, Traefik answers 308 to HTTPS, Let's Encrypt follows it, Cloudflare connects to the origin over HTTPS and refuses its provisional certificate (526). Renewals pass, because by then the origin has a valid certificate. This is a hypothesis: confirm from Cloudflare's documentation how each SSL mode picks the protocol to the origin, and record the source in `docs/research/` with a link.
- In Traefik, the entrypoint redirection is a router of its own with a very high default priority, so it beats every other router on `web`, including the one cert-manager's solver Ingress creates. Check the pinned Traefik (the one k3s `K3S_VERSION` in `deploy/versions.env` ships) for the `redirections.entryPoint.priority` option and its default, and how Ingresses without an entrypoint annotation are attached (to every entrypoint, which would put every site on plain HTTP if the redirect simply lost priority).

## Scope

- Make `GET http://<host>/.well-known/acme-challenge/<token>` reach the solver while every other request on port 80 still gets the permanent redirect to HTTPS. Pick the smallest change that keeps decision 0018 true for everything else. Options to weigh: a low priority for the entrypoint redirect plus the platform's Ingresses pinned to `websecure`; a priority annotation on the solver Ingress through the ClusterIssuer's `ingressTemplate`; something better you find. Keep the admission policies consistent with whatever annotation you add.
- An existing install picks the change up on upgrade (`sibilla-upgrade`), with nothing to do by hand.
- Document, where task 081 documents proxies, that the first certificate works through a proxied record, and anything the owner still must set on the CDN side (for example whether Cloudflare's "Always Use HTTPS" exempts the ACME path, from a source).
- Update decision 0018 or the spec it lives in with the exception.

## Out of scope

DNS-01 challenges, Cloudflare API integration, the NXDOMAIN cache of a domain added before its DNS record exists, any other redirect.

## Acceptance criteria

- [ ] A test (unit test on the rendered manifests, or a check in the existing domains e2e file that the planner will run) asserts that on port 80 a request to `/.well-known/acme-challenge/<token>` for a host with a pending challenge is served by the solver, and any other path, including `/.well-known/acme-challenge/` on a host with no challenge, is a 308 to HTTPS.
- [ ] The research note cites Cloudflare's documentation for the SSL modes.
- [ ] The docs say what the owner needs on the CDN side.

## Verification

```sh
make check
```

If you need the local environment to confirm Traefik's routing, run one targeted check only, inside the lock as `AGENTS.md` and `docs/handoff.md` say (`flock .cache/env.lock env -u LD_LIBRARY_PATH bash -c 'make env-down; make env-up; ...'`), with `timeout 90m`. Do not run `make e2e` or `make upgrade-test`: the planner runs them later.

## Report

The cause as confirmed (with sources), the change, the result of the commands, and how an upgrade applies it.

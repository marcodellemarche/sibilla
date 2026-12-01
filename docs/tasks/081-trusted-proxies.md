# 081: The client's address behind a CDN

## Goal

An install can name the proxies in front of it (Cloudflare, or a list of address ranges), so sites, apps, the API and the console see the visitor's own address instead of the proxy's.

## Context

- Traefik is configured by `deploy/https.yaml` (a k3s `HelmChartConfig`); `externalTrafficPolicy: Local` already gives Traefik the client's address on a direct connection. Traefik ignores a client's `X-Forwarded-For` unless the peer is in `ports.<entrypoint>.forwardedHeaders.trustedIPs`.
- The API and the console read the client from `X-Forwarded-For` through `internal/clientaddr` (`Trusted`, read from the right, trusting only the pod network); the sign-in limit per address depends on it (tasks 055 and later). The sites server passes `X-Forwarded-For` to apps (`cmd/sibilla-api/serve-sites-app.go`).
- `scripts/install.sh` keeps its options in the install record (`install.env`) and reapplies them on `--upgrade`.
- Cloudflare publishes its ranges at https://www.cloudflare.com/ips-v4 and https://www.cloudflare.com/ips-v6. Fetch them while writing this task, pin them in the repository with the date and the source, and say in the report how they were fetched.

## Scope

1. `install.sh --trusted-proxies <list>` where the list is `cloudflare` (the pinned ranges) and/or address ranges, comma separated; kept in `install.env`, reapplied by `--upgrade`, removable with `--trusted-proxies none`. Validated: a bad range is refused before anything changes.
2. Traefik trusts `X-Forwarded-For` from those ranges on both entrypoints.
3. The API and the console trust the same ranges as hops in `clientaddr` (passed through the platform's ConfigMap), so a request through the proxy counts the visitor's address for the sign-in limit, and a client cannot forge one when it connects directly.
4. Apps and sites behind the proxy get the visitor's address first in `X-Forwarded-For`; check what the sites server writes stays right.
5. Tests: `clientaddr` table tests with a proxy hop; `install-test.sh` for the option (kept, upgraded, refused, removed); the rendered Traefik values.
6. Docs: `docs/install.md` (the option, when to use it, refreshing the ranges), decision 0018 or the HTTPS spec with a short update.

## Out of scope

Proxying the console or the API hosts, Cloudflare-specific headers other than `X-Forwarded-For` unless needed (say if `CF-Connecting-IP` is better and why).

## Verification

Only `make check`. Never run `make e2e`, env-up, box, upgrade or rebuild suites, and never take `/home/marcodellemarche/sibilla/.cache/env.lock`: another run holds the environment. Branch `task/081-trusted-proxies`, small commits, plain imperative subjects, no trailers.

## Report

What was done, the pinned ranges and their source, the exact upgrade command for an existing install behind Cloudflare, `make check` result.

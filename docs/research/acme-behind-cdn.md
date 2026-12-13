# A first Let's Encrypt certificate through Cloudflare's proxy

Checked on 2026-12-13 for task 084, against Traefik v3.7.15 (the image of the Traefik chart 41.6.1 that k3s v1.37.2+k3s1 ships), cert-manager v1.21.3 and Cloudflare's documentation as published that day.

## Why the first certificate failed

With the record proxied and the zone in Full (strict), the HTTP-01 challenge stayed at `wrong status code '526', expected '200'`, and renewals passed. The chain:

1. Let's Encrypt asks `http://<host>/.well-known/acme-challenge/<token>`.
2. Cloudflare forwards it to the origin over HTTP. Full (strict) "does everything in Full mode" with stricter origin certificates ([Full (strict)](https://developers.cloudflare.com/ssl/origin-configuration/ssl-modes/full-strict/)), and Full "makes connections to the origin using the scheme requested by the visitor. If your visitor uses `http`, then Cloudflare connects to the origin using plaintext HTTP and vice versa" ([Full](https://developers.cloudflare.com/ssl/origin-configuration/ssl-modes/full/)). Only Strict (SSL-Only Origin Pull), an Enterprise mode, connects over HTTPS "regardless of the scheme requested by the visitor" ([SSL-Only Origin Pull](https://developers.cloudflare.com/ssl/origin-configuration/ssl-modes/ssl-only-origin-pull/)).
3. Traefik's entrypoint redirect answers a permanent redirect to HTTPS, before any Ingress (below).
4. Let's Encrypt follows it: "follows redirects, up to 10 redirects deep", and "when redirected to an HTTPS URL, it does not validate certificates" ([Challenge types](https://letsencrypt.org/docs/challenge-types/)).
5. Cloudflare now connects to the origin over HTTPS and checks its certificate, which has to be unexpired, publicly trusted and name the host, "otherwise, your visitors may experience a 526 error" ([Full (strict)](https://developers.cloudflare.com/ssl/origin-configuration/ssl-modes/full-strict/)). Before the first issuance the origin only has Traefik's default certificate for that host: 526. A renewal passes because the host's certificate is valid by then.

The redirect is a 301 for a GET and a 308 for any other method (`pkg/middlewares/redirect/redirect.go`), which is why a `curl -I` (a HEAD) showed 308.

## Traefik's redirect router

- `entryPoints.<name>.http.redirections.entryPoint.priority` exists, and its default is `math.MaxInt - 1` ([`pkg/config/static/entrypoints.go`](https://github.com/traefik/traefik/blob/v3.7.15/pkg/config/static/entrypoints.go)).
- The redirect is an internal router with rule ``HostRegexp(`^.+$`)`` on that entrypoint and that priority ([`pkg/provider/traefik/internal.go`](https://github.com/traefik/traefik/blob/v3.7.15/pkg/provider/traefik/internal.go)). With `allowACMEByPass` on the entrypoint the rule also leaves out `/.well-known/acme-challenge/`, for every host: a host with no pending challenge would then be served over plain HTTP by its Ingress.
- A user router may not go above `math.MaxInt - 1000`: Traefik refuses it with "the router priority ... exceeds the max user-defined priority" ([`pkg/server/router/router.go`](https://github.com/traefik/traefik/blob/v3.7.15/pkg/server/router/router.go)). So an Ingress cannot beat the default redirect; the redirect has to come down.
- A router without a priority gets the length of its rule. The Ingress annotation `traefik.ingress.kubernetes.io/router.priority` sets it ([`pkg/provider/kubernetes/ingress/annotations.go`](https://github.com/traefik/traefik/blob/v3.7.15/pkg/provider/kubernetes/ingress/annotations.go)).
- An Ingress with no `router.entrypoints` annotation gets a router with no entrypoints, which Traefik attaches to every entrypoint when none is marked `asDefault` ([`cmd/traefik/traefik.go`](https://github.com/traefik/traefik/blob/v3.7.15/cmd/traefik/traefik.go), `getDefaultsEntrypoints`). Every site is on port 80 too; only the redirect's priority keeps it off.
- The chart passes the value as `--entryPoints.web.http.redirections.entryPoint.priority={{ . }}` ([`_podtemplate.tpl`](https://github.com/traefik/traefik-helm-chart/blob/v41.6.1/traefik/templates/_podtemplate.tpl)). `helm template` of that chart printed `priority=100000` for 100000 and `priority=1e+07` for 10000000: Helm reads values as floating point numbers.

## cert-manager's solver Ingress

The HTTP-01 solver Ingress takes the annotations of `http01.ingress.ingressTemplate.metadata.annotations` on the issuer ([`pkg/issuer/acme/http/ingress.go`](https://github.com/cert-manager/cert-manager/blob/v1.21.3/pkg/issuer/acme/http/ingress.go)). Its one path is `/.well-known/acme-challenge/<token>` with `pathType: ImplementationSpecific`, a `PathPrefix` in Traefik.

## Tried

Traefik v3.7.15 in Docker, the redirect on `web` at priority 100000, a router for ``Host(`a.test`) && PathPrefix(`/.well-known/acme-challenge/tok`)`` at 100001, one for ``Host(`a.test`)`` with no priority and one for ``Host(`b.test`)`` at 10000:

```
a.test/.well-known/acme-challenge/tok -> 200
a.test/.well-known/acme-challenge/other -> 301 https://a.test/.well-known/acme-challenge/other
a.test/ -> 301 https://a.test/
b.test/.well-known/acme-challenge/tok -> 301 https://b.test/.well-known/acme-challenge/tok
b.test/x -> 301 https://b.test/x
```

## Cloudflare's Always Use HTTPS

It "redirects all your visitor requests from `http` to `https`, for all subdomains and hosts" ([Always Use HTTPS](https://developers.cloudflare.com/ssl/edge-certificates/additional-options/always-use-https/)). The page names no exception for `/.well-known/acme-challenge/`; its note that it "does not impact certificate validation" is about Cloudflare's own HTTP domain validation, which uses `/.well-known/pki-validation/` ([HTTP DCV](https://developers.cloudflare.com/ssl/edge-certificates/changing-dcv-method/methods/http/)). Not verified on a live zone: with it on, the challenge would be redirected at Cloudflare's edge and fail with 526 as before. The same page says to leave it off and use a [single redirect](https://developers.cloudflare.com/rules/url-forwarding/single-redirects/) when only some requests should go to HTTPS.

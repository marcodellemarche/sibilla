# 0023: Custom domains for sites

Date: 2026-11-27. Status: accepted by the implementer of task 050, for the planner and Marco to review.

## Decision

- **What a domain is.** A host a project's site answers on besides `<ref>.site.<domain>`, such as `app.example.com`. It belongs to one project, and a host belongs to at most one project of the whole platform. A project has at most 5. A host under the platform's own domain, an IP address, a wildcard and anything that is not a DNS name are refused. Domains are rows of the platform database (`site_domains`), written with an audit event and removed in the transaction that marks the project deleted.
- **How the host reaches the sites server.** One Ingress per domain in `sibilla-system`, next to the wildcard `*.site.<domain>` one, pointing at the `sibilla-sites` Service. It is named `sibilla-domain-<20 hex digits of the host's SHA-256>`, carries the labels `sibilla.dev/custom-domain=true` and `sibilla.dev/domain-project=<ref>`, and asks the install's issuer for its certificate with the `cert-manager.io/cluster-issuer` annotation and a `tls` entry whose Secret has the Ingress's own name. The API's account gets a Role in `sibilla-system` for Ingresses and a read of cert-manager's Certificates and Challenges there, and a second ValidatingAdmissionPolicy lets that account write only an Ingress of exactly this shape there.
- **The certificate** is the install's issuer's, through HTTP-01 like a project's (decision 0018). An install whose certificate is the operator's own has no issuer and refuses to add a domain, saying why.
- **In line with the database.** The reconciler lists the domain Ingresses on every pass, creates the missing ones, puts back the ones that differ and deletes the ones no domain wants, including the domains of a project that is deleting. The routes do the same at once after a change, under the same lock, so a new domain does not wait for the next pass.
- **Serving.** `serve-sites` looks a host that is not `<ref>.site.<domain>` up in `site_domains` on every request, so a new domain needs no restart. A host under the platform's domain and an IP address are never looked up.
- **The state** a person sees is cert-manager's: `ready` when the Certificate is Ready, `failed` with its message when the last issuance failed, `waiting` otherwise, with the Challenge's reason when there is one (that is where "no such host" shows up while DNS is not set) or the Certificate's own message.

## Why this shape and not the other

The other shape was an Ingress in the project's namespace with an `ExternalName` Service pointing at `sibilla-sites.sibilla-system`, which keeps everything the API writes inside project namespaces and goes away with the namespace. It needs Traefik's `allowExternalNameServices`, which k3s leaves off: turning it on is a `HelmChartConfig` from the install, for every Ingress in the cluster, and an `ExternalName` can name any host, inside the cluster or outside it. The API would also need to write Services in project namespaces, which it does not today. That is a wider door than the one this decision opens.

An Ingress in `sibilla-system` needs a write where decision 0012 had none, and RBAC cannot narrow a create to a name. The admission policy can: it checks the label, the name prefix, the one host (no `*`, nothing under the platform's domain), the backend (`sibilla-sites` on port 80 only), the Secret (its own name, so cert-manager can never be pointed at `sibilla-tls` or any other Secret of the namespace), the annotations (the issuer, which must be the install's, and the sites' compression) and, on an update or a delete, that the Ingress being changed was a domain's already. The platform's own Ingresses are therefore out of reach, and the e2e suite tries each of these refusals as the API's account.

## Consequences

- Decision 0012 has an update: the API's account writes in `sibilla-system`, for these Ingresses only. Decision 0018's "one more Ingress with the annotation" is what was built, in the platform's namespace rather than the project's.
- Removing a domain removes its Ingress and, by its owner reference, the Certificate cert-manager made for it. The Secret holding the certificate stays in `sibilla-system`: cert-manager does not delete a Secret it issued unless it runs with `--enable-certificate-owner-ref`, which the pinned install does not set and `install.sh --upgrade` does not change. A leftover Secret serves nothing; if the host is added again, to any project, cert-manager finds a valid certificate for it there and should not ask for a new one (not tried against Let's Encrypt). Cleaning them up is in the backlog.
- Each custom domain is one more Let's Encrypt certificate, counted against the 50 a week of its own registered domain (`example.com` for `app.example.com`), not the platform's.
- A domain on a project that is deleting stops being routed at once; its row goes when the project is marked deleted.
- Adding a domain does not touch the project's sign-in addresses: the console says, next to a ready domain, that it has to be added there to sign in from it.
- On an upgrade, `install.sh` applies the manifests without pruning, so the domain Ingresses are untouched, and the reconciler of the new API puts back anything missing.

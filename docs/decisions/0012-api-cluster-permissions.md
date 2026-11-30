# 0012: The platform's permissions in the cluster

Date: 2026-11-19. Status: accepted by the planner.

## Decision

The API's ServiceAccount gets three layers of permission:

1. Cluster-wide, the ClusterRole `sibilla-engine`: create, read and delete namespaces (project namespaces are its own), create and delete RoleBindings, and `bind` limited by `resourceNames` to `sibilla-project`.
2. Inside one project namespace, the ClusterRole `sibilla-project`: the Helm release records (secrets), the pods and Jobs the readiness rule reads, the project's Ingress and the operator's custom resources the project chart creates. It is bound nowhere by the manifest; the engine creates a RoleBinding in each project namespace at the moment it creates that namespace.
3. A ValidatingAdmissionPolicy on top: requests by the ServiceAccount that create or delete a RoleBinding, or delete a namespace, in a namespace without the label `sibilla.dev/project=true` are denied. The engine puts that label on every namespace it creates, and has no `patch` on namespaces, so it cannot label its way into another one. Other users are not matched.

## Why

RBAC alone cannot scope "every namespace" grants: with cluster-wide RoleBinding creation the account could bind `sibilla-project` to itself in `sibilla-system` and read the platform database's password (proven on the round-2 environment), and with cluster-wide namespace deletion it could delete `supabase-operator` (also proven, via a server dry-run). The admission policy asks something RBAC never knows: whether the target namespace is one of ours.

## Consequences

- The engine labels project namespaces at creation; a namespace created without the label by mistake is unreachable for projects until someone recreates it.
- Deleting a stale project namespace by hand still works: an admin is not matched by the policy.
- The account cannot read any secret outside project namespaces; project secrets (generated keys, database passwords) are readable by the API, which is the intended behavior: the Management API serves `link` and `cli/login-role` from them.
- The policy is part of `deploy/dev/platform.yaml`, so every environment gets it; a cluster without it fails `make platform-smoke` on the two negative steps.

## Update, task 020: the API's reach into a project's database

`cli/login-role` needs a Postgres superuser inside every project's database, and that is a new kind of reach: until now the API read a project's secrets and called its Services, it never authenticated to its database as an administrator. The permission comes from the same Secret the API already reads (`<fullname>-postgres-auth`), whose password is shared by `postgres` and `supabase_admin`; no new cluster permission is needed, and the admission policy is unchanged.

The reach is still only inside project namespaces, which is where the account already could read secrets. What changes is what it can do once there: mint a role that is a member of `postgres` for five minutes, so anyone holding a platform token for the project's organization can write to that project's database for those five minutes. That is the model the hosted platform has and what `db push` needs; it is a deliberate consequence of this decision, not an oversight. It is why the route is behind the organization membership check and every mint is audited.

## Update, task 030: ConfigMaps in project namespaces

Serving deployed functions put one ConfigMap in every project namespace: the main service the Edge Runtime runs (`sibilla-functions-main`, written once at project creation and re-applied on a reinstall so an engine upgrade ships its current file). `sibilla-project` therefore gained `configmaps` with `create, get, list, watch, update, patch`, inside the same project namespaces the role already covers; nothing is bound cluster-wide and the admission policy is unchanged. The permissions a sync token grants never touch the Kubernetes API: the sidecar reads only its own project through the platform API's internal route.

## Update, task 050: custom domains in `sibilla-system`

A site's custom domain is one Ingress in `sibilla-system` (decision 0023), so the account now writes in the platform's own namespace, which this decision kept it out of. It is a Role there, `sibilla-domains`, bound to the account by the manifest: Ingresses (`create, get, list, watch, update, delete`), and a read of cert-manager's Certificates and ACME Challenges. RBAC cannot narrow a create to a name, so a second ValidatingAdmissionPolicy, `sibilla-engine-domains-only`, matches the account's Ingress writes in `sibilla-system` and lets through only a domain's own shape: the label `sibilla.dev/custom-domain=true` (on the Ingress before an update or a delete too), a name starting `sibilla-domain-`, one host outside the platform's domain and with no `*`, `sibilla-sites` on port 80 as the only backend, a `tls` entry for that host whose Secret has the Ingress's name, and no annotation but the install's issuer and the sites' compression. The platform's Ingresses and its Secrets therefore stay out of reach, and the account still reads no Secret outside project namespaces.

## Update, task 063: the sites' own Ingresses

Every live project's site has one Ingress in `sibilla-system` (decision 0026), written by the same account through the same Role, which needed nothing new. The same policy, `sibilla-engine-domains-only`, now lets through a second shape and nothing more: the label `sibilla.dev/project-site=true` (on the Ingress before an update too) without the custom domain's, the name `sibilla-site-` followed by 20 lower case letters, the label `sibilla.dev/site-project` equal to that ref, one host that is exactly `<ref>.site.<domain>` for that ref, `sibilla-sites` on port 80 as the only backend, and, with an issuer, a `tls` entry for that host whose Secret has the Ingress's name and the install's issuer as an annotation; without one, neither. The sites' compression is the only other annotation.

A project with no backend (decision 0026) has its API host, `<ref>.<domain>`, on the same site Ingress, so the sites server answers it. The site shape now allows a second rule after the first and nothing more: exactly `<ref>.<domain>` for the same ref, with the same backend, and the `tls` entry naming exactly the rules' hosts. No Role changed. The policy cannot see a project's status, so the account could put that host on the site of a project that has a backend, where it would share the host with the project's own Ingress; the API writes it only for a row in `no_backend` (and, since task 071, `removing_backend`).

## Update, task 067: a backend added later

A backend added to a project that had none takes its API host from the site's Ingress once its own Ingress has a certificate. To know that, the `sibilla-project` role, bound in each project namespace, reads cert-manager's Certificates there (`get` only). Nothing else changed.

## Update, task 071: the fence of a backend being removed

Before the final copy of a backend being removed, the engine cuts its stack off with a NetworkPolicy in the project's namespace (`spec/projects.md`, The fence). `sibilla-project` therefore gained `networkpolicies` with `get, create, update, delete`, in the project namespaces it is bound in and nowhere else. A NetworkPolicy can only take connections away from the pods it selects, and only in its own namespace, so the account cannot open anything with it; at worst it can cut a project off, which deleting the project could already do. The fence's check pod runs the project's Postgres image, which the pod policy already allows. The site Ingress's shape and its policy are unchanged: it names the API host of a project in `removing_backend` too, which the policy already lets through.

## Update, task 072: apps

An app (decision 0027) runs in a namespace of its own, `sibilla-app-<ref>`, so the account gets a fourth layer, the same shape as the second. The ClusterRole `sibilla-app` is bound by the engine in each app namespace it creates: the app's Deployment, Service, Secrets and NetworkPolicy (`get, create, update, patch, delete`), and `get, list, watch` on pods and `get` on their logs. It makes no pod itself: the Deployment controller does, and Pod Security checks the pod then. `sibilla-engine` gains `bind` on `sibilla-app` and `get, list` on nodes, cluster-wide and read only: the app's fence blocks the nodes' own addresses.

`sibilla-engine-projects-only` now matches namespace creation too. A RoleBinding or a namespace delete by the account is allowed in a namespace labelled `sibilla.dev/project=true` or `sibilla.dev/app=true`; a RoleBinding binds `sibilla-project` in the first and `sibilla-app` in the second. A namespace the account creates with the app label is named `sibilla-app-` and 20 lower case letters, has no project label, and enforces the `restricted` Pod Security standard at a pinned version; the account still has no `patch` on namespaces, so that label cannot come later. A new policy, `sibilla-engine-apps-only`, matches the account's Services and Deployments in app namespaces: a Service is ClusterIP with no external address, a Deployment runs one replica of a pod with no service account token, no other service account, no volume, no init container, no host namespace or host port, nothing privileged and no privilege escalation. The account reads no Secret outside project and app namespaces, and an app namespace holds only the app's own.

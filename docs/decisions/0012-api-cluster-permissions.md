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

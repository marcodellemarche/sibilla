# Apps

A project's site served by a container image its owner built (decision 0027): what a client and an operator see. The image is built and pushed outside the install; a deploy names it, the platform pins it by digest, runs it in a namespace of its own and sends the site's host and custom domains to it. A deploy of files and a deploy of an image share one history and one live pointer: `spec/sites.md`.

## What an image must do

- Run as a numeric user that is not root: `USER 65532` or `USER 1000:1000`. A `USER` that is a name, or none, does not start: the deploy fails with "the container could not start: container has runAsNonRoot and image has non-numeric user". The platform never picks a user for the image.
- Listen on `0.0.0.0:<port>`, the port the deploy names (3000 by default). `PORT` is set to that port. The readiness check is a TCP connection to it, every 2 seconds.
- Need no privilege: no capability, no privilege escalation, no host path, no service account. The default seccomp profile applies. The filesystem is the container's own and is lost when the pod is replaced.
- Fit in its memory, which is both its request and its limit. CPU has a small request (50m) and no limit.

## Routes

Every route is behind the access token and the organization check of `spec/projects.md`: another organization's project and an unknown ref are 404, a project that is `deleting` or `deleted` is 409. A project with no backend can have an app.

| Route | Answer |
|---|---|
| `POST /platform/projects/{ref}/site/deploys` | with `Content-Type: application/json` and `{"image", "port", "memory_mib"}`: 202 with the deploy, `"state": "pending"` |
| `GET /platform/projects/{ref}/site/deploys/{number}` | 200 with the deploy, its `kind`, `image`, `state` and `reason` |
| `GET /platform/projects/{ref}/app/env` | 200 `{"variables": [{"name", "updated_at"}]}`, never a value |
| `PUT /platform/projects/{ref}/app/env` | `{"set": {"NAME": "value"}, "unset": ["NAME"]}`; 200 with the list as GET answers it |
| `GET /platform/projects/{ref}/app/registry` | 200 `{"registry", "username", "updated_at"}`, never the password; 404 for none |
| `PUT /platform/projects/{ref}/app/registry` | `{"registry", "username", "password"}`; 200 as GET answers it |
| `DELETE /platform/projects/{ref}/app/registry` | 204; 404 for none |
| `GET /platform/projects/{ref}/app/logs?tail=200&previous=false` | 200, plain text: the last `tail` lines (1 to 1000) of the app's container, or of its run before the last restart with `previous=true`; 404 while no app runs |

`image` is any reference: `ghcr.io/me/app:1.4`, `me/app` (Docker Hub, `latest`), `registry.example.com:5000/app@sha256:...`. A tag is asked of its registry at deploy time and the digest it answers is stored: the app runs that image even if the tag moves. A reference that does not resolve is 400 with the registry's reason ("MANIFEST_UNKNOWN", "UNAUTHORIZED"). A reference by digest is stored as it is, without asking the registry. The registry is dialled only on a public address: a tag on a registry inside the server's network is 400 ("the registry's address 10.0.0.5 is not public: name the image by digest instead"), and its image deploys by digest.

`port` is 1 to 65535, 3000 by default. `memory_mib` is 64 to the install's `max_app_memory` (2048 by default, `install.md`), 512 by default; above the limit it is 400. An unknown field is 400.

A deploy answers `{"number", "created_at", "created_by", "files", "bytes", "live", "kind", "image", "digest", "port", "memory_mib", "state", "reason"}`. For a deploy of files `kind` is `files`, `image`, `digest`, `port` and `memory_mib` are null and `state` is `ready`. For an image `files` and `bytes` are 0. `GET /platform/projects/{ref}/site` carries `"pending"`, the number of the image deploy on its way to live, or null.

Variable names are shell names: a letter or `_`, then letters, digits and `_`, up to 256. `PORT` is the platform's. The names and values of one app together hold at most 64 KiB. A name both set and unset is 400, and a refused change changes nothing. A change rewrites the app's Secret and replaces its pod, which starts with the new values.

The pull credentials are for one registry host. They are sent when a tag on that host is resolved and given to the kubelet as an image pull Secret; an image on another registry is pulled anonymously.

## States

A deploy of an image is `pending` from the moment it is stored. The live pointer does not move: whatever was live keeps serving.

| From | To | When |
|---|---|---|
| `pending` | `ready` | the pod of this deploy passes its readiness check: in one transaction the deploy becomes the live one |
| `pending` | `failed` | the image cannot be pulled, the container cannot start (a user that is a name, root), the app keeps crashing (with its last 20 lines), the cluster refuses the pod, or it is not ready 5 minutes after the deploy; the reason is on the deploy |
| `pending` | `failed` | another deploy or a rollback is made before it was ready: "deploy 5 replaced it before it was ready" |

A rollback to a deploy of files makes it live at once and removes the app. A rollback to an image deploy, `ready` or `failed`, makes it `pending` again: the image runs again and goes live once ready (202). A rollback without a number goes to the highest `ready` deploy below the live one.

## The app's namespace

`sibilla-app-<ref>`, labelled `sibilla.dev/app=true` and `pod-security.kubernetes.io/enforce=restricted` at the pinned Kubernetes version. It holds one Deployment `app` (one replica, the image by digest, surged so the old pod serves until the new one is ready), one ClusterIP Service `app` on port 80 that maps to the pod's named port, one Secret `app-env` of the variables, one image pull Secret `app-registry` while the project has credentials, and the NetworkPolicy `sibilla-app-fence`. The reconciler applies them every 5 seconds with a server-side apply, so a change made by hand is put back and a deleted object comes back.

The namespace has nothing to do with the backend's: adding or removing a backend never touches it. It goes when the live deploy is files again with nothing pending, and when the project is deleted. An upgrade of the install leaves it running: the API applies the same objects, which writes nothing.

## The fence

The NetworkPolicy selects every pod of the namespace.

| Direction | Allowed |
|---|---|
| In | the `sibilla-sites` pods of `sibilla-system`, on the app's port. Nothing else, no other app and no project |
| Out | DNS: the `kube-dns` pods, port 53 UDP and TCP |
| Out | Traefik: its pods in `kube-system` on the ports named `web` and `websecure`, and the ServiceLB pods in front of it on 80 and 443 |
| Out | any address but `10.0.0.0/8`, `100.64.0.0/10`, `127.0.0.0/8`, `169.254.0.0/16` (the cloud metadata address included), `172.16.0.0/12`, `192.168.0.0/16`, and a node's address or pod range that is public; IPv6 the same, written only when a node has a public IPv6 address |

The pod and Service ranges of k3s are inside `10.0.0.0/8`, so the platform database, the API and every project's Services are out of reach. The app reaches its own project's API through its public address, like any client: the address resolves to the server, k3s translates it to Traefik's pod before the policy is checked, and Traefik's pod is allowed on its HTTP ports. An install whose public address is not on the server itself (a cloud that maps it in front, without hairpin) reaches it only if that network sends it back.

## Permissions

The API's account binds the ClusterRole `sibilla-app` in each app namespace it creates: the Deployment, the Service, the Secrets and the NetworkPolicy, and reads of pods and their logs; it makes no pod itself. The admission policies (decision 0012, update of task 072) keep its namespace writes, its RoleBindings and its deletes to namespaces labelled `sibilla.dev/app=true`, require such a namespace to enforce `restricted`, keep the Service a ClusterIP one and the Deployment to one replica of a pod with no token, no volume and nothing of the host's. Pod Security holds the rest of the pod.

## The proxy

`sibilla-sites` sends every request for a host whose live deploy is an image (`<ref>.site.<domain>` and the custom domains) to `http://app.sibilla-app-<ref>.svc:80`: any method and body, the answer streamed as it comes with no buffering, WebSocket upgrades, the original `Host`, and `X-Forwarded-For`, `X-Forwarded-Proto`, `X-Forwarded-Host` as Traefik set them, this hop added to `X-Forwarded-For`. `X-Forwarded-For` starts at the client as `internal/clientaddr` reads it: behind a proxy named with `--trusted-proxies`, whatever the visitor sent the proxy is left out, so its first address is the visitor's. The app's status and headers pass through. An app that does not answer is a 502 page with `Cache-Control: no-store`. The sites server reads the live deploy's kind from the database on each request, with its read-only session and no Kubernetes account. Traefik's compression stays in front, as for files.

## Audit

`site.deployed` carries `kind: "image"`, the image as named, its digest, the port and the memory. `app.env_changed` carries the names set and unset, never a value. `app.registry_changed` carries the registry and the user, or `removed`.

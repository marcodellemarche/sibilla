# Studio spike: the stock Studio of each project, behind our console

Run on 2026-11-18 with k3d v5.9.0, `rancher/k3s:v1.37.2-k3s1`, operator and project charts `0.8.4`, Studio `supabase/studio:2026.11.02-sha-a05e7ec`, Playwright `1.65.1` with its Chromium 159, Go 1.27.3, Node 24.22.2.

Result: it works. Two projects, one console, one Studio per project on a host of its own. Each Studio opens from the console with no basic auth prompt, shows only its own project's data, and runs SQL. The path-prefix variant (question 2) does not work, and the reason is in Studio itself, not in the proxy.

## Criteria (final run)

- `PASS A bob`: both Studios open from the console with no basic auth prompt, each table editor lists only its own marker table, and the SQL editor of each returns 42 for `select 6 * 7`.
- `PASS B alice`: project A's Studio works as for bob, `sibilla-b` is not in her project list, and every request to `sibilla-b`'s Studio host gets 403 from the console proxy, including the Studio API paths `/api/platform/profile`, `/api/platform/projects/default/database/tables` and `/rest/v1/...`.
- `PASS C no leak`: no response that reached the browser carried the basic auth credentials or a `WWW-Authenticate` header, and every request went to the console or a Studio host.
- `PASS D path prefix`: the path-prefix variant fails, which is a valid result, and the section on question 2 says what breaks.
- `PASS E cleanup`: no container, volume or network named `sibilla-spike-engine` left, no console or port-forward process left, and `fs.inotify.max_user_instances` back to 128.
- `Result: all criteria passed (path prefix: fails)`.

The run: both projects ready 68 seconds after the operator, marker migrations applied, port-forwards on 18001 and 18002, the console on `console.sibilla.localhost:18080`.

## The three questions

### 1. One host per project, through a proxy of ours: yes

`studio-sibilla-a.sibilla.localhost:18080` and `studio-sibilla-b.sibilla.localhost:18080` each serve that project's Studio. The console proxy checks the session cookie, decides whether this user may see this project, adds `Authorization: Basic <user:pass>` from the project's `envoy-auth` secret, and forwards to that project's Envoy. Envoy strips the header again before Studio sees it. The browser never gets the password, and never sees a basic auth prompt: nothing it receives carries `WWW-Authenticate`.

Everything Studio needed worked without touching the image:

- The page and its assets load, `/project/default` resolves, the table editor lists the project's tables, and the SQL editor runs a query and shows its result.
- Studio talks to its own host for everything the spike exercised: the app, `/_next/*`, `/api/*`, `/monaco-editor/*`, `/img/*`. No request went to another host (see "Hosts the browser contacted").
- Studio's own database calls go to postgres-meta from inside the cluster (`STUDIO_PG_META_URL` points at the meta Service), so they never pass through the console at all.

### 2. Under a path of the console host: no, and Studio is the reason

`console.sibilla.localhost:18080/projects/<ref>/studio/` reaches Studio, and the console proxy does its part, but the Studio that comes back cannot stay under that path:

1. Studio answers `GET /projects/sibilla-a/studio/` with `307` and `Location: /project/default`. The redirect is absolute from the root and drops the prefix.
2. The browser follows it to `console.sibilla.localhost:18080/project/default`, which is not a project path any more, so the console answers `404 page not found`.

Nothing in the console can fix that without rewriting Studio's redirects, and the same would happen on every internal navigation Studio does with `router.replace('/project/<ref>/...')`. Next.js has a `basePath` setting for exactly this, but it is inlined at build time, so serving Studio under a path means building our own image. That is the same reason decision 0003 rejects platform mode.

There is a second problem behind the first: even with the redirects rewritten, Studio's browser code calls `/api/...` with absolute paths, and its static assets are referenced from the root, so every one of those would need the prefix too.

### 3. Anything else Studio calls, and anything that needs the basic auth header in the browser

No. Two things are worth writing down:

- **The browser only talks to its own host.** Across the three browser runs the only hosts contacted were the console host and the two Studio hosts. No CDN, no font host, no telemetry endpoint. Studio's `GOTRUE_SITE_URL` and `SUPABASE_PUBLIC_URL` do not pull the page anywhere else.
- **Nothing in the browser needs the basic auth header.** It is added by the console, and Envoy removes it before Studio. A Studio API path with the session cookie but no basic auth gets the page, not a 401, which is what we want.

## Facts in the brief that were wrong or incomplete

- "Envoy routes `/` to the project's Studio, behind HTTP basic auth (`DASHBOARD_BASIC_AUTH`). Envoy strips the `authorization` header before forwarding to Studio." Correct, and confirmed: `request_headers_to_remove: [authorization]` on the `/` route, and `lds.tmpl` disables the basic auth filter per route only for `/mcp` and `/api/mcp`.
- "The user and password are in the secret `<fullname>-envoy-auth` (`username`, `password`)." Correct. The username is always `supabase`; the password is 32 random alphanumeric characters.
- "`/mcp` and `/api/mcp` are denied by default." Correct: the route exists and an RBAC rule denies all. `/mcp` is not usable without editing the operator's config, which this spike did not need.
- "Studio's own settings come from the chart's `studio.config` (`DEFAULT_ORGANIZATION_NAME`, `DEFAULT_PROJECT_NAME`)." Correct. The page shows "Default Project" and "Default Organization".
- "Self-hosted Studio shows one organization and one project, `default`." Correct, but the project page is at `/project/default`, not `/`. A request for `/` is a `307` to `/project/default`, and that redirect is what breaks question 2.
- The brief says `<anything>.sibilla.localhost` resolves to `127.0.0.1` on the host. On this machine it resolves to **both `127.0.0.1` and `::1`**, and the browser picks one. The console has to listen on both loopback addresses or half the requests fail with `ERR_CONNECTION_REFUSED`.
- `kubectl port-forward` here listened on `[::1]` only, while `lib.sh`'s `forward_envoy` waits on `127.0.0.1`. The spike asks for `--address 127.0.0.1` explicitly. This is a script detail, not a finding about the operator.
- Studio's health check and its page are served from `/project/default`; the `/api/platform/profile` probe the operator uses returns 200 without any session, so a plain HTTP check of `/` is not a readiness check. The spike waits for the page instead.

## What broke, and what it cost

- **The path-prefix variant** (question 2), for the reason above. Left failing, recorded here.
- **Chromium on a nix host.** The downloaded Playwright Chromium is a dynamically linked build, and on this machine `LD_LIBRARY_PATH` points at a different libc; the browser dies at launch with `symbol lookup error: ... librt.so.1: undefined symbol: __pointer_chk_guard, version GLIBC_PRIVATE`. `verify.sh` runs the browser with `env -u LD_LIBRARY_PATH`, which is enough. A machine without nix does not need it.
- **The session cookie has to be set for a parent domain, which is not what Sibilla can do.** The console and the Studio hosts are separate hosts, so a cookie set by the console on `127.0.0.1` never reaches `studio-<ref>.sibilla.localhost`. The spike puts the console on `console.sibilla.localhost` and sets the cookie for `sibilla.localhost`. That works here, but it puts the console session on the same parent domain as the tenant hosts, and a tenant's Edge Function would then be handed it: see point 8 under "What the console must do".
- **A leftover process can silently serve a run.** One run passed the wrong console to the browser because an older one still held the port. `verify.sh` now refuses to start if something already answers on the console address.
- Studio cancels in-flight requests when it navigates, so the console logs a few `502` lines with `context canceled`. They are the browser closing the connection, not a failure; no check depends on them.

## What the console must do

1. **One host per project's Studio**, under a domain the console's cookie covers: `studio-<ref>.<domain>`.
2. **Route by `Host`**, not by path. A request whose `Host` is a Studio host goes to that project's proxy; everything else is the console. The port is not part of the match.
3. **Check the session on every request**, including the page, the assets and every `/api/*` path, and answer `403` (not a redirect, not a login page) for a project the user may not see. A redirect would tell the browser the project exists.
4. **Add the basic auth header itself**, from the project's `envoy-auth` secret. The browser never sees it; it must also never see `WWW-Authenticate`, or it will show its own prompt.
5. **Never proxy a Studio request to the wrong project.** The upstream is per project, and the console must keep it that way; a single shared upstream would let one project's Studio read another's.
6. **Listen on every loopback address the hostname resolves to**, or the browser's choice of `127.0.0.1` and `::1` will break half the requests.
7. Do not plan on a path prefix. If we ever want Studio under a path, it means building our own Studio image, which decision 0003 rules out.
8. **Do not scope the session cookie to a parent domain shared with tenant hosts.** The spike sets it on `sibilla.localhost` so that `console.sibilla.localhost` and `studio-<ref>.sibilla.localhost` share one session, and the browser then sends it to every host under that domain. In Sibilla a tenant host is `<ref>.<host>`, and it runs tenant code: an Edge Function served there would receive the console session cookie of anyone who opens it. The real console must keep its session off the tenant domain: Studio hosts on a domain of their own, or a host-only cookie set on each Studio host through a one-time token handed out by the console.

## Hosts the browser contacted

From the three browser runs in the final run, every host contacted, by run:

| Run | Hosts |
|---|---|
| bob, one host per Studio | `console.sibilla.localhost:18080`, `studio-sibilla-a.sibilla.localhost:18080`, `studio-sibilla-b.sibilla.localhost:18080` |
| alice, one host per Studio | `console.sibilla.localhost:18080`, `studio-sibilla-a.sibilla.localhost:18080` |
| bob, path prefix | `console.sibilla.localhost:18080` |

No other host was contacted in any run.

## What worked

- The stock Studio image, unmodified, serves a complete project page behind the operator's Envoy, with our proxy in front and our own session in place of the basic auth prompt.
- The table editor lists the tables of the project the Studio belongs to and nothing of the other project: the table list holds `["spike_marker_sibilla_a"]` in A and `["spike_marker_sibilla_b"]` in B, read from the name cell of each row that has a "View columns" button.
- The SQL editor runs a query whose answer cannot appear in its own text, `select 6 * 7 as spike_answer;`, and the results grid holds `["spike_answer", "42"]`. The grid is a `react-data-grid`, so the check reads its cells, not the page text. This goes through Studio's `/api/platform/pg-meta/default/query`, which talks to postgres-meta from the cluster.
- Both checks can fail. Run with `select * from no_such_table_xyz;` the SQL check reports `results grid cells []` and fails; run asking A for B's marker table the table check fails and names the table it found instead. The spike does not run these negative cases itself, because they need a cluster and a console that are already up; they were run by hand against a kept cluster.
- The operator's `Migration` resource applies a marker table per project, as in the engine spike.
- One console process proxies both projects, with two port-forwards behind it, and `bob` and `alice` see different projects.

## How to run it

```sh
bash spikes/studio/verify.sh
```

It needs Docker, `kubectl`, `helm`, `curl`, Go, Node and network access to GitHub, npm, the Playwright browser download and the container registries. The first run downloads Playwright and its Chromium into `spikes/studio/.playwright` and `spikes/studio/node_modules`, both gitignored. `SIBILLA_SPIKE_KEEP=1` keeps the cluster and the console; `SIBILLA_SPIKE_LOG=<file>` keeps the browser and console logs next to it.

A full run takes about 15 minutes with the images cached, most of it importing them into the node and waiting for both projects.

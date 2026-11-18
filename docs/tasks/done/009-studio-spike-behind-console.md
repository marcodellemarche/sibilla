# 009: Studio spike: the stock Studio of each project, opened from the console, already signed in

## Goal

Find out whether the unmodified Studio image of each project can be opened from Sibilla's console, already authenticated and on the right project, with nothing but a proxy of ours in front. When this is done, `spikes/studio/verify.sh` runs two projects, a stand-in console, and a headless browser that opens each project's Studio through it and uses it, and reports per criterion.

This is a spike. A clear "it does not work, and here is exactly why" is a valid result.

## Context

The engine is k3s with the community operator (`docs/decisions/0008-engine-k3s-with-community-operator.md`). Read `spikes/engine/FINDINGS.md` and reuse `spikes/engine/lib.sh` (source it from `spikes/studio/`; do not copy it) for the cluster, image preloading, the inotify limit and cleanup. Use operator and project charts `0.8.4` and `spikes/engine/values-project.yaml`.

What the operator gives, from `internal/assets/envoy/lds.tmpl` at tag `v0.8.4` of `supabase-community/supabase-kubernetes`, not yet run by us:

- Each project's Envoy (port 8000, `svc/<fullname>-envoy`) routes `/` to the project's Studio, behind HTTP basic auth (`DASHBOARD_BASIC_AUTH`). The user and password are in the secret `<fullname>-envoy-auth` (`username`, `password`). Envoy strips the `authorization` header before forwarding to Studio.
- `/mcp` and `/api/mcp` are denied by default.
- Studio's own settings come from the chart's `studio.config` (`DEFAULT_ORGANIZATION_NAME`, `DEFAULT_PROJECT_NAME`). Self-hosted Studio shows one organization and one project, `default`.

What Sibilla wants (`docs/decisions/0003-own-console-and-stock-studio-per-project.md`): our console lists the projects a user may see, and opening one shows that project's stock Studio with no second login. The user never sees the basic auth password.

Questions to answer:

1. Can Studio be served on a host of its own per project (for example `studio-<ref>.sibilla.localhost`), through a proxy of ours that checks the console session and adds the basic auth header? This is the expected design.
2. Can it instead be served under a path of the console host (for example `console.sibilla.localhost/projects/<ref>/studio/`) without changing the image? Report what breaks if not.
3. Does anything in Studio call a host other than the one it was opened on, and does anything need the basic auth header to reach the browser?

Browser: Playwright `1.65.1` with its Chromium, installed into a temporary directory with npm (`npx playwright install chromium` with `PLAYWRIGHT_BROWSERS_PATH` pointing into a gitignored cache under `spikes/studio/`), nothing committed. Node 24 is installed. `<anything>.sibilla.localhost` resolves to `127.0.0.1` on the host; Chromium resolves `*.localhost` to loopback by itself.

## Scope

Everything goes under `spikes/studio/`.

1. `console/`: a Go program, standard library only, standing in for the console. A login form with two hard-coded users: `alice` may see project A only, `bob` both. A session cookie. A page listing the user's projects with a link to each project's Studio. A reverse proxy for the Studio hosts that refuses a request without a session allowed to see that project (403), and otherwise forwards it to the project's Envoy (through `kubectl port-forward`, one per project) with the `Authorization: Basic` header added. The basic auth credentials come from each project's `envoy-auth` secret, read by `verify.sh` and passed to the console; never sent to the browser.
2. `browser.mjs`: a Playwright script that, for a given user, logs in to the console, opens each Studio link, waits for Studio to load, opens the table editor and checks that a table created by a migration in that project (named after the project) is listed, runs `select 1` in the SQL editor and checks the result, and records every request the page makes (host, path, status). It prints one line per check and exits non-zero on any failure.
3. `verify.sh`: two projects (`sibilla-a`, `sibilla-b`), each with its own marker table applied through the operator's `Migration` resource as in `spikes/engine/`; starts the port-forwards and the console on `127.0.0.1:18080`; runs `browser.mjs` as `alice` and as `bob`; runs the path-prefix attempt (question 2); removes everything on exit, also on failure; prints one `PASS`, `FAIL` or `SKIP` line per criterion and exits non-zero if any failed.
4. `FINDINGS.md`: what worked, what did not, every fact above that was wrong, the answers to the three questions, and what the console must do.

## Out of scope

- A real console, real users, a real session store.
- TLS. Plain HTTP on localhost is fine here.
- The Studio AI assistant, `/mcp`, logs (Logflare is off).
- Changing the operator, the charts or any image. Needing it is a finding.
- Any file outside `spikes/studio/`.

## Acceptance criteria

- [ ] `verify.sh` runs from a clean checkout with only Docker, `kubectl`, `helm`, `curl`, Go, Node and network access to GitHub, npm, the Playwright browser download and the container registries.
- [ ] Criterion A: as `bob`, both Studios open from the console with no basic auth prompt, each shows its own project's marker table and not the other's, and `select 1` returns 1 in each.
- [ ] Criterion B: as `alice`, project A's Studio works as in A, and every request to project B's Studio host gets 403 from the console proxy, including a direct request with alice's cookie to a Studio API path.
- [ ] Criterion C: no response that reaches the browser contains the basic auth credentials or a `WWW-Authenticate` header, and the browser made no request to a host other than the console and the Studio hosts. List any other host it tried.
- [ ] Criterion D: the path-prefix variant (question 2) either works with the same checks as A, or fails and `FINDINGS.md` says exactly what breaks. Passes either way once that is recorded; prints which.
- [ ] Nothing the script created is left behind, pass or fail: no container, volume or network named `sibilla-spike-engine`, no stray port-forward or console process, and the inotify limit back to its original value.
- [ ] No secrets, kubeconfig, browser binaries, `node_modules` or build output committed.
- [ ] `gofmt -l spikes/studio` prints nothing and `go vet ./...` passes in `console/`.

If a criterion cannot be met, do not weaken it or work around it. Leave it failing and explain it in `FINDINGS.md`.

## Verification

```sh
gofmt -l spikes/studio
(cd spikes/studio/console && go vet ./...)
bash spikes/studio/verify.sh
docker ps -a --format '{{.Names}}' | grep sibilla-spike-engine    # prints nothing
cat /proc/sys/fs/inotify/max_user_instances                        # the value it had before
```

A full run takes about 15 minutes with images cached. Commit as soon as `verify.sh` has run end to end once, even with a failing criterion, then keep improving with further commits. Do not explore by hand in a kept cluster when rerunning the script answers the question.

## Report

In your final message: the line for each criterion, the answers to the three questions, every host the browser contacted, and the three most important things in `FINDINGS.md`. Commit your work on the current branch with a short English subject. Do not push.

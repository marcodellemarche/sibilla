# 007: Engine spike, part 2: real clients and an upgrade through the operator

## Goal

Find out whether projects run by the community operator on k3s work for a real app, and whether the operator can move a running project to a newer upstream release without losing data. When this is done, `spikes/engine/verify-clients.sh` creates the cluster, installs operator and project charts at `0.8.3`, exercises the project with supabase-js, upgrades to `0.8.4`, exercises it again, deletes the cluster and reports per criterion.

This is a spike. A clear "it does not work, and here is exactly why" is a valid result.

## Context

Part 1 lives in `spikes/engine/`. Read `FINDINGS.md` first; reuse what `verify.sh` already does (k3d download and check, image preloading, the inotify limit with its `HOST CHANGE` notice and restore, cleanup). Move shared steps into a `lib.sh` sourced by both scripts rather than copying them. `verify.sh` must keep passing its criteria exactly as now (B still fails, as documented).

What part 1 established, in short:

- Charts from `https://supabase-community.github.io/supabase-kubernetes`, installed with `helm install --repo`. With release name `<ns>` the fullname is `<ns>-supabase-project`. The operator generates the secrets: `<fullname>-jwt` holds `publishable-key`, `secret-key`, `anon-key`, `service-key`, `jwt-secret` and more; `<fullname>-postgres-auth` holds `password`.
- `Project` readiness is `status.conditions[type=Ready].status`.
- Envoy on port 8000 (`svc/<fullname>-envoy`) puts key auth in front of `/auth/v1/` and `/rest/v1/`; `GET /rest/v1/` itself is reserved to service-role keys, but table paths work with the publishable key.
- `auth.config` replaces the chart's whole default list; `values-project.yaml` repeats the defaults with `GOTRUE_MAILER_AUTOCONFIRM=true`.
- Envoy needs `fs.inotify.max_user_instances` above the default 128 on this host; `verify.sh` raises it to 512 and restores it. Marco accepted that behaviour.

Releases: operator and both charts exist at `0.8.3` (2026-11-04, targeting `self-hosted/v0.8.3`) and `0.8.4` (2026-11-12, targeting `self-hosted/v0.8.4`). The README says to install matching versions of the two charts. How the operator handles an upgrade (image bumps, upgrade migrations through `Migration` resources, restarts) is part of what you find out: read the operator's release notes and source at those tags and report what it does.

Client: `@supabase/supabase-js` `2.119.0`, run with Node 24 from a temporary directory (`npm install` there, nothing committed). Reach a project through `kubectl port-forward` to its Envoy, with `supabaseUrl` set to the forwarded address and the publishable key.

One project is enough for this task. Use namespace `sibilla-a`.

## Scope

Everything goes under `spikes/engine/`.

1. `lib.sh`: the steps shared with `verify.sh`.
2. A migration, applied through the operator's own mechanism if it has one for user schema (`Migration` resource or the chart's `project.migrations`), otherwise with `psql` inside the Postgres pod; say which in `FINDINGS.md`. It creates a table `notes (id bigint generated always as identity primary key, owner uuid not null default auth.uid(), body text not null)` with row-level security on and policies so a signed-in user can insert and read only their own rows, plus a public storage bucket `spike` if the operator does not create buckets otherwise.
3. `clients.mjs`: a supabase-js script that signs up two users, signs in each, inserts a note as each, reads notes as each and checks it sees only its own, uploads a small file to `spike` and downloads it, and subscribes to Realtime Postgres Changes on `notes` and checks that an insert arrives within 10 seconds. It prints one line per check and exits non-zero on any failure.
4. `verify-clients.sh`: the flow in the goal. Before the upgrade it records the notes and the uploaded file; after the upgrade it checks they are still there, then runs `clients.mjs` again with new users. It records the image tags of every pod before and after, and how long the project was not ready during the upgrade. Removes everything it created on exit, also on failure; prints one `PASS`, `FAIL` or `SKIP` line per criterion; exits non-zero if any failed.
5. `FINDINGS.md`: a part 2 section.

## Out of scope

- Two projects, network policies, memory: part 1 did those.
- Magic link sign-in and a mail catcher: autoconfirm is enough here.
- Studio, Edge Runtime, the console.
- Changing the operator, the charts or any image. Needing it is a finding.
- Any file outside `spikes/engine/`.

## Acceptance criteria

- [ ] `verify-clients.sh` runs from a clean checkout with only Docker, `kubectl`, `helm`, `curl`, Node and network access to GitHub, npm and the container registries.
- [ ] Criterion A: at `0.8.3`, the project reaches ready and the migration is applied.
- [ ] Criterion B: at `0.8.3`, every check in `clients.mjs` passes: sign-up, sign-in, row-level security (each user sees only its own notes), storage upload and download, Realtime insert event.
- [ ] Criterion C: upgrading both charts to `0.8.4` with `helm upgrade` makes the operator move every component to the `0.8.4` images, and the project is ready again within 15 minutes. The script prints the image tags before and after and the time the project was not ready.
- [ ] Criterion D: after the upgrade, the notes and the file written before it are still there, and the users created before it can still sign in.
- [ ] Criterion E: at `0.8.4`, every check in `clients.mjs` passes again with new users.
- [ ] `bash spikes/engine/verify.sh` still behaves as documented in part 1.
- [ ] Nothing the scripts created is left behind, pass or fail: no container, volume or network named `sibilla-spike-engine`, and the inotify limit back to its original value.
- [ ] No secrets, keys, kubeconfig, `node_modules` or downloaded binaries committed.

If a criterion cannot be met, do not weaken it or work around it. Leave it failing and explain it in `FINDINGS.md`.

## Verification

```sh
bash spikes/engine/verify-clients.sh
bash spikes/engine/verify.sh
docker ps -a --format '{{.Names}}' | grep sibilla-spike-engine    # prints nothing
docker volume ls --format '{{.Name}}' | grep sibilla-spike-engine # prints nothing
cat /proc/sys/fs/inotify/max_user_instances                        # the value it had before
```

A full run takes a while (cluster, image import, two installs). Commit as soon as `verify-clients.sh` has run end to end once, even with a failing criterion, then keep improving with further commits. Do not explore by hand in a kept cluster when rerunning the script would answer the question.

## Report

In your final message: the line for each criterion, the image tags before and after, how long the project was not ready during the upgrade, how the operator applies upgrades, and the three most important things added to `FINDINGS.md`. Commit your work on the current branch with a short English subject. Do not push.

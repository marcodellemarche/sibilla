# 048: Upgrading an install

## Goal

`sudo ./install.sh --upgrade` from a newer bundle moves a running install to it, and its projects follow, with their data, their site, their functions and their keys. Tried on the throwaway server (task 047) from the bundle the first real install runs (commit `6b87484`).

## Context

Read `docs/decisions/0022-upgrading-an-install.md` first: it decides the behaviour. Then `docs/install.md`, `scripts/install.sh`, `scripts/manifests.sh`, `scripts/dist.sh`, `scripts/install-test.sh`, `deploy/platform.yaml`, `internal/store/smtp.go` with migration 0007, `cmd/sibilla-api/reconciler.go`, `cmd/sibilla-api/authconfig_routes.go` (`applySettings`), `internal/engine/engine.go` (`ApplySettings`), `internal/engine/edge.go`, `internal/engine/values.go`.

Facts:

- The install record of the first real install has `DOMAIN`, `ADMIN_EMAIL`, `SMTP_*`, `TEST_MAIL`, `TLS` and no version. Its rendered manifests are in `/var/lib/sibilla/manifests`.
- `kubectl apply` from `RollingUpdate` to `Recreate` is refused when the live object has a defaulted `rollingUpdate`: the manifest must set it to `null`.
- An older API ignores migrations it does not know, so it starts on a newer schema.
- The real server is not exactly `6b87484` any more: on 2026-11-26 its `sibilla-api` and `sibilla-console` Deployments were moved by hand (`kubectl set image`) to the images of `bea6a65`, while its record and `/var/lib/sibilla/manifests` still say `6b87484`. An upgrade must not care which image a Deployment runs before it: the manifests it applies decide.
- The functions main service is a ConfigMap mounted by `subPath`: a pod does not see a change until it restarts, and only `Create` writes it today.

## Scope

1. **The generation** (store, engine, API): `platform.generation` in `platform_settings` and `platform_revision`, `platform_applied_revision` on `projects` (migration 0008), moved like the mail generation, whose code it shares where that is natural. The value is the API image's reference plus a digest of what the engine renders projects from (values template, main service, chart checksum, edge runtime pin); the engine computes that digest. The first start on a database with no such row moves every live project. `applySettings` brings a project to every pending revision in one Helm upgrade, and writes the functions ConfigMap before it.
2. **One at a time.** Projects that are behind only by the platform's revision are moved one after the other; a settings change of a person does not wait for them. One that fails is tried again after five minutes and the next one is moved meanwhile. A move never changes the project's status.
3. **`strategy: Recreate`** for `sibilla-api`.
4. **`install.sh --upgrade`**, as decided. `bundle.env` gains the commit's date; the record gains `VERSION` and `BUILT`, written by a fresh install too, and a plain run with the same arguments from another bundle says the command to upgrade instead of "nothing else to do". Any other option next to `--upgrade` is refused. The same bundle again is "already at this version", unless the last upgrade did not finish. An upgrade cut half way (the connection, a reboot) is finished by running it again, and never overwrites the first dump and the manifests kept for going back. Checks before anything changes: root, architecture, the bundle, our own install, the pins of k3s, the operator and cert-manager, the date, free space for the images (three times `images.tar`), no project moving.
5. **The dump**: `pg_dump` inside the `sibilla-db` pod, gzipped, mode 0600 in a 0700 directory, checked to be whole before going on; the last five are kept.
6. **Going back** when a Deployment does not become available: the kept manifests, then a failure that says what was put back, where the dump is and how to see why.
7. **The summary**: the two versions, the projects moved, the ones left with what to look at. A project left is a warning, not a failure.
8. **Tests.** `install-test.sh`: every refusal, the record before and after, the half-way rerun, the old record without a version. Go: the generation (same one is a no-op, a new one moves every live project, a deleted one not), one at a time, the retry that does not hold up the others, the digest changing with each of its four inputs, the ConfigMap written before the upgrade. **`make upgrade-test`** (`scripts/upgrade-test.sh`): the bundle of `6b87484` built from a detached worktree under `.cache/`, the box, that bundle's own `install.sh`; a project with a migration, rows, a signed-up user, a file in Storage, a function with a secret, a deployed site; then this tree's bundle with `--upgrade`. After it, all of it is still there and works: the rows, the user signs in with the same password, the file's bytes, the function's answer with its secret, the site, the same keys, the console's new version, and a new project can be created. A loop asks the site and the project's REST API every second all along and the script reports how many requests failed: none for the site, none for REST. The Postgres pod of the project has the same UID before and after. Then the upgrade again (nothing to do), the old bundle again (refused), and one bundle made to fail (an API image that exits at start), which must leave the previous platform answering.
9. **Docs**: `docs/install.md` (a section, and the two sentences saying it is not possible), `docs/spec/projects.md` if the reconciler's part changes, `docs/architecture/overview.md`, `docs/testing.md`.

## Out of scope

Upgrading k3s, the operator, cert-manager or the project's own service images. Uninstall. Backups. Any change in the console.

## Acceptance criteria

- [ ] Everything in Scope; `make check`, `make check-selftest` and `make upgrade-test` green, `make e2e` green once, counts and times in the report.
- [ ] Deliberate breaks, each caught by a named test: the dump truncated and taken for whole; an older bundle accepted; the kept manifests overwritten by a second run; the generation moved on every API start; two projects moved at once; a failing project holding up the next; the ConfigMap not written; `Recreate` left out.

## Verification

```sh
make check
make check-selftest
env -u LD_LIBRARY_PATH make upgrade-test
env -u LD_LIBRARY_PATH make e2e
make env-down box-down
```

How to work without losing time: wrap every `docker exec`, `docker run` and long command in `timeout`; never read a log that is a symlink to stdout or stderr and never `tail -f`; a background process started inside `$( )` must not keep its stdout, or the substitution never returns; never send a step's errors to /dev/null, and make a script stop at the first step that did nothing it should have. Run the long commands under `systemd-inhibit --what=sleep:idle`, because this machine suspends at night.

Other containers on this machine (`cele-*`, `ctlptl-registry`, `kind-control-plane`) are not yours, and Docker is never pruned. The box and the local environment use the same ports: one at a time. Put logs in `.cache/`, not `/tmp`. Commit as you go, name the files you add, never `git add -A`, short English subjects, no trailers, no push, no `ssh` to any server. One whole `make upgrade-test` and one `make e2e` at the end: the planner reruns both.

## Report

What was done and not, the breaks with the test that caught each, the times, the requests that failed during the upgrade, and the exact commands to upgrade the real server (arm64, domain and arguments as in its record), with what each changes.

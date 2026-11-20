# 026: One install command on a fresh server, tried on a local VM

## Goal

On a fresh Ubuntu 24.04 server (amd64), one command installs the whole platform from a bundle we build: k3s, the operator, the platform database, the API, the console, the router. After it, a project can be created through the API and reached from another machine, and the CLI links it and pushes a migration through the router. A throwaway local VM plays the fresh server, created and destroyed by `make`.

## Context

- Read `AGENTS.md`, `docs/status.md`, `docs/handoff.md` (Things to know: DNS search domains, stale DNS), `docs/testing.md`, `scripts/env.sh` (how the local environment installs everything today: it is the reference for what the install must do), `deploy/dev/platform.yaml`, `deploy/versions.env`, `deploy/*/Dockerfile`, decisions 0008, 0012, 0013, 0014.
- The local environment is k3d with our images in a local registry. A real server has neither: the bundle must carry our three images (API, console, router) as a `docker save` archive the install imports into k3s's containerd. Upstream images are pulled by the server from their registries, as pinned in `deploy/versions.env`.
- k3s on a real host inherits the host's DNS search domains and passes them to pods, which made every in-cluster lookup from Go wait seconds in the local environment. The install must give the kubelet a resolv.conf without the host's search domains (k3s has a `--resolv-conf` option; check it at the pinned version).
- The host for the VM: `/dev/kvm` is usable by the user, there is no `sudo`, there is no QEMU outside nix. Use QEMU from nix at a pinned version, user-mode networking with host ports forwarded to the VM (HTTP, 5432, the Kubernetes API, SSH), a pinned Ubuntu 24.04 cloud image checked by SHA-256, and a cloud-init seed with an SSH key generated per VM under `.cache/`. `xorriso` is on the host. Everything the VM leaves lives under `.cache/` and goes with `make vm-down`.
- The domain is an install parameter, not `sibilla.localhost`. For the VM use a name that resolves to `127.0.0.1` on the host through public DNS, such as `127.0.0.1.sslip.io` (check that `<anything>.127.0.0.1.sslip.io` resolves here), so the install is tried with a domain that is not hard-coded. Projects are `<ref>.<domain>`, the API `api.<domain>`, the console `console.<domain>`, Studio `<ref>.studio.<domain>`, the database `db.<ref>.<domain>:5432`.
- Mail: a fresh server has no mail server. The install takes SMTP settings, and a `--with-test-mail` option that installs Mailpit at `mail.<domain>` for test installs like this one.
- The first user: the install runs the admin bootstrap with an email given on the command line and a generated password, written to a root-only file on the server and printed once.
- HTTP only on port 80; TLS is out of scope.

## Scope

1. `make dist`: builds our three images and writes `dist/sibilla-<git describe>.tar.gz` with `install.sh`, the manifests, the operator chart archive (pinned and checked like the project chart, so the install does not need the chart repository either) and the image archive.
2. `install.sh`, run as root on the server from the unpacked bundle: `sudo ./install.sh --domain <d> --admin-email <e> [--with-test-mail | --smtp-host ... ]`. It installs the pinned k3s with the resolv.conf fix, imports our images, installs the operator and the platform, waits until everything is ready, bootstraps the admin, and prints the console URL, the API URL and where the password is. Run twice, it changes nothing and says so. It refuses a host that already runs k3s it did not install, or holds ports 80 or 5432.
3. `make vm-up` (create the VM, wait for SSH), `make vm-install` (copy the bundle, run the install), `make vm-smoke` (from the host: bootstrap token, `POST /v1/projects`, wait for `ACTIVE_HEALTHY`, auth health with the publishable key on `<ref>.<domain>`, the CLI with a profile for the VM domain links the project and runs `db push --remote` through the router), `make vm-down` (destroy the VM and everything under `.cache/` it created). `make vm-status` says what is up.
4. `docs/install.md`: how to install on a server; `docs/testing.md`: the VM targets.

## Out of scope

- The full e2e suite against the VM (next task), TLS, ARM, upgrades, uninstall beyond what `vm-down` needs, CI for the VM.

## Acceptance criteria

- [ ] From nothing: `make dist; make vm-up; make vm-install; make vm-smoke` passes, and running `make vm-install` a second time changes nothing.
- [ ] `make vm-down` leaves no QEMU process, no file outside `.cache/` and nothing new under `.cache/`.
- [ ] Inside the VM, a Go lookup of an in-cluster name from a pod takes milliseconds and the pod's resolv.conf has no host search domain (show it).
- [ ] The install refuses a second, foreign k3s and a taken port 80 (prove one of them on the VM).
- [ ] `make check` and `make check-selftest` pass; the local environment still works (`make env-down; make env-up; make e2e; make env-down`); `git status --porcelain` is empty.

## Verification

```sh
make check
make dist
make vm-down; make vm-up
make vm-install
make vm-install
make vm-smoke
make vm-down
make env-down; make env-up; make e2e; make env-down
make check-selftest
git status --porcelain
```

Commit at each working step (bundle, VM up, install, smoke). Never prune Docker globally and never touch containers, VMs or files our scripts did not create. The local environment and the VM both use host port 5432: never run both at once. If something needs root on this host, stop and say what in the report.

## Report

In your final message: the output of `vm-install` (both runs) and `vm-smoke`, the resolv.conf and DNS timing check inside the VM, the refusal proof, the pinned QEMU, Ubuntu image and k3s versions, anything in this brief that was wrong, and anything surprising. Commit your work on the current branch with a short English subject. Do not push.

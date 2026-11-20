# 027: The end-to-end suite against a server installed with one command

## Goal

The whole end-to-end suite passes against the platform installed by `install.sh` on the local VM, with the same tests that pass against the local environment. This is milestone 1's exit criterion: "the end-to-end suite passes on a fresh server from one install command".

## Context

- Read `AGENTS.md`, `docs/install.md`, `docs/testing.md`, `docs/decisions/0015-the-install-bundle.md`, `scripts/vm.sh`, `scripts/vm-smoke.sh`, and the whole e2e suite (`e2e/run.ts`, `e2e/src/*.ts`, `e2e/test/*.ts`).
- The suite is tied to the local environment today: `sibilla.localhost:18000` is written in `e2e/src/env.ts`, `project.ts`, `console.ts`, `studio.ts` and `test/console.test.ts`; the token, password and kubeconfig come from `.cache/local-env/`; users are bootstrapped with `make env-bootstrap`; the CLI profile is `deploy/dev/cli-profile.yaml`. The router tests and one Studio test use `kubectl` with the local kubeconfig.
- The VM (`scripts/vm.sh`) forwards host `127.0.0.1:18080` to its port 80, `5432` to 5432, `6443` to the Kubernetes API and `2222` to SSH. The install's state is in `/var/lib/sibilla` on the VM (root only), and k3s's kubeconfig is `/etc/rancher/k3s/k3s.yaml`.
- Public DNS made a VM smoke run fail once: `sibilla.127.0.0.1.sslip.io` went through the home router's resolver, a lookup briefly gave no IPv4 answer, and the CLI reported `DbConfigIpv6Error`. A name under `.localhost` resolves to loopback on the host with no DNS server at all. Install the VM with `--domain vm.sibilla.localhost` and make `vm-smoke` use it too. Check that nothing inside the cluster needs to resolve the platform's public names (inside a pod they would resolve to the pod itself, which was equally true of the sslip.io name); if something does, say what in the report.
- On this host `getent hosts api.vm.sibilla.localhost` answers `::1` first, and the VM's forwards listen on `127.0.0.1` only. Make the forwards listen on `::1` too (check how the pinned QEMU writes an IPv6 `hostfwd`), so no client depends on falling back from `::1` to `127.0.0.1`; the CLI reports an IPv6-only database host as `DbConfigIpv6Error`.
- The local environment and the VM both use host port 5432: never run both at once.

## Scope

1. One place in `e2e/src/` that describes the target: domain, HTTP port, how to get the kubeconfig, how to bootstrap a user and get its token and password, the Mailpit address, and the CLI profile (written for the target into a temporary file). `SIBILLA_E2E_TARGET=local` (the default, today's behaviour) or `vm`. No test file knows which target it runs against.
2. For `vm`: the kubeconfig copied from the VM with its server pointing at the forwarded port, users bootstrapped by running the API's `admin bootstrap` in the VM's API pod through that kubeconfig (as `env-bootstrap` does locally), the first user's password read over SSH only if a test needs it.
3. `make vm-e2e`: `dist`, `vm-up`, `vm-install`, the suite with the `vm` target, and `vm-down` at the end, also when the suite fails (`VM_KEEP=1` keeps the VM). `make e2e` keeps working as it does.
4. `docs/testing.md` and `docs/status.md`: the exit criterion and how it is met.

## Out of scope

- CI for the VM (a later task, if the runner has KVM), TLS, ARM, any change to the tests' assertions beyond what the target needs.

## Acceptance criteria

- [ ] `make vm-e2e` passes, all tests, twice in a row from no VM.
- [ ] `make env-down; make env-up; make e2e; make env-down` still passes all tests.
- [ ] `grep -rn "sibilla.localhost\|18000\|local-env" e2e/test` finds nothing.
- [ ] Prove the suite really ran against the VM: one run where the VM's API is stopped (or the target points at a port nothing listens on) fails at the first test that needs it; report the output.
- [ ] `make check` and `make check-selftest` pass; `git status --porcelain` is empty; `make vm-down` and `make env-down` leave nothing behind.

## Verification

```sh
make check
make vm-e2e
make vm-e2e
make env-down; make env-up; make e2e; make env-down
make check-selftest
git status --porcelain
```

Commit at each working step. Never prune Docker globally and never touch containers, VMs or files our scripts did not create. If e2e fails at random with 504s or timeouts, time a DNS lookup from a pod before anything else (`docs/handoff.md`, Things to know). If the brief is wrong, stop and say so in the report.

## Report

In your final message: the output of both `make vm-e2e` runs and of the local `make e2e`, the proof that the suite hit the VM, what (if anything) inside the cluster resolves the platform's public names, anything in this brief that was wrong, and anything surprising. Commit your work on the current branch with a short English subject. Do not push.

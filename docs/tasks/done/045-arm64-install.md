# 045: Install on an arm64 server

## Goal

The bundle and `install.sh` work on arm64 Ubuntu servers too, 20.04 included, with every pin checked as on amd64. The first server is an Oracle Cloud Ampere machine.

## Context

`scripts/dist.sh` builds the bundle and `scripts/install.sh` installs it; both are amd64 only (`require_arch`, `verify_bundle`, the k3s and helm pins in `deploy/versions.env`). The local environment already runs on arm64 with the same images (task 028, `scripts/env.sh`), so every upstream image has an arm64 variant. `docs/install.md` is the user's document, `docs/testing.md` says how each part is checked.

Facts checked by the planner on 2026-11-24:

- k3s v1.37.2+k3s1 ships `k3s-arm64`, SHA-256 `a779ccf1e5e2e33a62f5a29c2f1c0bbf99431e100579d4c10f0aa0742a6aa84b` (its `sha256sum-arm64.txt`).
- helm v4.3.1's `helm-v4.3.1-linux-arm64.tar.gz` has SHA-256 `8cf8f66ecbc252ac8f7f06cca68aba88508ddfde3a6a34feb1678ad1694b4f88` (its `.sha256sum`). The pin of the binary inside is yours to compute from that tarball.
- Ubuntu 20.04 boots with cgroup v1, and the kubelet of k3s 1.37 refuses it unless its configuration file sets `failCgroupV1: false`; there is no flag. `scripts/env.sh` already does it for the local environment.
- Oracle's images end the `INPUT` and the `FORWARD` chains of iptables with a `REJECT` rule. Traffic from pods to the host (the API server included) and between pods then depends on where k3s's own rules land.

## Scope

1. `make dist` builds the bundle of one architecture: the host's by default, `ARCH=amd64` or `ARCH=arm64` to choose. Our three images are cross-compiled by Go (`--platform=$BUILDPLATFORM` in the build stage), so neither needs emulation. The bundle's file name and `bundle.env` say the architecture. Reproducing the amd64 bundle must give the same content as before except for that.
2. `install.sh` refuses a bundle of another architecture with one line that names both, before it changes anything, and checks the pins of its own.
3. On a cgroup v1 host it writes the kubelet configuration that accepts it, says so in one line, and says in `docs/install.md` that upgrading the host is better. On cgroup v2 nothing changes.
4. A preflight for the firewall: when `iptables -S` shows a `REJECT` or `DROP` in `INPUT` or `FORWARD` that the pod and service networks (10.42.0.0/16, 10.43.0.0/16) would meet, the install stops and prints the exact commands that let them through, `--fix-firewall` runs them and makes them survive a reboot. It never opens a port to the outside, and never reorders or removes a rule it did not add. Put the parsing in a function that reads the text of `iptables -S`, with a test on real outputs: a clean Ubuntu, the Oracle one below, one with ufw on, one with Docker.
5. `docs/install.md`: both architectures, the Oracle section (the security list of the cloud console has to open 80, 443 and, if the databases are to be reached from outside, 5432), what is known not to work.
6. The checks: `shellcheck`, the new function's tests in `make check`, and everything else that runs without root.

The chains of an Oracle Cloud Ubuntu image with Tailscale and Docker on it, for the test:

```
-P INPUT ACCEPT
-P FORWARD DROP
-A INPUT -j ts-input
-A INPUT -p tcp -m tcp --dport 443 -j ACCEPT
-A INPUT -p tcp -m tcp --dport 80 -j ACCEPT
-A INPUT -m state --state RELATED,ESTABLISHED -j ACCEPT
-A INPUT -p icmp -j ACCEPT
-A INPUT -i lo -j ACCEPT
-A INPUT -p tcp -m state --state NEW -m tcp --dport 22 -j ACCEPT
-A INPUT -j REJECT --reject-with icmp-host-prohibited
-A FORWARD -j ts-forward
-A FORWARD -j DOCKER-USER
-A FORWARD -j DOCKER-FORWARD
-A FORWARD -j REJECT --reject-with icmp-host-prohibited
```

## Out of scope

- Running the install. You work on that very server: no `sudo`, no change to its services, packages, firewall, containers that are not yours, or files outside this worktree and `.cache/`. The planner installs it later, in a window agreed with its owner.
- Upgrading an install, backups, uninstalling.
- `deploy/console/Dockerfile` beyond the cross-compilation: task 041 is adding a stage to it at the same time.
- `docs/status.md`, `docs/handoff.md`, `docs/backlog.md`, `docs/roadmap.md`.

## Acceptance criteria

- [ ] `make dist` on this arm64 machine writes a bundle whose k3s and helm run (`k3s --version`, `helm version`) and whose images are `linux/arm64` (`docker image inspect` after loading them under throwaway tags, removed afterwards).
- [ ] `make dist ARCH=amd64` on this machine writes one with `linux/amd64` images and the amd64 pins.
- [ ] `install.sh`'s preflight of each bundle is tested without root: the architecture refusal, the pins, the cgroup decision, the firewall text.
- [ ] Deliberate breaks, each caught: a wrong arm64 pin, the two architectures swapped in `bundle.env`, the firewall check that always passes.
- [ ] `make check` passes.

## Verification

```sh
make check
make dist && ls -la dist/
make dist ARCH=amd64 && ls -la dist/
df -h /
```

There are 29 GB free on this disk: remove your bundles and your build cache at the end, by name, and never run a prune. Do not run `make env-up`. Commit on the current branch, short English subjects, no trailers, no push.

## Report

What was done and not, the breaks with what caught each, the sizes and times, and the exact command the planner will run to install on this machine.

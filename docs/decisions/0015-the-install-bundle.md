# 0015: One bundle, one install script, and a throwaway VM to try it on

Date: 2026-11-20. Status: accepted by the implementer, for the planner to confirm.

## Decision

A fresh server installs from a bundle `make dist` builds: one tarball holding the install script, the manifests, both pinned charts, the pinned k3s and Helm binaries, and our three images as one `docker save` archive. `install.sh` runs as root on the server, installs k3s from the bundle, imports the images into k3s's containerd, installs the operator and the platform, bootstraps the first user and prints the URLs.

- Upstream images (Postgres, GoTrue, PostgREST, Realtime, storage, Studio, Envoy) are not in the bundle: the server pulls them from their registries at the versions in `deploy/versions.env`.
- k3s is the pinned binary from the bundle, not the `get.k3s.io` install script: the install runs as root and must run a binary it checked.
- The install sets the kubelet's `resolv-conf` to `/etc/sibilla/resolv.conf`, without the host's search domains.
- The domain is an install argument. The local environment and the install deploy the same `deploy/platform.yaml`, with `__PLACEHOLDER__`s `scripts/manifests.sh` fills.
- A throwaway QEMU VM (`make vm-up`, `vm-install`, `vm-smoke`, `vm-down`) plays the fresh server. Everything it leaves is under `.cache/vm`. On a machine with no KVM, or one too loaded for a VM, the same install runs in a container instead (`make box-up`, `box-install`, `box-e2e`, `box-down`): same domain, same published ports, so `SIBILLA_E2E_TARGET=vm` reaches either.

## Why

- One tarball is what a person can copy to a machine that has no Docker, no registry of ours and possibly no outbound network to us. A registry of our own would be another thing to run and to secure.
- The images are ours and cannot be pulled by the server, so they have to travel in the bundle; the upstream ones can, and carrying them would make the bundle a gigabyte.
- k3s reads the host's `/etc/resolv.conf`, search domains included. With `ndots:5` every in-cluster lookup from Go also tries the host's search domains, which is 68 ms per query here and was seconds on a home network (task 024). A real server is more likely to have such search domains, not less.
- The same manifest for both environments is what keeps the local environment honest: a change that breaks the server install breaks `make env-up` too.
- A local VM costs nothing and is destroyed and recreated in minutes, so the install is tried from nothing, not on a machine somebody already set up.

## Consequences

- Two environment-specific values in one manifest: the public URL port (18000 locally, none on a server) and the image pull policy (`Always` for a mutable local tag, `IfNotPresent` for a versioned bundle image).
- A bundle is one architecture, and the install refuses the other one. `make dist` builds this host's unless `ARCH=amd64` or `ARCH=arm64` says otherwise; the images are cross-compiled by Go, so one host builds both, and each architecture's k3s and helm are pinned by their own SHA-256. Upgrades and uninstall are still not part of it.
- The install refuses a machine whose k3s it did not make and a taken port 80 or 5432, and it records what it installed in `/var/lib/sibilla/install.env`. A second run with the same arguments changes nothing; one with different arguments refuses, because the domain is in every project's URLs.
- The VM and the local environment both use host port 5432, so they cannot run at the same time.

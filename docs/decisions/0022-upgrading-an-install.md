# 0022: Upgrading an install

Date: 2026-11-25. Status: accepted by the planner, for Marco to confirm.

## Decision

- **One command.** `sudo ./install.sh --upgrade` from a newer bundle. It takes no other option: everything it needs is in the install record and in the cluster, the mail password included.
- **What moves.** Our images (API, sites, console, router), the platform's manifests and its database schema, and what the engine gives each project (its Helm values, the functions main service, the sync sidecar's image). A bundle whose k3s, operator chart or cert-manager differ from the installed ones is refused: moving those is another task, because each restarts every project's services.
- **Which way.** Forward only. The bundle records the date of its commit, the install record the one it was installed or last upgraded with, and an older bundle is refused. An install from before this decision has no date and takes any bundle.
- **Before touching anything.** No project may be coming up, going away or waiting for settings: the command waits for that and gives up after ten minutes. Then it dumps the platform database to `/var/lib/sibilla/backups/`, checks the dump is whole, and keeps the manifests that are running.
- **When the new platform does not come up**, the old manifests are applied again and the command fails saying so. The schema does not go back, so a migration must leave the previous version working: add in one release, remove in a later one. The dump is for the case where that rule was broken.
- **The API is replaced, not rolled.** Its Deployment is `Recreate`: two APIs at once are two reconcilers, and both would run Helm on the same project. The API and Studio are away for the seconds it takes; sites, projects and their databases are not. The first upgrade from a bundle whose sites server has no drain pause can drop a site request while that pod is replaced; Marco accepted that on 2026-11-27, since every later upgrade starts from a bundle that has it.
- **Projects follow by themselves**, through the mechanism the mail credentials use. The API knows a generation (its own image plus a digest of what it renders projects from); when it changes, every project is behind by a revision, and the reconciler brings the healthy ones forward one at a time. A project that fails is tried again after five minutes and does not hold up the others. The command waits for them and says which are left.
- **Where it is tried.** On a throwaway server that is a container with systemd (`make box-up`), where the real `install.sh` installs the real k3s: no virtual machine, so it runs on a machine with no KVM and costs what the local environment costs.

## Why

- `install.sh` already is the one way onto a server, checks its own bundle and knows what it installed. A second script would repeat all of it.
- The sync sidecar runs our API image, which only exists in the node's own store: a project left on an old one breaks when its pod moves after the image is collected. So projects must follow, and not only when somebody asks.
- Everything in one Helm upgrade per project, with the rollback the engine already has, is what the settings do today.

## Consequences

- Each upgrade restarts every project's Edge Runtime, because its sidecar's image changes. Nothing else of a project restarts unless its values changed.
- Open connections through the 5432 router are cut when its pod is replaced.
- Upgrading k3s, the operator and the project's services stays open (`../roadmap.md`, Later).

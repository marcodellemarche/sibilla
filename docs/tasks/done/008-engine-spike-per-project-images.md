# 008: Engine spike, part 3: pin images per project and upgrade one project at a time

## Goal

Find out whether two projects on one cluster, under one operator, can run different upstream releases, and whether one of them can be moved to the newer release while the other stays put. When this is done, `spikes/engine/verify-pinning.sh` shows it, or shows exactly why it cannot be done without changing the operator.

This is a spike. A clear "it does not work, and here is exactly why" is a valid result.

## Context

Read `spikes/engine/FINDINGS.md` (parts 1 and 2) and `docs/research/spike-2-engine.md`. Reuse `spikes/engine/lib.sh` for the cluster, image preloading, the inotify limit and cleanup.

What we know:

- The operator's default image tags are constants in its binary (`internal/defaults/images.go` in `supabase-community/supabase-kubernetes`). A `helm upgrade` of the operator chart from `0.8.3` to `0.8.4` moved every project's components to the new tags.
- Image tags per release, measured in part 2:

| Container | 0.8.3 | 0.8.4 |
|---|---|---|
| realtime | `supabase/realtime:v2.143.3` | `supabase/realtime:v2.148.3` |
| storage | `supabase/storage-api:v1.81.0` | `supabase/storage-api:v1.89.12` |
| imgproxy | `darthsim/imgproxy:v3.31.4` | `darthsim/imgproxy:v4.0.21` |
| studio | `supabase/studio:2026.10.12-sha-3699278` | `supabase/studio:2026.11.02-sha-a05e7ec` |
| envoy, envoy-init | `envoyproxy/envoy:v1.39.1` | `envoyproxy/envoy:v1.39.6` |
| auth, rest, meta, postgres | same in both | same in both |

- Every component resource has a `pod` field, a `corev1.PodTemplateSpec` that "overlays the operator-generated Pod template" (`api/v1alpha1/common_types.go`), and the project chart exposes it as `<component>.pod` in its values. `mergeContainer` in `internal/reconciler/mutate.go` copies `Image` from the desired container to the existing one. Whether an image set in the overlay survives into the desired container, for every component including the init containers, is the question. Read how the overlay is merged before running anything, and say in `FINDINGS.md` what the code does.

Versions: operator chart `0.8.4` for the whole task; project chart `0.8.4` for both projects. Namespaces `sibilla-a` and `sibilla-b`.

## Scope

Everything goes under `spikes/engine/`.

1. `values-pin-0.8.3.yaml`: project chart values that pin every component that differs between the releases to its `0.8.3` image through the `pod` overlay, on top of `values-project.yaml`.
2. `verify-pinning.sh`: installs the operator at `0.8.4`; installs project A with the pin values and project B without; checks images; then removes the pin from A with `helm upgrade` and checks again. Prints one `PASS`, `FAIL` or `SKIP` line per criterion, removes everything it created on exit, exits non-zero if any criterion failed.
3. `FINDINGS.md`: a part 3 section.

## Out of scope

- supabase-js checks beyond what criterion D asks; part 2 covered them.
- Network policies, backups, upgrade orchestration.
- Changing the operator, the charts or any image. Needing it is a finding.
- Any file outside `spikes/engine/`.

## Acceptance criteria

- [ ] Criterion A: both projects reach ready. Every container in `sibilla-a`, init containers included, runs the `0.8.3` image from the table; every container in `sibilla-b` runs the `0.8.4` image.
- [ ] Criterion B: the pin holds: 3 minutes later, after forcing a reconcile of project A's resources (for example by changing an annotation on them), the images in `sibilla-a` are unchanged.
- [ ] Criterion C: after `helm upgrade` of project A without the pin values, `sibilla-a` moves to the `0.8.4` images and is ready again, and nothing in `sibilla-b` restarted (same pod names and restart counts as before).
- [ ] Criterion D: after C, `GET /auth/v1/health` through each project's Envoy with its publishable key returns 200.
- [ ] `verify.sh` and `verify-clients.sh` still pass as documented.
- [ ] Nothing the script created is left behind, pass or fail, and the inotify limit is back to its original value.

If a criterion cannot be met, do not weaken it or work around it. Leave it failing and explain it in `FINDINGS.md`.

## Verification

```sh
bash spikes/engine/verify-pinning.sh
docker ps -a --format '{{.Names}}' | grep sibilla-spike-engine    # prints nothing
docker volume ls --format '{{.Name}}' | grep sibilla-spike-engine # prints nothing
cat /proc/sys/fs/inotify/max_user_instances                        # the value it had before
```

A full run takes about 15 minutes with images cached. Commit as soon as `verify-pinning.sh` has run end to end once, even with a failing criterion, then keep improving with further commits. Do not explore by hand in a kept cluster when rerunning the script answers the question. The planner reruns `verify.sh` and `verify-clients.sh`; you only need to run them if you change `lib.sh`.

## Report

In your final message: the line for each criterion, the images per namespace at each step, what the operator's code does with an image in the `pod` overlay, and the three most important things added to `FINDINGS.md`. Commit your work on the current branch with a short English subject. Do not push.

# 0011: The API drives the engine through the Helm SDK

Date: 2026-11-19. Status: accepted by the planner.

## Decision

The platform API creates, upgrades and deletes a project by installing, upgrading and uninstalling the pinned `supabase-project` chart in the project's namespace, one Helm release per project, through Helm's Go SDK. It reads readiness from the operator's `Project` resource and the project's pods, as `scripts/env.sh` does. It does not write the operator's custom resources by hand.

## Why

- The chart is the path every spike and the end-to-end suite verified: values, the per-project image pins of task 008, the Ingress, the mail settings. Writing the custom resources ourselves would mean re-implementing the chart and re-proving it.
- A per-project `helm upgrade` is already how one tenant moves to a new release while the others stay put (`research/spike-2-engine.md`).
- The SDK is Go, like the API (decision 0009), so no `helm` binary has to be shipped next to it.
- The chart archive is embedded in the binary (`deploy/charts/`), so an install never reaches the chart repository (task 024). A project can be created on a server that cannot see the internet, and a change to the chart is a change to the repository, reviewed and checksummed like the rest.

## Consequences

- The project values that `deploy/dev/values-project.yaml` holds today become a template the API renders per project. The env scripts and the API must not drift; once the API creates projects, the scripts call the API instead of Helm.
- If the chart ever blocks something we need, writing the custom resources directly is the fallback, as a new decision.

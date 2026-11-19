# Charts shipped with the platform

`supabase-project.tgz` is the upstream `supabase-project` chart, the one the operator installs a project from. The engine loads it from memory, so creating a project never needs the chart repository to be reachable.

| What | Value |
|---|---|
| Source | `https://supabase-community.github.io/supabase-kubernetes`, chart `supabase-project` |
| Upstream repository | https://github.com/supabase-community/supabase-kubernetes |
| Version | the `CHART_VERSION` of `deploy/versions.env` |
| Checksum | `PROJECT_CHART_SHA256` of `deploy/versions.env` |
| License | Apache 2.0, as the upstream repository's `LICENSE`; the archive itself carries no license file |

`scripts/fetch-project-chart.sh` downloads it again when the version is bumped, and `docs/testing.md` says how.

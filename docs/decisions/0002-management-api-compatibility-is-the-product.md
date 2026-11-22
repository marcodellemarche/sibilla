# 0002: Compatibility with the Management API is the product

Date: 2026-11-16. Status: accepted. Spike 1 passed and Marco gave the go on 2026-11-17 (`../research/spike-1-cli.md`).

## Decision

The platform API implements the subset of the Supabase Management API (`/v1/...`) that the official command-line tool (CLI) calls. Success is measured by the unmodified CLI working against Sibilla through a profile file.

## Why

About fifteen projects already offer "a console that starts Supabase stacks". None exposes this API, so `supabase link`, `db push` and `functions deploy` work with none of them. It is the one gap nobody has filled.

## Risks we accept

- The redirect is `--profile <file>`, introduced as a development feature. The CLI's own design doc plans a replacement and lists backward compatibility as a non-goal.
- The CLI decodes responses against schemas generated from the OpenAPI spec, so a response missing a required field fails.
- The CLI connects to Postgres at `db.<ref>.<project_host>:5432`, built from the profile and not from an API response.

## Consequences

- We pin a tested CLI version range and run the real CLI in the end-to-end suite.
- If spike 1 fails (see `../roadmap.md`), this decision falls and so does the project.

## Update, 2026-11-23

Compatibility stays the core, but no longer the whole product: projects also serve their app's frontend (`../roadmap.md`, milestone 3), and our own `sibilla` CLI wraps the official one without forking it (decision 0019). The hosting experiments that led here are in `../../spikes/product-experiments/`.

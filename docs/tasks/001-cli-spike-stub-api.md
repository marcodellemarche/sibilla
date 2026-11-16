# 001: CLI spike, part 1: stub API, `projects list` and `link`

## Goal

Prove or disprove that the unmodified official `supabase` command-line tool (CLI), version 3.2.0, talks to an API that is not supabase.com when given a profile file. When this is done, `spikes/cli-profile/verify.sh` runs the real CLI against a stub server on localhost and reports, per command, whether it passed.

This is a spike. The code is thrown away later. A clear "it does not work, and here is exactly why" is a valid result.

## Context

Sibilla will implement a subset of the Supabase Management API so the official CLI works against it. Everything depends on the CLI accepting a custom API host. See `docs/decisions/0002-management-api-compatibility-is-the-product.md`.

Facts read from the CLI source (`supabase/cli`, commit `4606333`), not yet run by us. Treat them as leads and report any that turn out wrong:

- `--profile <path>` loads a file when the value is not a built-in name. The file extension must be a known one (use `.yaml`); the content is parsed as YAML. `SUPABASE_PROFILE` does the same.
- Required fields: `name`, `api_url`, `dashboard_url`, `project_host`. Optional: `pooler_host`, `docs_url`, `client_id`, `studio_image`, `regions`. Unknown keys make loading fail.
- The access token comes from `SUPABASE_ACCESS_TOKEN` and must match `^sbp_(oauth_|v0_)?[a-f0-9]{40}$`.
- `projects list` calls `GET /v1/projects`. It may also call `GET /v1/organizations`.
- `link --project-ref <ref>` calls `GET /v1/projects/{ref}` and `GET /v1/projects/{ref}/api-keys?reveal=true`, then, best effort, `GET /v1/projects/{ref}/config/storage` and `GET /v1/projects/{ref}/config/database/pooler`. It also probes `https://<ref>.<project_host>`.
- The CLI decodes responses against schemas generated from the OpenAPI spec at `https://api.supabase.com/api/v1-json`. A response missing a required field, or with a value outside an enum, fails. Use that spec to shape the stub's responses.
- Each command lists its network calls in `apps/cli/src/commands/<command>/SIDE_EFFECTS.md` in the CLI repo.
- A project ref is 20 lowercase letters.

Local facts: Go 1.27 and Node 24 are installed. `npx -y supabase@3.2.0` runs the pinned CLI. On this machine `<anything>.sibilla.localhost` resolves to the loopback address without any configuration.

## Scope

Everything goes under `spikes/cli-profile/`.

1. `stub/`: a Go program, standard library only, serving the Management API routes above on `127.0.0.1`. It holds one fake organization and two fake projects in memory. It rejects requests without `Authorization: Bearer <the expected token>` with 401. It logs every request (method, path, status) to stdout, and answers any unknown route with 404 and a log line marked `UNHANDLED`.
2. `profile.yaml`: the profile pointing the CLI at the stub, with `project_host: sibilla.localhost`.
3. `verify.sh`: starts the stub, runs the CLI commands below in a temporary directory with a temporary `HOME`, stops the stub, prints one line per criterion (`PASS` or `FAIL` plus the reason), and exits non-zero if any failed.
4. `FINDINGS.md`: what worked, what did not, every place the facts above were wrong, and every request the CLI made that the stub did not expect.

To check that nothing essential goes to supabase.com, `verify.sh` runs the CLI with `HTTPS_PROXY` and `HTTP_PROXY` set to a closed local port and `NO_PROXY` covering `localhost`, `127.0.0.1` and `.sibilla.localhost`, and with the CLI's telemetry turned off if it has a switch. If the CLI ignores proxy variables, say so in `FINDINGS.md` and find another way to observe outbound connections without root.

## Out of scope

- `db push`, `gen types`, `secrets`, `functions`: later tasks.
- A real Postgres or any Supabase service.
- TLS, unless the CLI refuses a plain `http://` `api_url`. If it does, stop and report; do not add certificates.
- Editing `/etc/hosts`, patching the CLI, or wrapping it in anything that rewrites its requests. Needing one of these is a finding to report, not a step to take.
- Any file outside `spikes/cli-profile/`.

## Acceptance criteria

- [ ] `verify.sh` runs from a clean checkout with only Go, Node and network access to the npm registry.
- [ ] Criterion A: `supabase --profile <file> projects list` exits 0 and its output contains both fake project refs.
- [ ] Criterion B: `supabase --profile <file> link --project-ref <ref>` exits 0, or fails only on a step that needs a real project (the probe of `https://<ref>.<project_host>`, or a database connection). In that case `FINDINGS.md` quotes the exact error and names the step.
- [ ] Criterion C: with a wrong token, `projects list` exits non-zero and the stub logged a 401.
- [ ] Criterion D: the stub log has no `UNHANDLED` line, or each one is listed and explained in `FINDINGS.md`.
- [ ] Criterion E: both commands behave the same with the proxy variables pointing at a closed port.
- [ ] No secrets, no `node_modules`, no build output committed.
- [ ] `gofmt -l spikes/cli-profile` prints nothing and `go vet ./...` passes inside `stub/`.

If a criterion cannot be met, do not weaken it or work around it. Leave it failing in `verify.sh` and explain it in `FINDINGS.md`.

## Verification

```sh
gofmt -l spikes/cli-profile
(cd spikes/cli-profile/stub && go vet ./...)
bash spikes/cli-profile/verify.sh
```

## Report

In your final message: the PASS or FAIL line for each criterion, the CLI version actually run, and the three most important things in `FINDINGS.md`. Commit your work on the current branch with a short English subject. Do not push.

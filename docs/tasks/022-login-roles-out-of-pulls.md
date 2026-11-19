# 022: Keep our login roles out of pulled migrations

## Goal

A migration written by `supabase db pull --remote` contains nothing about the temporary login roles the platform mints for the CLI.

## Context

- Read `AGENTS.md`, `docs/spec/projects.md` (the `cli/login-role` section and "What db pull needs and does not"), `internal/engine/access.go`, and the pull test in `e2e/test/cli.test.ts`.
- Today the platform mints `cli_login_<16 hex>` roles, members of `postgres`, valid for five minutes; expired ones are dropped on the next mint. A pull in the e2e suite wrote ten lines mentioning `cli_login`, among them `CREATE ROLE "cli_login_..." WITH NOSUPERUSER INHERIT ... LOGIN ...` for every role still valid, including the one the pull itself logged in with. Sweeping expired roles cannot fix that.
- The pinned CLI (`e2e/node_modules/@supabase/cli-linux-x64/bin/supabase`, a bundled binary; search it with `strings`, a plain `grep` with long context is very slow) has a list of excluded roles containing `"cli_login_.*"` next to `anon`, `authenticated`, `postgres`, `service_role`, `supabase_.*`. Yet the pull with the default engine (pg-delta) did not apply it. Find where that list is used and what pg-delta filters roles by. The hosted platform's own login role naming is not verified; do not assume it.
- Possible ways out, to choose between with evidence: a role name or attribute the diff already skips; something the CLI reads that we control (a setting in `supabase/config.toml` is the user's, not ours, so it does not count); a different way to authenticate the CLI that leaves no role behind while the pull runs. Changing the CLI or an upstream image is not allowed.

## Scope

1. Find the cause and fix it on the platform side, with a unit test where the change is in Go.
2. The e2e pull test checks that the pulled migration contains no `cli_login` (or whatever name the roles get) anywhere, besides the `notes` table it checks today.
3. `docs/spec/projects.md`: replace the "known defect" sentence with how the roles stay out.

## Out of scope

- Other commands, the console, anything else in the pulled migration.

## Acceptance criteria

- [ ] `make e2e` passes from no environment and on a running one, with the stricter pull test.
- [ ] Prove the new check can fail: on the code before your fix it fails; report the output.
- [ ] `make check`, `make check-selftest`, `make platform-smoke`, `make engine-test`, `make env-smoke` pass; `git status --porcelain` is empty; `make env-down` leaves nothing behind.

## Verification

```sh
make check
make env-down; make env-up
make env-smoke
make e2e
make e2e
make env-status
make platform-smoke
make engine-test
make check-selftest
make env-down
git status --porcelain
```

Commit as soon as `make e2e` passes once with the fix. Before you stop, run `make env-down`. Never prune Docker globally. If the environment misbehaves (images not pulling, 504s, pods stuck), the usual cause is a k3d network with a stale DNS server after the host changed network: run `make env-down; make env-up` before debugging anything else. If no fix is possible without changing the CLI or an image, stop and say what you found in the report.

## Report

In your final message: the cause (with the places in the CLI you read), the fix, both `make e2e` runs, the failing-check proof, anything in this brief that was wrong, and anything surprising. Commit your work on the current branch with a short English subject. Do not push.

# 054: A repository ready to be public

## Goal

A stranger who opens the repository finds a license, a README that tells them what Sibilla is and how to try it, notes on how to contribute, and nothing about the owner's own install, machine or employer. The test data uses neutral names.

## Context

The repository goes public at `1.0.0` (`docs/status.md`, "Next"). Its history will be rewritten separately by the planner (not in this task), so this task cleans only the tree as it is at the tip of the branch.

Decided by the owner (2026-11-28): the license is Apache-2.0.

What must not appear anywhere in the tree after this task:

- The owner's own install: any host under `example.com` (the GitHub path `marcodellemarche/sibilla` stays, it is the repository's public name), the words "Marco's server", "the owner's install", "test server" used for that install, project refs, bucket names, key fingerprints, IP addresses of real machines. Oracle Cloud as a supported provider in `docs/install.md` stays: it is generic help.
- Paths of the owner's machine: `/home/dev/...`, `~/sibilla/.cache/...`, `/tmp/claude-...`. Say "the repository's `.cache/`" instead.
- The owner's employer and its internal services: `s3-provider`, `models.example.com`, model ids like `model-b`. Decision 0007 is about delegating tasks to a second model through `pi`: keep the decision, describe the model as "a second model served through pi" and drop the provider, hostnames and model ids. Other docs that name a model id say "the implementer" or "a second model" instead.
- The owner's own app, Notes, as test data or examples: `notes` in tests and fixtures (`cmd/sibilla-api/mailconfig_test.go`, `smtp_test.go`, `e2e/`, `web/`, wherever `git grep -i notes` finds it) becomes a neutral name such as `notes` or `acme`. In docs, "a real app like Notes" becomes "a real app".
- Personal email addresses. `example.com`, `example.test` and `*.localhost` are what tests and docs use.

Naming the owner as the one who decides ("Marco, 2026-11-28" in the backlog, "Who decides: Marco" in decisions) is fine and stays: it is history of the project, not private data.

`docs/handoff.md` is the planner's notes between sessions, 46 KB, mostly about finished work. Rewrite it to what a new session needs today: the section "Where the session of 2026-11-28 stopped" cleaned as above, and the "Things to know" that are still true and not about the owner's machine. Everything older goes (git keeps it).

`docs/status.md`: keep it, clean it as above. Drop the "Implementer comparison" section (it compares the employer's models). The "Pushed without CI" table stays.

`spikes/` holds throwaway experiments with their FINDINGS. Keep them, clean them as above.

## Scope

1. `LICENSE`: the Apache License 2.0 text, verbatim from https://www.apache.org/licenses/LICENSE-2.0.txt, and a `NOTICE` file with `Sibilla` and `Copyright 2026 Marco Ferretti`. A `License` line in the README.
2. `README.md` for a stranger: what it is, the status in two lines, install (keep the current steps; the release download will replace `make dist` later, in another task), use from a laptop, develop, docs table, license. No mention of the owner's install. The "Where it is" paragraph is current: upgrades and backups are done.
3. `CONTRIBUTING.md`: how to build and test (`make check`, `make env-up`, `make e2e`, what each needs), how a change is shaped (one reviewable change, the golden rules of `AGENTS.md` that matter to an outside contributor: unmodified upstream images, pinned versions, no secrets, English, no "Supabase" in product names), how to report a bug, that security issues go to a private report (GitHub's "Report a vulnerability", with a `SECURITY.md` that says so in three lines).
4. The cleaning above across the whole tree. Use `git grep -niE 'marcodellemarche\.com|/home/dev|s3-provider|model-b|notes|oracle server|owner.s (own )?install|marco.s (server|machine|pc|laptop)'` to find it, and look again with your own patterns. Renamed test data must keep the tests passing.
5. `.gitignore`: add `supabase/.temp/` if the official CLI leaves it in the root when run there (it does: `supabase/.temp` exists untracked in the owner's checkout).

## Out of scope

- Rewriting git history, tags, the GitHub repository's settings or visibility.
- Changes to code behaviour. Only names in test data and fixtures change.
- `docs/tasks/done/` briefs: clean them with the same rules, but do not rewrite their content otherwise.

## Acceptance criteria

- [ ] `LICENSE` is the Apache 2.0 text, `NOTICE`, `CONTRIBUTING.md`, `SECURITY.md` exist.
- [ ] `git grep -niE 'marcodellemarche\.com|/home/dev|s3-provider|model-b|notes|/tmp/claude'` answers nothing (except `marcodellemarche/sibilla` as the repository path, which the pattern does not match).
- [ ] No public IP address of a real machine in the tree: `git grep -nE '\b([0-9]{1,3}\.){3}[0-9]{1,3}\b'` shows only private ranges, loopback, documentation ranges (192.0.2.0/24, 198.51.100.0/24, 203.0.113.0/24), well-known public resolvers and version numbers.
- [ ] `make check` passes.

## Verification

```sh
make check
git grep -niE 'marcodellemarche\.com|/home/dev|s3-provider|model-b|notes|/tmp/claude'
git grep -nE '\b([0-9]{1,3}\.){3}[0-9]{1,3}\b'
```

You do not need `make e2e` for this task unless you renamed something in `e2e/`; if you did, run only the files you touched, inside `flock <repo>/.cache/env.lock` (the local environment is shared with other agents on this machine).

## Report

What changed, file by file in groups; every string you were unsure about and what you did with it; anything you found that looks private and is not covered by the rules above.

# Sibilla

Sibilla is a self-hosted platform that runs many isolated Supabase projects on your own servers, each one an app's backend that can also serve the app's web frontend. You run one command, open a console, and create projects. The official `supabase` command-line tool (CLI) works against it unchanged, and our own `sibilla` CLI wraps it and deploys sites. We build only the control plane; every Supabase service runs from its unmodified upstream image.

## Read first

1. `docs/status.md`: where we are, what is next, open questions.
2. `docs/handoff.md`: what the last session left for you.
3. The brief you were given in `docs/tasks/`, if any. It is self-contained.

## Golden rules

- Never modify an upstream image. Wrap it, configure it, or put a proxy in front of it.
- Pin every upstream version (image tag, CLI version, chart version). No `latest`.
- Never commit secrets. Generated keys and certificates stay out of git.
- Do not use "Supabase" in product names, binaries, packages or domains. Refer to it only to say what we are compatible with.
- One task is one reviewable change. Stay inside the brief's scope; if the brief is wrong, stop and say so in your final message.
- Code is written for humans: clear names, small units. Comments only for what the code cannot show (a why, a constraint, an upstream quirk).
- No filler docs, no speculative options, no unused abstractions, no emoji.
- Everything in the repository is in English.

## Workflow loop

1. Brief: the planner writes `docs/tasks/NNN-slug.md`.
2. Implement: the implementer works on a branch `task/NNN-slug` and runs the brief's verification commands.
3. Verify: the planner reruns the commands. A claim is not a result.
4. Review: correctness, security, readability, scope, tests. Findings go back until clean.
5. Close: update `docs/status.md` and any spec or decision the change touched, then commit.

## Verifying

`make check` will be the one command that verifies everything. It arrives with the test harness (see `docs/roadmap.md`). Until then, each brief lists its own commands. `docs/testing.md` explains how to verify anything.

## Where things are

| What | Where |
|---|---|
| What and why | `docs/vision.md` |
| Components, request flow, project lifecycle | `docs/architecture/` |
| Decisions, one per file | `docs/decisions/` |
| Phases and exit criteria | `docs/roadmap.md` |
| Known gaps nobody works on yet | `docs/backlog.md` |
| Upstream facts we verified, with sources | `docs/research/` |
| The look of the console and of the CLI | `docs/design/system.md` |
| Task briefs and how to write one | `docs/tasks/` |
| Throwaway experiments | `spikes/` |

## Commits

Short English subject in the imperative, for example `Add stub Management API for the CLI spike`. A body only when the why is not obvious. No trailers.

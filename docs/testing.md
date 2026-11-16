# Testing

How to verify anything. This file grows with the harness; today it only describes what exists.

## Today

There is no `make check` yet. Each task brief lists the exact commands that must pass, and the planner reruns them after the implementer finishes.

Spikes verify themselves with one script each, `spikes/<name>/verify.sh`, which exits 0 only when every pass criterion holds and prints which criterion failed otherwise.

## Planned

| Layer | Command | Covers |
|---|---|---|
| Everything fast | `make check` | format, lint, typecheck, unit tests, fast integration tests |
| End to end | `make e2e` | a local environment, a created project, real clients: supabase-js, the `supabase` CLI, a mail catcher for magic links |
| CI | same two commands | nothing CI-only |

## Rules for failure output

- A failing check names what failed and shows the relevant output, not just an exit code.
- A test that needs a service says which one was unreachable.
- No retries that hide a flaky test.

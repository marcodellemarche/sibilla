# 0006: Plan with plain docs, decisions and task briefs

Date: 2026-11-16. Status: accepted.

## Decision

No planning framework. We use `docs/` as described in `AGENTS.md`: decisions in `docs/decisions/`, one self-contained brief per delegated task in `docs/tasks/`, the current state in `docs/status.md`, and a handoff note per session.

## Why

The team is one human, one planning agent and one implementing agent with no memory.

| | OpenSpec 2.0 | BMAD 6.12 | Plain docs |
|---|---|---|---|
| Files for a small change | 4, plus an archive step | most | 1 |
| One self-contained file for the implementer | no | no | yes |
| Tool lock-in | medium | high | none |

The planner already does what OpenSpec's propose and verify steps do. BMAD simulates a team we do not have.

## Borrowed from OpenSpec

Once a domain has behaviour worth describing, it gets a living spec in `docs/spec/<domain>.md` that says what is true now. Every brief that changes behaviour lists "update the spec" among its acceptance criteria.

## Consequences

Nothing enforces that the spec matches the code except review. If that stops working, OpenSpec is the tool to adopt.

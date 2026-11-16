# Task briefs

One file per delegated task: `NNN-slug.md`, numbered in order. A brief is the only thing the implementer reads besides `AGENTS.md`, so it must stand on its own.

Finished briefs move to `done/`.

## Template

```markdown
# NNN: Title

## Goal
One or two sentences: what exists when this is done.

## Context
What the implementer must know, with links to files in this repo. Upstream facts are stated here, with their source.

## Scope
What to build.

## Out of scope
What not to touch, even if it looks related.

## Acceptance criteria
A checklist. Each item can be checked by running something.

## Verification
The exact commands that must pass, run from the repo root.

## Report
What the final message must contain: what was done, what was not, anything surprising.
```

## Rules

- One brief is one reviewable change.
- Never refer to a conversation. If the implementer needs it, it is in the brief.
- If behaviour changes, "update `docs/spec/<domain>.md`" is an acceptance criterion.

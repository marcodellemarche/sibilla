# 057: The sign-in page in the console's style

## Goal

The console's sign-in page looks like the rest of the console and carries labels and data only: the mark, the name, the two fields, the button, and the platform's refusal when there is one. No sentence explains anything.

## Context

- The page is `cmd/sibilla-console/web/src/pages/SignIn.tsx`, styled by the "sign in" block of `cmd/sibilla-console/web/src/styles/app.css` (and its phone rule further down). Today it is a bare column on the page background, with the line "There is no sign-up: an administrator creates accounts." under the form. The backlog row says: "The sign-in page does not follow the rest of the console's look, and its 'There is no sign-up...' line is prose the page should not need: redo it in the console's style, with labels only".
- The look is `docs/design/system.md` (the idea, the palette, type, spacing, components) and `docs/design/tokens.css`; the approved mockups of the other pages are in `docs/design/mockups/` (none draws the sign-in page). The idea of the look: the Sibillini mountains, limestone and cave dark for the surfaces, the blue of the far mountains for the main action, the mark is the ridge of Monte Sibilla with the Sibyl's cave at its foot (`docs/design/mark.svg`). Use what the system already has (a card, the field and button components, the tokens); find the page's own composition from that idea rather than a generic centered login box, but keep it quiet: it is a door, not a landing page.
- The refusals the page shows come from the platform: a wrong email or password, a lockout or a throttled address with the minutes left (task 055, already merged: read how `SignIn.tsx` shows the `429` now and keep it working), and the "console is not reachable" state in the same file. They stay, restyled.
- Rules for the console's interface: labels and data only, no hints, no subtitles that restate the title, mobile first (390 px must work without sideways scroll), light and dark schemes, `prefers-reduced-motion` respected if anything moves, every interactive element works.
- The e2e tests that sign in (`git grep -ln 'sign-in\|signIn' e2e/test`) select the fields by `#email`, `#password` and the button's text: keep those, or update every test that uses them.

## Scope

1. Redo the sign-in page and its "not reachable" state in the console's style, both schemes, 390 px and 1440 px. Drop the "There is no sign-up" line.
2. Screenshots at both widths and both schemes next to the other pages' (see how `e2e/test/console-*.test.ts` shoots pages, and add the sign-in page to that), and a mockup image `docs/design/mockups/sign-in.png` taken from them, listed in `docs/design/mockups/README.md`.
3. An e2e check that the page has no paragraph of prose: the only text is the brand, the heading if any, the labels, the button and a refusal when one is shown.
4. `docs/spec/console.md` if it describes the page; remove the backlog row.

## Out of scope

- Anything about how sign-in works (limits, sessions, cookies).
- Other pages.
- A sign-up, a "forgot password" link, or any new action.

## Acceptance criteria

- [ ] The page uses the design tokens and components; no colour or size outside `tokens.css`.
- [ ] No sideways scroll at 390 px, both schemes.
- [ ] A wrong password shows the refusal on the page, styled; a lockout shows its refusal with the minutes left.
- [ ] `make check` passes; the sign-in, console and console-exit e2e files pass.

## Verification

The local environment is one on this machine and other agents use it: run every command that starts it inside `flock /home/dev/sibilla/.cache/env.lock <command>`, never a wait loop on `pgrep` inside the lock.

```sh
make check
flock /home/dev/sibilla/.cache/env.lock env SIBILLA_E2E_FILES=console,console-app,console-exit,auth make e2e
```

(Add the file of task 055's sign-in limit test to the list.)

## Report

What was done, with the screenshots' paths; what you chose for the composition and why; anything surprising.

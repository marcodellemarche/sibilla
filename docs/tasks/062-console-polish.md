# 062: Console polish

## Goal

The console's pages share one header and one steady frame, nothing on them explains what the interface already shows, and the rough edges the owner found on a real server are gone.

## Context

All rows below are in `docs/backlog.md` (owner, 2026-11-28); remove each row this task closes. The console is `cmd/sibilla-console/web` (React, design system in `docs/design/system.md` and `docs/design/tokens.css`, mockups in `docs/design/mockups/`). Rules for the console's interface: labels and data only, no hints or sentences that describe what is on screen, mobile first (390 px without sideways scroll, both schemes), every element works, motion only with meaning and `prefers-reduced-motion` respected.

1. One page header for every page. Today Settings has "<project> settings" with a rule, Realtime a title with the project beside it, Site the name with its URL and state, the overview the name over the mountain with state and ref. Design one header (project name, the page's name, state where it matters) and use it everywhere; the overview may keep its mountain if the header stays the same.
2. Switching project does not jump: today the next project's ref appears as the title with "Reading the project..." under it before the page. Keep the frame and the header's layout steady while the next project loads (keep the previous content until the new data is in, or a skeleton with the same layout), and show the project's name, not its ref, as soon as the list knows it.
3. The project switcher is a menu of our own, like the rest of the console, not the browser's native `<select>`; keyboard and screen reader friendly.
4. The sidebar's footer (the user's address, Access tokens, Sign out) is pinned to the bottom of the sidebar and does not scroll away with the menu.
5. The Domains card of the Site page: labels and data only. Today an intro sentence, a sign-in hint under every state, and a DNS record with an apex note in a table wider than the card, so it scrolls sideways even on a desktop. The domain, its state, the record to copy; the sign-in hint once (or as a link to Settings), no sideways scroll at 1440 px or 390 px.
6. Access tokens hides revoked and expired tokens, with a way to show them.
7. The Mail section moves out of Settings to a page of its own under the project's menu, one mail at a time, with a preview of the template rendered with sample data in a sandboxed frame (no scripts, no network).
8. The platform's version in the console (the footer or the account menu), and whether a newer release exists (GitHub's `/releases/latest` of the public repository, asked by the console server at most once an hour, with no failure shown if it cannot ask), with the command to run: `sudo sibilla-upgrade`. No upgrade from the console.
9. Functions: Studio's Functions section says "Failed to retrieve edge functions" because self-hosted Studio reads functions from its own disk. A page of our own for the project's functions (the list from the API, their slugs, versions and last deploy), and the menu entry goes there instead of Studio's section.

Task 060 (merged before this one) hides a project that is going down from the list and the switcher: keep that behaviour.

## Out of scope

- Keeping one Studio frame alive across sections (a task of its own).
- Back and forward inside Studio's frame.
- Any API change except a read the console needs for 8 or 9, if one is missing.

## Acceptance criteria

- [ ] Every row above is done and its backlog row removed.
- [ ] Every page at 390 px and 1440 px, both schemes, has no sideways scroll; the screenshots the console tests take are updated.
- [ ] The e2e console files pass, with checks for 2 (no ref shown as a title while switching), 3 (the switcher opens our menu and is usable by keyboard), 5 (no sideways scroll on the Domains card), 6 and 7.
- [ ] `make check` passes.

## Verification

The local environment is one on this machine and other agents use it: run every command that starts it inside `flock <repo>/.cache/env.lock <command>` (the lock is in the main checkout's `.cache/`), never a wait loop on `pgrep` inside the lock.

```sh
make check
flock <repo>/.cache/env.lock env SIBILLA_E2E_FILES=console,console-app,console-exit,console-settings,console-site,console-studio make e2e
```

## Report

What was done per row, screenshots' paths, test results, what you chose for the header and the switcher and why, anything surprising.

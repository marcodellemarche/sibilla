# 035: The design system

## Goal

`docs/design/` holds Sibilla's design system, themed on the Sibillini mountains: colors with light and dark values, type, spacing, components, and the terminal styles the `sibilla` CLI will use (the next task). It is a proposal Marco approves later. `make check` fails when a color pair becomes unreadable or the document and the tokens disagree.

## Context

Sibilla runs many Supabase projects on your own server (`docs/vision.md`). Its users come from Supabase, so the look is close enough that they feel at home (dark first, a green for the main action, gray surfaces, compact density, small radii, monospace for refs and keys) and distinct enough to be ours. Never Supabase's name, logo or brand green in the product's look.

Who uses it: the `sibilla` CLI first (Go, decision 0019, not written yet), then the console. The console today has 25 lines of placeholder CSS in `cmd/sibilla-console/templates/layout.html`, server-rendered pages, no JavaScript and no asset from outside the server: the design system must work under those limits (no web font, no CDN, no icon font).

Facts, checked by the planner on 2026-11-23; cite these sources and state nothing about the mountains or Supabase beyond them:

- Supabase's brand green is `--brand-default: 153.1deg 60.2% 52.7%` (dark) and `152.9deg 60% 52.9%` (light), so hue 153: https://github.com/supabase/supabase/blob/master/packages/ui/build/css/themes/dark.css and `light.css` next to it. Ours stays at least 40 degrees of hue away.
- The Sibillini are mostly limestone; the highest peak is Monte Vettore, 2476 m; the chain is named after Monte Sibilla, 2173 m, whose cave the legend makes the home of the Apennine Sibyl; beech woods below, pastures above: https://it.wikipedia.org/wiki/Monti_Sibillini.
- Leopardi calls them "quei monti azzurri" in Le ricordanze: https://it.wikisource.org/wiki/Canti_(1835)/Le_ricordanze, and the Wikipedia page above says they are the Sibillini.
- The plain of Castelluccio flowers between the end of May and the beginning of July, mostly poppies, cornflowers and daisies, and grows lentils: https://it.wikipedia.org/wiki/Castelluccio_di_Norcia.
- Lago di Pilato is called the lake with glasses for its two joined basins: https://it.wikipedia.org/wiki/Lago_di_Pilato.
- `NO_COLOR`: "when present and not an empty string (regardless of its value), prevents the addition of ANSI color": https://no-color.org.

### The palette

Chosen by the planner, contrast already computed. Use these values. If one fails a rule below, say so in the report, do not change it quietly.

| Token | Landscape name | Dark | Light | Use |
|---|---|---|---|---|
| `bg` | cave / limestone | `#14171a` | `#faf9f6` | page |
| `surface` | | `#1b1f23` | `#ffffff` | cards, tables, inputs |
| `raised` | | `#23282d` | `#f1efea` | code, hovered rows |
| `border` | | `#31383f` | `#dcd9d1` | decorative separators |
| `control` | | `#6b7680` | `#82807a` | borders of inputs and secondary buttons |
| `text` | | `#eceae4` | `#1c2024` | text |
| `muted` | | `#a3abb2` | `#5a6169` | secondary text |
| `primary` | pasture | `#9ccc5a` | `#426b14` | the main action, the live thing |
| `on-primary` | | `#14171a` | `#ffffff` | text on `primary` |
| `link` | blue mountains | `#7fb2e5` | `#215f9e` | links, focus ring, the mark |
| `success` | pasture | `#9ccc5a` | `#426b14` | |
| `info` | blue mountains | `#7fb2e5` | `#215f9e` | |
| `warning` | lentil | `#e8b83a` | `#855800` | |
| `danger` | poppy | `#f0705c` | `#b5311f` | errors, destructive actions |

The rules: text, `muted`, `link`, `primary`, `warning`, `danger` at least 4.5:1 on `bg`, `surface` and `raised`; `on-primary` at least 4.5:1 on `primary`; `control` at least 3:1 on `bg`, `surface` and `raised` (the Web Content Accessibility Guidelines' limits for text and for a control's boundary). `border` has no rule because it never carries meaning alone.

### Terminal decisions

Taken by the planner, write them down with their reason:

- The CLI never knows the terminal's background, so meaning uses the 16 ANSI colors, which the user's own theme keeps readable: success green (SGR 32), warning yellow (33), error red (31), links and info cyan (36, because 34 is hard to read on many dark themes), headings bold (1), secondary text dim (2, because 90 vanishes in some themes). Nothing else.
- The palette's exact colors appear in one place only, the banner (the ridge and the word `sibilla`) that `sibilla login` and `sibilla` with no arguments print: 24-bit when `COLORTERM` is `truecolor` or `24bit`, otherwise the ANSI colors above. It needs two mid tones of its own, `ridge-green` (hue near `primary`) and `ridge-blue` (hue near `link`), each at least 3:1 on both `#000000` and `#ffffff`: pick them.
- Color never carries meaning alone: every state has a symbol and a word. Symbols with an ASCII fallback when the locale is not UTF-8 (`LC_ALL`, `LC_CTYPE`, `LANG`, first one set): success, failure, warning, the live deploy, a list bullet. Text glyphs only, no emoji.
- Color is off when `NO_COLOR` is set and not empty, when `TERM` is `dumb` or the stream is not a terminal (checked for stdout and stderr each on its own), and with `--json`.
- The result goes to stdout, everything else (progress, notices, errors, prompts) to stderr. With `--json` stdout is exactly one JSON document and stderr carries no spinner; an error is `{"error":{"message":"...","hint":"..."}}` on stderr, `hint` only when there is one.
- The spinner is a small ridge moving sideways, on stderr, one line, only on a terminal that is not `dumb`; otherwise each step prints one plain line when it starts and one when it ends. With an ASCII fallback. `NO_COLOR` keeps the spinner, without color.
- Tables: no box drawing, two spaces between columns, a bold header, refs and ids never truncated; when stdout is not a terminal, the same columns and no color. Piping to a program is what `--json` is for.
- Errors are two lines: what failed, then what to do next. Lower case after `error:`, no stack, no exclamation mark.
- Exit codes: 0, 1 for a failure, 2 for wrong usage; a passed-through Supabase command exits with the official CLI's own code and its output is never restyled.
- A prompt appears only when stdin is a terminal; a token is typed without echo. Otherwise the command fails with exit code 2 and names the flag.

## Scope

1. `docs/design/tokens.css`: the palette as CSS custom properties (`--sib-bg`, ...), dark on `:root`, light under `prefers-color-scheme: light`, and `[data-theme]` overriding both; then the type scale, spacing scale, radii. The two ridge tones too. Values written once, here.
2. `docs/design/system.md`, short, for whoever builds the CLI and the console:
   - the idea in one paragraph, and what we take from and what we refuse of Supabase's look;
   - the palette table with the landscape names, the contrast rules, the sources above;
   - type (system fonts, one sans and one mono stack, five sizes at most), spacing (a 4 px base), radii, focus;
   - components: button (primary, secondary, danger), input, table, notice (info, success, warning, danger), status (a dot and a word), code block, page header. For each: its tokens and one rule. Enough for the console that exists, nothing speculative;
   - the terminal, with the decisions above, the symbols table, and sample output as text for: the banner, `sibilla login`, `sibilla projects`, a running and a finished step (as `sibilla deploy` will show), an error, the same error under `--json`;
   - voice: how messages are written (plain, what happened and what to do, the project's name and ref spelled out), and that the theme stays in the look, never in the messages;
   - "For Marco": the choices he should look at, as a short list of questions, each with what we chose and the alternative. At least: pasture green as the main action or the blue, dark first, the 16 ANSI colors in the CLI, the mark.
3. `docs/design/mark.svg`: a simple mark, one or two flat colors, readable at 16 px, drawn by you: the ridge with the cave's opening, not a letter, nothing like a lightning bolt.
4. `docs/design/preview.html`: one static page that links `tokens.css` and shows every token, every component in both themes side by side (`data-theme` on two containers), the mark at 16, 32 and 128 px, the spacing and type scales, and the terminal samples from `system.md` on a dark and a light terminal. It also rebuilds the console's project list and project page as they would look. No JavaScript, no outside asset. It opens from disk with a double click.
5. `docs/design/terminal-preview.sh`: prints the banner, every symbol (both sets), a table, an error, and runs the spinner for two seconds, following the rules above (`NO_COLOR`, `TERM=dumb`, not a terminal, `COLORTERM`, the locale), so Marco sees it in his own terminal. Bash, shellcheck clean.
6. `docs/design/check.mjs`: Node, no dependency. Reads `tokens.css`, computes the contrast of every pair in the rules for both themes and of the ridge tones, checks the hue distance from Supabase's green for `primary` in both themes, that the three light blocks (`prefers-color-scheme` and `[data-theme=light]`) and the dark ones agree, that every color in `system.md`'s palette table equals its token, and that no color literal appears in `preview.html` outside `tokens.css` except the two terminal backgrounds and the 16 ANSI colors of the samples. Prints what failed with the token, the theme, the value and the limit; exits 1. A new step `design tokens` in `make check`, and one deliberate break in `make check-selftest` (look at `scripts/` for how it does the others).
7. Links: `docs/design/system.md` in the "Where things are" table of `AGENTS.md`; one sentence in `docs/testing.md` on the new step.

## Out of scope

- The console's templates and its CSS. The CLI's code. Any Go code.
- `docs/status.md`, `docs/handoff.md`, `docs/roadmap.md`, decisions: the planner writes them.
- Fonts, icons or images from outside.

## Acceptance criteria

- [ ] `make check` passes, with a `PASS design tokens` line.
- [ ] `make check-selftest` passes and includes the new break.
- [ ] `node docs/design/check.mjs` fails, naming the token and theme, when: `muted` in dark becomes `#4a5058`; `primary` in dark becomes `#3ecf8e`; a value in the palette table of `system.md` changes; the two light blocks differ in one value.
- [ ] `NO_COLOR=1 docs/design/terminal-preview.sh`, `TERM=dumb docs/design/terminal-preview.sh` and `docs/design/terminal-preview.sh | cat` print no escape that colors; the last two no escape byte at all. `NO_COLOR=` (empty) keeps color on a terminal (`script -qec` gives you one). `LC_ALL=C docs/design/terminal-preview.sh | LC_ALL=C grep -P '[^\x00-\x7F]'` shows only the rows that list the UTF-8 set on purpose.
- [ ] `preview.html` has no `<script`, no `http` asset, and both themes.
- [ ] Every sentence about the mountains or Supabase is one of the facts above.

## Verification

```bash
make check
make check-selftest
node docs/design/check.mjs
docs/design/terminal-preview.sh | cat
NO_COLOR=1 script -qec docs/design/terminal-preview.sh /dev/null | cat -v
```

Nothing here needs the cluster: do not run `make env-up` or `make e2e`. The planner reruns everything, so run the sequence once.

## Report

What was done, what was not, the two ridge tones with their contrast, each break you tried on `check.mjs` with the line it printed, and any choice you made alone.

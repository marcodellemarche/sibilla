# The design system

A proposal for Marco to approve. The values live in `tokens.css`, this page says what they are for; `check.mjs` fails when the two disagree or a pair of colors stops being readable. `preview.html` shows all of it in a browser, `terminal-preview.sh` shows the terminal part in a terminal.

## The idea

Sibilla looks like the Sibillini: limestone and cave dark for the surfaces, pasture green for the main action, the blue of the far mountains for links, lentil and poppy for what went wrong. It is dark first and compact, because people come from Supabase and should find their way around without learning a new console: a green for the one action that matters, gray surfaces, small radii, monospace for refs and keys. What we refuse is Supabase's identity: never its name, never its logo, and a green at least 40 degrees of hue away from its brand green (hue 153). The palette's own colors are `--sib-` custom properties, and they appear in one other place only: the terminal banner.

Where the names come from, all of it from the mountains' own pages:

- The Sibillini are mostly limestone, and their highest peak is Monte Vettore at 2476 m. The chain is named after Monte Sibilla, 2173 m, whose cave the legend makes the home of the Apennine Sibyl. Beech woods below, pastures above: [it.wikipedia.org/wiki/Monti_Sibillini](https://it.wikipedia.org/wiki/Monti_Sibillini). Hence `bg` is the cave, `primary` the pasture.
- Leopardi calls them "quei monti azzurri" in *Le ricordanze* ([it.wikisource.org](<https://it.wikisource.org/wiki/Canti_(1835)/Le_ricordanze>)), so `link` is the blue mountains.
- The plain of Castelluccio flowers between the end of May and the beginning of July, mostly poppies, cornflowers and daisies, and grows lentils ([it.wikipedia.org/wiki/Castelluccio_di_Norcia](https://it.wikipedia.org/wiki/Castelluccio_di_Norcia)). Hence `danger` is the poppy and `warning` the lentil.
- Lago di Pilato is called the lake with glasses for its two joined basins ([it.wikipedia.org/wiki/Lago_di_Pilato](https://it.wikipedia.org/wiki/Lago_di_Pilato)), and the mark's two peaks echo them.

Supabase's brand green is `--brand-default: 153.1deg 60.2% 52.7%` in its dark theme and `152.9deg 60% 52.9%` in its light one, so hue 153 ([dark.css](https://github.com/supabase/supabase/blob/master/packages/ui/build/css/themes/dark.css), `light.css` next to it). Ours is hue 85.3 in the dark theme and 88.3 in the light one.

## The palette

| Token | Landscape name | Dark | Light | Use |
|---|---|---|---|---|
| `bg` | cave / limestone | `#14171a` | `#faf9f6` | the page |
| `surface` | | `#1b1f23` | `#ffffff` | cards, tables, inputs |
| `raised` | | `#23282d` | `#f1efea` | code, hovered rows |
| `border` | | `#31383f` | `#dcd9d1` | decorative separators |
| `control` | | `#6b7680` | `#82807a` | the border of inputs and secondary buttons |
| `text` | | `#eceae4` | `#1c2024` | text |
| `muted` | | `#a3abb2` | `#5a6169` | secondary text |
| `primary` | pasture | `#9ccc5a` | `#426b14` | the main action, the live thing |
| `on-primary` | | `#14171a` | `#ffffff` | text on `primary` |
| `link` | blue mountains | `#7fb2e5` | `#215f9e` | links and the focus ring |
| `success` | pasture | `#9ccc5a` | `#426b14` | what worked |
| `info` | blue mountains | `#7fb2e5` | `#215f9e` | what to know |
| `warning` | lentil | `#e8b83a` | `#855800` | what needs attention |
| `danger` | poppy | `#f0705c` | `#b5311f` | errors, destructive actions |

The rules, which are the Web Content Accessibility Guidelines' limits for text (4.5:1) and for the boundary of a control (3:1):

- `text`, `muted`, `link`, `primary`, `warning` and `danger` are at least 4.5:1 on `bg`, `surface` and `raised`.
- `on-primary` is at least 4.5:1 on `primary`.
- `control` is at least 3:1 on `bg`, `surface` and `raised`.
- `border` has no rule: it only ever draws a separator next to a `surface`, never the only thing that carries meaning.

`success` and `info` hold the same values as `primary` and `link`, so they follow the same rule, and `check.mjs` measures them as themselves.

## Type

Two stacks, no web font and no download, because the console loads nothing from outside its own server: `--sib-font-sans` is the system UI font, `--sib-font-mono` the system monospace one. Five sizes at most: 12, 14, 16, 20 and 28 px. Body text is 16 px with a 1.5 line height, table cells and labels 14, the page header 28 in `--sib-weight-bold`, secondary text 12 in `muted`. Nothing is set in italics and nothing is uppercased.

## Spacing, radii, focus

A 4 px base, and the token's number is the multiple: `--sib-space-1` is 4 px, `--sib-space-3` is 12, `--sib-space-12` is 48. The steps are 4, 8, 12, 16, 20, 24, 32, 40 and 48, and nothing in between. Page padding is 24, the gap inside a card 16, the gap between a label and its input 4, the gap between rows 8. Radii are `--sib-radius-sm` 3 for inputs, buttons and notices, `--sib-radius` 6 for cards and code blocks, and `--sib-radius-pill` for a status dot only. Two more tokens keep a size in one place: `--sib-control-height` 32, the height of a button and of an input, and `--sib-dot` 8, the size of a status dot.

The focus ring is `--sib-link` at 2 px, offset 2 px, on `:focus-visible` and nowhere else, so a mouse click does not draw it. It is never removed: an element that takes focus draws it.

## Components

Each component lists the tokens it may use and the one rule that keeps it honest. Everything else it needs comes from the scales above.

**Page header.** `text`, `muted`, `border`, `--sib-text-xl`, `--sib-space-6`. The title on the left, the page's own actions on the right, one `border` line under both. One `<h1>` per page, and the organization or project the page is about is in it.

**Button.** Three kinds. Primary: `primary` background, `on-primary` text, no border, and one per page. Secondary: `surface` background, `control` border, `text` label. Danger: `surface` background, `danger` border and label, and it is the only thing a destructive form may submit. All three are `--sib-control-height` tall, `--sib-radius-sm`, `--sib-text-sm`, `--sib-space-3` of horizontal padding. The rule: a button says what happens ("Create project", "Delete project"), never "OK", and a destructive one names the thing it destroys.

**Input.** `surface` background, `control` border, `text` value, `muted` placeholder, `--sib-radius-sm`, `--sib-control-height` tall, the label above it in `--sib-text-sm`. The rule: every input has a visible label, and an error is a `notice` above the form, never red text under the field.

**Table.** `surface` background, `border` row separators, `raised` on hover, a `--sib-weight-bold` header in `--sib-text-sm`, cells at `--sib-space-3` by `--sib-space-2`. Refs and keys are in `--sib-font-mono` and are never truncated, whatever the width: the table scrolls sideways instead. The rule: the first column is the thing's name and it links to the thing.

**Notice.** `raised` background with a 3 px left border in the color of its kind: `info`, `success`, `warning`, `danger`. `text` for the message, `--sib-radius-sm`, `--sib-space-3` of padding, and a symbol and a word before the text. The rule: a notice says what happened and what to do, and the color is never the only thing that says which kind it is.

**Status.** A `--sib-dot` dot in the color of the state and the state's word in `text`, both on one line. Ready is `success`, building is `warning`, failed is `danger`, paused is `muted`, and a deploy that is serving is `primary`. The rule: the word is always there, so the dot can be the only thing that is colored.

**Code block.** `raised` background, `--sib-font-mono`, `--sib-text-sm`, `--sib-radius`, `--sib-space-4` of padding, no syntax colors: a block holds a command to copy. The rule: one command per line, and a command that needs the project's ref has the real ref in it.

**Mark.** One flat color, `ridge-blue` (`#4a7fb5`), because an `<img>` cannot read a custom property and that tone is the one that reads on a dark and on a light page. No gradient, no outline, no second tone. The rule: it reads at 16 px, so it is one shape and at most one detail.

## The terminal

The `sibilla` CLI is written next (decision 0019). These are the decisions it follows, each with the reason it was taken.

**The 16 ANSI colors carry the meaning, never our own.** The CLI cannot know the background of the terminal it runs in, and the user's theme has already solved that problem for the 16 colors it defines: they are readable in that theme by construction. So success is green (SGR 32), warning yellow (33), error red (31), links and information cyan (36, because 34 is hard to read on many dark themes), a heading is bold (1), secondary text is dim (2, because 90 vanishes in some themes). Nothing else: no 256-color codes, no italics, no underline.

**The palette appears in the banner only.** `sibilla login` and `sibilla` with no arguments print the ridge and the word `sibilla`, the one place where our exact colors are worth the risk of a background we cannot see: 24-bit color when `COLORTERM` is `truecolor` or `24bit`, the ANSI colors above otherwise. Its two mid tones are `--sib-ridge-green` `#639036` and `--sib-ridge-blue` `#4a7fb5`, both at least 3:1 on black and on white, so the banner is legible on either terminal.

**Color never carries meaning alone.** Every state has a symbol and a word, so the output survives a pipe, a color-blind reader and a screenshot in a ticket. The symbols fall back to ASCII when the locale is not UTF-8, taking the first of `LC_ALL`, `LC_CTYPE` and `LANG` that is set. Text glyphs only, no emoji: an emoji is two columns wide in one terminal and one in another.

| State | ASCII | UTF-8 | Where |
|---|---|---|---|
| success | `+` | `✔` | a step that finished, in green |
| failure | `x` | `✖` | a step that failed, in red |
| warning | `!` | `⚠` | something to look at, in yellow |
| live | `*` | `●` | a deploy that is serving, in cyan |
| bullet | `-` | `•` | a list item, dim |

**Color is off** when `NO_COLOR` is set and not empty (["when present and not an empty string (regardless of its value), prevents the addition of ANSI color"](https://no-color.org)), when `TERM` is `dumb`, when the stream is not a terminal, and with `--json`. stdout and stderr are decided each on its own, so `sibilla projects > list.txt` writes a plain file and still colors a warning on the terminal.

**The result goes to stdout, everything else to stderr.** Progress, notices, errors and prompts go to stderr, so a pipe receives only what was asked for. With `--json`, stdout is exactly one JSON document and stderr carries no spinner; an error is `{"error":{"message":"...","hint":"..."}}` on stderr, with `hint` only when there is one to give.

**The spinner is a small ridge moving sideways**, on stderr, one line, only on a terminal that is not `dumb`; otherwise each step prints one plain line when it starts and one when it ends, so a CI log reads as a list. `NO_COLOR` keeps the spinner, without color. It has an ASCII fallback.

**Tables** have no box drawing, two spaces between columns, a bold header, and refs and ids are never truncated. When stdout is not a terminal the columns are the same and the color is gone: the table is meant to be read by a person, and a program wants `--json`.

**An error is two lines**: what failed, then what to do next. Lower case after `error:`, no stack, no exclamation mark.

**Exit codes** are 0 for success, 1 for a failure and 2 for wrong usage. A command passed through to the official Supabase CLI exits with that CLI's own code, and its output is never restyled: we wrap it, we do not repaint it.

**A prompt appears only when stdin is a terminal**, and a token is typed without echo. Otherwise the command fails with exit code 2 and names the flag that would have answered the question.

### The banner

```
        /\                     /\
       /  \        /\         /  \
      /    \      /  \       /    \
     /      \____/    \_____/      \
    /_______________________________\
             ( sibilla )
```

The two peaks are Monte Vettore and Monte Sibilla, and the gap between them is the cave: the mark opens the same cave at its foot.

### `sibilla login`

```
$ sibilla login
        /\                     /\
       /  \        /\         /  \
      /    \      /  \       /    \
     /      \____/    \_____/      \
    /_______________________________\
             ( sibilla )

platform address  https://sibilla.example.com
access token
+ signed in as marco@example.com, organization personal
```

The two prompts go to stderr and the token is typed without echo; `--address` and `--token` answer them without a terminal.

### `sibilla projects`

```
$ sibilla projects
NAME   REF                   STATUS  URL
notes  kxwqnbrmtzvphlgdacfe  ready   https://kxwqnbrmtzvphlgdacfe.sibilla.example
notes  pmvbcrkztlqshdawgxfe  build   https://pmvbcrkztlqshdawgxfe.sibilla.example
```

`ready` is green and `build` yellow, and the status word is there even when the color is not.

### A step, running and finished

On a terminal, `sibilla deploy` overwrites one line while it works and replaces it with the result:

```
▂▄▁▁▁▁ deploying notes
+ notes is live at https://notes.sibilla.example
```

Off a terminal the same two steps are two plain lines, which is what a CI log should hold:

```
deploying notes
notes is live at https://notes.sibilla.example
```

### An error

```
$ sibilla deploy .
error: the project notes is not ready yet, its first deploy is still running
       run sibilla projects to watch it, or wait a minute and try again
```

The exit code is 1. Nothing is printed on stdout.

### The same error under `--json`

```
$ sibilla deploy . --json
{"error":{"message":"the project notes is not ready yet, its first deploy is still running","hint":"run sibilla projects to watch it, or wait a minute and try again"}}
```

On stderr, one document, and the exit code is still 1.

## Voice

A message says what happened and what to do, in that order, in plain words. It names the project by its name and its ref, spelled out, because a person copies them into another command: `the project notes (pmvbcrkztlqshdawgxfe) is not ready yet`. It says "we" for the platform and "you" for the person. It never says "oops", never jokes about a failure, never explains what a status code means, and never carries the theme: the mountains are in the colors and the banner, not in a sentence. A success line is one line, an error is two, and a hint points at a command the person can run.

## For Marco

1. **The main action.** We chose pasture green, as Supabase does, because that is what its users expect a primary button to be, and it is our own hue. The alternative is the blue mountains: distinct, but then green means nothing in particular.
2. **Dark first.** We chose dark as the default and light behind `prefers-color-scheme`. The alternative is to follow the system preference both ways, which is what most tools do now, but the dark palette is the one we designed first.
3. **The 16 ANSI colors in the CLI.** We chose them over our own colors because the CLI cannot know the terminal's background. The alternative is 24-bit everywhere, which is beautiful on the terminal we tested and unreadable on someone else's.
4. **The mark.** We chose the ridge with the cave's opening at its foot. The alternative is a letter `S`, which is what every platform does and reads as nothing at 16 px.
5. **`muted` at 7.7:1 in the dark theme** is more contrast than secondary text needs. We kept it because it also carries timestamps and refs, which people read. The alternative is to push it down to 4.5 and let it recede.

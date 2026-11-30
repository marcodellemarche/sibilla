# The design system

The values live in `tokens.css`, this page says what they are for; `check.mjs` fails when the two disagree or a pair of colors stops being readable. `preview.html` shows all of it in a browser, `terminal-preview.sh` shows the terminal part in a terminal.

## The idea

Sibilla looks like the Sibillini: limestone and cave dark for the surfaces, the blue of the far mountains for the main action and the links, pasture green for what worked, lentil and poppy for what went wrong. It is dark first and compact, because people come from Supabase and should find their way around without learning a new console: one color for the one action that matters, gray surfaces, small radii, monospace for refs and keys. What we refuse is Supabase's identity: never its name, never its logo, and a main action and a green at least 40 degrees of hue away from its brand green (hue 153). The palette's own colors are `--sib-` custom properties, and they appear in one other place only: the terminal banner.

Where the names come from, all of it from the pages linked here:

- The Sibillini are mostly limestone, and their highest peak is Monte Vettore at 2476 m. The chain is named after Monte Sibilla, 2173 m, whose cave the legend makes the home of the Apennine Sibyl. Beech woods below, pastures above: [it.wikipedia.org/wiki/Monti_Sibillini](https://it.wikipedia.org/wiki/Monti_Sibillini). Hence `bg` is the cave, `success` the pasture.
- Leopardi calls them "quei monti azzurri" in *Le ricordanze* ([it.wikisource.org](<https://it.wikisource.org/wiki/Canti_(1835)/Le_ricordanze>)), so `primary` and `link` are the blue mountains.
- The plain of Castelluccio flowers between the end of May and the beginning of July, mostly poppies, cornflowers and daisies, and grows lentils ([it.wikipedia.org/wiki/Castelluccio_di_Norcia](https://it.wikipedia.org/wiki/Castelluccio_di_Norcia)). Hence `danger` is the poppy and `warning` the lentil.

Supabase's brand green is `--brand-default: 153.1deg 60.2% 52.7%` in its dark theme and `152.9deg 60% 52.9%` in its light one, so hue 153 ([dark.css](https://github.com/supabase/supabase/blob/master/packages/ui/build/css/themes/dark.css), `light.css` next to it). Our main action is hue 210 in both themes, our green hue 85.3 in the dark theme and 88.3 in the light one.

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
| `primary` | blue mountains | `#7fb2e5` | `#215f9e` | the main action |
| `on-primary` | | `#14171a` | `#ffffff` | text on `primary` |
| `link` | blue mountains | `#7fb2e5` | `#215f9e` | links and the focus ring |
| `success` | pasture | `#9ccc5a` | `#426b14` | what worked, the live thing |
| `info` | blue mountains | `#7fb2e5` | `#215f9e` | what to know |
| `warning` | lentil | `#e8b83a` | `#855800` | what needs attention |
| `danger` | poppy | `#f0705c` | `#b5311f` | errors, destructive actions |

The rules, which are the Web Content Accessibility Guidelines' limits for text (4.5:1) and for the boundary of a control (3:1):

- `text`, `muted`, `link`, `primary`, `success`, `info`, `warning` and `danger` are at least 4.5:1 on `bg`, `surface` and `raised`.
- `on-primary` is at least 4.5:1 on `primary`.
- `control` is at least 3:1 on `bg`, `surface` and `raised`.
- `border` has no rule: it only ever draws a separator next to a `surface`, never the only thing that carries meaning.

`primary`, `link` and `info` hold the same values: a button is told from a link by its shape, never by its color.

## Type

Two stacks, no web font and no download, because the console loads nothing from outside its own server: `--sib-font-sans` is the system UI font, `--sib-font-mono` the system monospace one. Five sizes at most: 12, 14, 16, 20 and 28 px. Body text is 16 px with a 1.5 line height, table cells and labels 14, the page header 28 in `--sib-weight-bold`, secondary text 12 in `muted`. Nothing is set in italics and nothing is uppercased.

## Spacing, radii, focus

A 4 px base, and the token's number is the multiple: `--sib-space-1` is 4 px, `--sib-space-3` is 12, `--sib-space-12` is 48. The steps are 4, 8, 12, 16, 20, 24, 32, 40 and 48, and nothing in between. Page padding is 24, the gap inside a card 16, the gap between a label and its input 4, the gap between rows 8. Radii are `--sib-radius-sm` 3 for inputs, buttons and notices, `--sib-radius` 6 for cards and code blocks, and `--sib-radius-pill` for a status dot only. Two more tokens keep a size in one place: `--sib-control-height` 32, the height of a button and of an input, and `--sib-dot` 8, the size of a status dot.

The focus ring is `--sib-link` at 2 px, offset 2 px, on `:focus-visible` and nowhere else, so a mouse click does not draw it. It is never removed: an element that takes focus draws it.

## Components

Each component lists the tokens it may use and the one rule that keeps it honest. Everything else it needs comes from the scales above.

**Site header.** The mark at 16 px, the word `Sibilla` in `--sib-weight-bold`, then on the right the person's email in `muted`, the access tokens link and Sign out, all in `--sib-text-sm`, on one `border` line. It is on every page a signed-in person sees. The rule: the mark and the word link back to the organization's projects, so a person is never stuck.

**Page header.** `text`, `muted`, `border`, `--sib-text-xl`, `--sib-space-6`. The title on the left, the page's own actions on the right, one `border` line under both. One `<h1>` per page, and the organization or project the page is about is in it.

**Project header.** The header of every page of a project, the same on each: the project's name in `muted` at `--sib-text-sm` over the page's name at `--sib-text-xl`, both in the `<h1>`, the project's status beside them, then the page's tabs and actions on the right, one `border` line under all of it, edge to edge over the page. While the project is read the name and the status are blanks of their size in `raised`, never the ref. The overview draws the ridge behind it. The rule: the header never moves when the project or the page changes.

**Menu.** A button that opens a list over the page: `surface`, a `control` border, `--sib-radius`, items at `--sib-text-sm` with `raised` under the hovered or focused one, the checked one in `--sib-weight-bold` with a `primary` mark on its left. It opens in 120 ms and not at all with reduced motion. The rule: it is the browser's menu-button pattern, so the keyboard does everything the mouse does.

**Button.** Three kinds. Primary: `primary` background, `on-primary` text, no border, and one per page. Secondary: `surface` background, `control` border, `text` label. Danger: `surface` background, `danger` border and label, and it is the only thing a destructive form may submit. All three are `--sib-control-height` tall, `--sib-radius-sm`, `--sib-text-sm`, `--sib-space-3` of horizontal padding. The rule: a button says what happens ("Create project", "Delete project"), never "OK", and a destructive one names the thing it destroys.

**Input.** `surface` background, `control` border, `text` value, `muted` placeholder, `--sib-radius-sm`, `--sib-control-height` tall, the label above it in `--sib-text-sm`. The rule: every input has a visible label, and an error is a `notice` above the form, never red text under the field.

**Table.** `surface` background, `border` row separators, `raised` on hover, a `--sib-weight-bold` header in `--sib-text-sm`, cells at `--sib-space-3` by `--sib-space-2`. Refs and keys are in `--sib-font-mono` and are never truncated, whatever the width: the table scrolls sideways instead. The rule: the first column is the thing's name and it links to the thing.

**Notice.** `raised` background with a 1 px border on all four sides in the color of its kind: `info`, `success`, `warning`, `danger`. `text` for the message, `--sib-radius-sm`, `--sib-space-3` of padding, and the kind's word in bold before the text. The rule: a notice says what happened and what to do, and the color is never the only thing that says which kind it is.

**Status.** A `--sib-dot` dot in the color of the state and the state's word in `text`, both on one line, with the words the console already shows:

| Word | Color | Means |
|---|---|---|
| `healthy` | `success` | serving |
| `live` | `success` | a deploy that is serving |
| `site only` | `success` | a project with no backend, serving its site |
| `ready` | `success` | a site's custom domain with its certificate, serving |
| `waiting` | `info` | a custom domain waiting for its DNS record or its certificate |
| `coming up` | `info` | being installed, doing what it should |
| `upgrading` | `info` | being changed, doing what it should |
| `going down` | `info` | being deleted, doing what it should |
| `removing backend` | `info` | its backend being taken down, the project and its site staying |
| `pending` | `info` | an image deploy whose app is starting, not live yet |
| `waiting for restore` | `warning` | a project whose backend is gone from the server, waiting for a restore into its ref |
| `failed` | `danger` | something went wrong and someone has to look |
| `removed` | `muted` | gone |

The rule: the word is always there, so the dot can be the only thing that is colored, and nothing that is on its way is painted as a warning: `warning` is for what needs attention.

**Code block.** `raised` background, `--sib-font-mono`, `--sib-text-sm`, `--sib-radius`, `--sib-space-4` of padding, no syntax colors: a block holds a command to copy. The rule: one command per block, wrapped with a trailing backslash where it would not fit, and a command that needs the project's ref has the real ref in it.

**Mark.** One flat color, `ridge-blue` (`#4a7fb5`), because an `<img>` cannot read a custom property and that tone is the one that reads on a dark and on a light page. No gradient, no outline, no second tone. The rule: it reads at 16 px, so it is one shape and at most one detail.

## The terminal

The `sibilla` CLI is written next (decision 0019). These are the decisions it follows, each with the reason it was taken.

**The 16 ANSI colors carry the meaning, never our own.** The CLI cannot know the background of the terminal it runs in, and the user's theme has already solved that problem for the 16 colors it defines: they are readable in that theme by construction. So success and the live thing are green (SGR 32), warning yellow (33), error red (31), what is on its way and links cyan (36, because 34 is hard to read on many dark themes), a heading is bold (1), secondary text is dim (2, because 90 vanishes in some themes). Nothing else: no 256-color codes, no italics, no underline.

**The palette appears in the banner only.** `sibilla login` prints the ridge and the word `sibilla` on stderr, and `sibilla` with no arguments prints them on stdout above the help; nothing prints them when that stream is not a terminal or with `--json`, because a picture is for a person. It is the one place where our exact colors are worth the risk of a background we cannot see: 24-bit color when `COLORTERM` is `truecolor` or `24bit`, the ANSI colors above otherwise. Its two mid tones are `--sib-ridge-green` `#639036` and `--sib-ridge-blue` `#4a7fb5`, both at least 3:1 on black and on white, so the banner is legible on either terminal.

**Color never carries meaning alone.** Every state has a symbol and a word, so the output survives a pipe, a color-blind reader and a screenshot in a ticket. The symbols fall back to ASCII when the locale is not UTF-8, taking the first of `LC_ALL`, `LC_CTYPE` and `LANG` that is set. Text glyphs only, no emoji: an emoji is two columns wide in one terminal and one in another.

| State | ASCII | UTF-8 | Where |
|---|---|---|---|
| success | `+` | `✓` | a step that finished, in green |
| failure | `x` | `✗` | a step that failed, in red |
| warning | `!` | `!` | something to look at, in yellow |
| live | `*` | `●` | a deploy that is serving, in green |
| bullet | `-` | `•` | a list item, dim |

`✓` and `✗` (U+2713 and U+2717) are text glyphs; `✔`, `✖` and `⚠` also have an emoji form, which some terminals draw in color and at another width. Warning has no second glyph for the same reason: `!` is the whole symbol.

**Color is off** when `NO_COLOR` is set and not empty (["when present and not an empty string (regardless of its value), prevents the addition of ANSI color"](https://no-color.org)), when `TERM` is `dumb`, when the stream is not a terminal, and with `--json`. stdout and stderr are decided each on its own, so `sibilla projects > list.txt` writes a plain file and still colors a warning on the terminal.

**The result goes to stdout, everything else to stderr.** Progress, notices, errors and prompts go to stderr, so a pipe receives only what was asked for. With `--json`, stdout is exactly one JSON document and stderr carries no spinner; an error is `{"error":{"message":"...","hint":"..."}}` on stderr, with `hint` only when there is one to give.

**The spinner is a small symmetric ridge moving sideways** (`▂▅▂▁▁▁` and its shifts), on stderr, one line, 0.1 s a frame until the step ends, only on a terminal that is not `dumb`; otherwise each step prints one plain line when it starts and one when it ends, so a CI log reads as a list. `NO_COLOR` keeps the spinner, without color. It has an ASCII fallback.

**Tables** have no box drawing, two spaces between columns, a bold header, and refs and ids are never truncated. When stdout is not a terminal the columns are the same and the color is gone: the table is meant to be read by a person, and a program wants `--json`.

**An error is two lines**: what failed, then what to do next. Lower case after `error:`, no stack, no exclamation mark.

**Exit codes** are 0 for success, 1 for a failure and 2 for wrong usage. A command passed through to the official Supabase CLI exits with that CLI's own code, and its output is never restyled: we wrap it, we do not repaint it.

**A prompt appears only when stdin is a terminal**, and a token is typed without echo. Otherwise the command fails with exit code 2 and names the flag that would have answered the question.

### The banner

```
        /\
       /  \  /\
      /    \/  \_      sibilla
   __/   _       \__
  /_____/ \_________\
```

Monte Sibilla's ridge, the same silhouette as the mark: one summit, a lower shoulder, the cave's arch off center at the foot. Five lines and 40 columns at most, so it fits any terminal. The base is `ridge-green` (the pasture) and the rest `ridge-blue`.

### `sibilla login`

```
$ sibilla login
        /\
       /  \  /\
      /    \/  \_      sibilla
   __/   _       \__
  /_____/ \_________\

platform address  https://sibilla.example.com
access token
✓ signed in as marco@example.com
```

The banner and the two prompts go to stderr, and the token is typed without echo; `--address` and `--token` answer them without a terminal.

### `sibilla projects`

```
$ sibilla projects
NAME   REF                   STATUS     URL
notes  kxwqnbrmtzvphlgdacfe  healthy    https://kxwqnbrmtzvphlgdacfe.sibilla.example
tasks  pmvbcrkztlqshdawgxfe  coming up  https://pmvbcrkztlqshdawgxfe.sibilla.example
atlas  rtbqwnkzmvlsxhdaepfc  upgrading  https://rtbqwnkzmvlsxhdaepfc.sibilla.example
```

`healthy` is green and the two on their way are cyan, and the status word is there even when the color is not.

### A step, running and finished

On a terminal, `sibilla deploy` overwrites one line while it works and replaces it with the result, and the whole exchange is on stderr, so a pipe receives nothing. A site answers on its own host, `<ref>.site.<domain>` (decision 0020), and the result names the project, the number of the deploy that is live and the address the API answered with:

```
▂▅▂▁▁▁ deploying notes
✓ notes (deploy 4) is live at https://kxwqnbrmtzvphlgdacfe.site.sibilla.example
```

The finished step uses the UTF-8 check mark when the locale is UTF-8, and `+` otherwise. Off a terminal the same two steps are two plain lines, which is what a CI log should hold. A script wants `--json`, which prints the same facts as one document on stdout.

```
deploying notes
notes (deploy 4) is live at https://kxwqnbrmtzvphlgdacfe.site.sibilla.example
```

`sibilla rollback` prints the same one line, with the number it moved to and no step of its own, because a rollback moves one row and is visible at once:

```
$ sibilla rollback
✓ notes (deploy 3) is live at https://kxwqnbrmtzvphlgdacfe.site.sibilla.example
```

### An error

```
$ sibilla deploy dist
error: the project tasks (pmvbcrkztlqshdawgxfe) is not ready yet
       run sibilla projects to watch it, or wait a minute and try again
```

A folder the platform would refuse is refused before anything is sent, and every path is named in one error:

```
$ sibilla deploy dist
error: the folder holds 2 paths a deploy cannot take: .env: a deploy cannot hold a file or a folder whose name starts with a dot, assets/link: only regular files can be deployed
       take them out of the built folder and run sibilla deploy again
```

The exit code is 1. Nothing is printed on stdout.

### The same error under `--json`

```
$ sibilla deploy dist --json
{"error":{"message":"the project tasks (pmvbcrkztlqshdawgxfe) is not ready yet","hint":"run sibilla projects to watch it, or wait a minute and try again"}}
```

On stderr, one document, and the exit code is still 1.

## Voice

A message says what happened and what to do, in that order, in plain words. It names the project by its name and its ref, spelled out, because a person copies them into another command: `the project tasks (pmvbcrkztlqshdawgxfe) is not ready yet`. It never says "oops", never jokes about a failure, never explains what a status code means, and never carries the theme: the mountains are in the colors and the banner, not in a sentence. A success line is one line, an error is two, and a hint points at a command the person can run.

## What Marco decided (2026-11-23)

1. The main action is the blue mountains, not the pasture green: it sets us apart from Supabase.
2. Dark when the browser states no preference; `tokens.css` follows the system preference both ways.
3. The CLI uses the 16 ANSI colors, because it cannot know the terminal's background.
4. The mark stays Monte Sibilla's ridge with the cave's arch at its foot, one flat `ridge-blue`.

The console and the preview page still look poor and need a real design pass later (`../roadmap.md`, Later).

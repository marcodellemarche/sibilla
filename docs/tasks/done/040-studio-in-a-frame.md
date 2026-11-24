# 040: Studio in a frame, looking like the console

## Goal

A page of the console can show a project's stock Studio in a frame, signed in, on the page it asks for, without Studio's header, icon menu and logo and with our colors. The same address opened in a tab of its own stays the whole Studio. No other origin can frame it.

## Context

Read `docs/decisions/0021-console-react-studio-inside.md`, `spikes/console-react/FINDINGS.md` (question 3 and "The planner's review"), `docs/spec/console.md` ("Studio") and `docs/design/tokens.css`. The proxy is `proxyStudio` in `cmd/sibilla-api/studio.go`; the hand-off is `POST /platform/projects/{ref}/studio-ticket` and `/_sibilla/enter` on the Studio host.

Facts the planner verified on 2026-11-24 with the pinned Studio (`STUDIO` in `deploy/versions.env`):

- Studio answers every page with `X-Frame-Options: DENY` and `Content-Security-Policy: frame-ancestors 'none';`.
- A Studio page is found at `/project/default/...`: `editor`, `sql/new`, `database/policies`, `auth/users`, `storage/files`, `functions`, `realtime/inspector`.
- The console and Studio are on the same site, so the `SameSite=Lax` cookie is sent in the frame. So is it in a frame of any other host of the domain, a project's own site included, which runs tenant code: whoever may frame Studio has to be named.
- The theme is `localStorage.theme`, `dark` or `light`. The colors come from CSS variables on `[data-theme="dark"], .dark`: `--hue` (157.5), `--chroma`, `--surface`, `--primary`, `--primary-solid`, `--primary-solid-hover`, `--primary-solid-foreground`, `--brand-default` and `--brand-200` to `--brand-600` (`hsl` components). `--hue: 248`, `--chroma: .014` and `--surface: .2` give our dark backgrounds.
- These rules hid what is Studio's own: `header.h-11`, `div.group.peer:has(> div > [data-sidebar="sidebar"])` (the icon menu) and `div.fixed.bottom-4.right-4` (the promotion card). The menu inside a section stays.
- Every browser we support sends `Sec-Fetch-Dest: iframe` when it loads a page into a frame, and `document` in a tab.

## Scope

1. **The page asked for.** The ticket route takes an optional JSON body `{"path": "/project/default/..."}`. The path is kept with the ticket on the server and `/_sibilla/enter` redirects to it instead of `/`; nothing in the address the browser sees can choose where it goes. A path is accepted only when it starts with `/project/default`, followed by nothing or by `/`, holds plain segments (letters, digits, `-`, `_`), at most 200 bytes, no query, no fragment, no percent sign. Anything else is 400. No body, or no path, is `/` as today.
2. **Who may frame it.** On every answer of a Studio host, the API's own pages included, `X-Frame-Options` is dropped and the policy's `frame-ancestors` is replaced with the console's origin, exactly (with the port of the platform's public URL when it has one). An answer with no policy gets one with that directive only. The rest of an upstream policy is kept, several `Content-Security-Policy` headers included.
3. **The look, in a frame only.** When the request carries `Sec-Fetch-Dest: iframe` and the answer is HTML with status 200, the proxy inserts, right after the opening `<head ...>` tag, a script that sets `localStorage.theme` to `dark` when it is not set, and a stylesheet. Both are files embedded in the API, served on the Studio host under `/_sibilla/` with a content hash in the name, `immutable`, and the right type. The stylesheet hides Studio's parts and sets the variables above; its colors are the dark values of `docs/design/tokens.css`, and a Go test fails when they drift. Upstream is asked for an uncompressed body for such a request and no conditional headers are sent; `Content-Length`, `ETag` and `Content-Encoding` of the answer are made right. Nothing is buffered beyond the first 64 KiB, where the tag has to be: when it is not there the page passes through unchanged and one line is logged. Every HTML answer carries `Vary: Sec-Fetch-Dest`. WebSockets and streaming answers stay as they are.
4. **Go tests** beside `TestStudio...`: each rule above, the refused paths one by one, two chunks that split the `<head` tag, a compressed upstream, a page with no head, a 304 and a redirect left alone, a `document` request untouched byte for byte, `frame-ancestors` with a policy, without one and with two, and that a path in the query of `/_sibilla/enter` changes nothing.
5. **A real browser in the e2e suite.** Add Playwright to `e2e/`, pinned, Chromium only, its browser under `.cache/` (a download on first use, documented in `docs/testing.md`; CI gets the install step). `e2e/test/studio-frame.test.ts`, on both targets: from a page of the console's origin, frame Studio through a ticket for `editor` and check that the table list shows a table of the project, that no visible element is Studio's header, icon menu or logo, and that the primary button has our blue as computed color; open each of the seven pages above and check the frame's final path and a word that only that page's content has (not its menu); open the same address in a tab and check that the header and the icon menu are there; from another host of the domain (the project's site, with a deployed page that frames Studio) check that the frame is refused. The check for what is hidden must fail when the stylesheet's rules are removed: prove it once and say so in the report.
6. **Docs**: `docs/spec/console.md` (Studio), `docs/architecture/` if it describes the proxy, `docs/testing.md`, and a note next to the Studio pin in `deploy/versions.env` that an upgrade has to pass this test.

## Out of scope

- The console: no page of it changes.
- Changing the Studio image, its environment or the Envoy configuration.
- Light theme.
- `docs/status.md`, `docs/handoff.md`, `docs/backlog.md`, `docs/roadmap.md` (the planner's).

## Acceptance criteria

- [ ] Everything in Scope, with `make check` and `make e2e` green from scratch, and the whole suite's count in the report.
- [ ] `go test -race ./cmd/sibilla-api` passes.
- [ ] No new Go dependency. In `e2e/` only Playwright is added.
- [ ] Seven deliberate breaks each fail a named test: `frame-ancestors` left as `'none'`, removed, set to every host of the domain; the path taken from the query; the stylesheet added to a `document` request; the hidden header shown; a compressed answer edited as if it were plain.

## Verification

```sh
make check
go test -race ./cmd/sibilla-api
make e2e
make env-down
```

Other containers on this machine (`kind-control-plane`, `ctlptl-registry`) are not yours. `make env-up` takes about 10 minutes. Never use `pkill -f` with a word that is in your own command line: kill by pid. Commit on the current branch as soon as something works, short English subjects, no trailers, no push.

## Report

What was done, what was not, each break with the test that caught it, the number of tests, anything surprising about Studio's markup, and what an upgrade of the Studio image will most likely break.

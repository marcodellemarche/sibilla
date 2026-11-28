# 065: The tour's addresses without a `#`

## Goal

The console tour's pages have plain addresses like `/sibilla/access-tokens`, as in the real console, instead of `/sibilla/#/access-tokens`, on GitHub Pages and on any static host that serves a `404.html` for unknown paths.

## Context

- Task 064 built the tour (`make demo`, `dist/demo/`) with relative asset paths and a hash router, because a static host has no fallback for deep links (`cmd/sibilla-console/web/src/main.tsx`, `vite.config.ts` and its `tourFiles` plugin, `e2e/demo/console-demo.test.ts`). It is published from the `gh-pages` branch at `https://marcodellemarche.github.io/sibilla/`.
- GitHub Pages serves a site's `404.html` for any path that is not a file, keeping the address in the browser. A copy of `index.html` as `404.html` starts the console on any address; the console then reads the path. The HTTP status of such a first load is 404, which is acceptable for a tour.
- For that to work, the tour's assets must load from an absolute base, not relative paths.

## Scope

1. `make demo` builds with an absolute base taken from `DEMO_BASE` (default `/sibilla/`, the GitHub Pages path), writes `404.html` as a copy of `index.html`, and the tour uses a browser router with that base (`import.meta.env.BASE_URL`). The production console is unchanged.
2. Every in-tour link, the mark, the Studio stills and the demo bar's links work under the base.
3. The demo test's static server serves `404.html` for unknown paths under the base, like GitHub Pages; the test opens a deep address directly (for example `<base>projects/<ref>/site`) and after a reload, and every address it checks has no `#`.
4. `docs/handoff.md`'s line on the tour and `docs/testing.md` say `DEMO_BASE`.

## Acceptance criteria

- [ ] `make demo-test` passes, including a deep address opened directly and a reload on one.
- [ ] The production console's bundle is unchanged in behaviour (its router and paths), and holds no demo code.
- [ ] `make check` passes.

## Verification

```sh
make check
make demo-test
```

## Report

What was done, the test results.

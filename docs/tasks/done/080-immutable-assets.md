# 080: Long caching for a site's fingerprinted files

## Goal

A site's files whose name carries a content hash are served as cacheable for a year, so browsers and a CDN in front of the site keep them instead of asking again on every use. Everything else is revalidated as today.

## Context

- `docs/spec/sites.md`, "The response": every file is `public, max-age=0, must-revalidate`, so a rollback is visible on the next request. The server is `cmd/sibilla-api/serve-sites.go` and `serve-sites-file.go`.
- A site built by Vite names its assets `assets/<name>-<hash>.<ext>` (for example `assets/index-Uesefh68.js`, an 8 character base64url-like hash); Next.js static exports put them under `_next/static/`; other bundlers use `<name>.<hash>.<ext>` with a hex hash. With a CDN in front (Cloudflare on the owner's sites), `max-age=0, must-revalidate` means the edge keeps nothing.
- Apps (image deploys) set their own headers and are out of this.

## Scope

1. A file is fingerprinted when its path is under `_next/static/`, or its base name matches a hash pattern of at least 8 characters right before the extension (Vite's `-<hash>`, and `.<hash>` with a hex hash), and it is not an HTML file. Keep the rule small, documented and tested with real names from Vite, Next.js, webpack and esbuild outputs, plus names that must not match (`index.html`, `logo.png`, `manifest.webmanifest`, `sw.js`, `robots.txt`, a word of 8 letters like `analytics.js`).
2. Fingerprinted files get `Cache-Control: public, max-age=31536000, immutable`; the rest keep today's header. ETag, 304 and Range stay as they are.
3. A rollback still shows at once: the HTML that names the files is revalidated, and a fingerprinted name never changes content. Say so in the spec.
4. Tests in `serve-sites_test.go` (or a new file) for the rule and the header; the existing site e2e checks keep passing (do not run them).
5. Docs: `docs/spec/sites.md` "The response"; decision 0020 "Caching" gets a one-line update.

## Out of scope

Apps, the platform's own console, any setting for owners.

## Verification

Only `make check`. Never run `make e2e`, env-up, box or upgrade suites: another run holds the environment. Branch `task/080-immutable-assets`, small commits, plain imperative subjects, no trailers.

## Report

The rule, the names tested, `make check` result.

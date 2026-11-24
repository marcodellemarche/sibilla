# 039: The console's Site page

## Goal

The console shows a project's site: where it answers, which deploy is live, the list of its deploys, and a button that makes another one live. The console's pages take their colors, type and spacing from `docs/design/tokens.css`, and no page names an address that is only right on the local environment.

## Context

- The console is `cmd/sibilla-console` (Go, `html/template`, plain forms, no JavaScript; decision 0014, `docs/spec/console.md`). It calls the platform API with the signed-in user's token (`api.go`), and its tests run against `fake_api_test.go`.
- The platform side is done and does not change: `docs/spec/sites.md`, section "Routes", and `cmd/sibilla-api/sites.go`. `GET /platform/projects/{ref}/site` answers `{"url", "live", "deploys": [{"number", "created_at", "created_by", "files", "bytes", "live"}]}`, newest first, at most 100 (`live` can be a number that is not among them, `created_by` can be null). `POST .../site/rollback` takes `{"number": n}`. Both answer 409 while the project is not healthy.
- Names decided by the owner: the menu entry and the page are "Site", the list inside it is titled "Deploys", a deploy is shown by its number ("deploy 4"). No redesign of the console in this task: same Go templates, same layout, only the tokens and what the new page needs.
- The design system is `docs/design/system.md` (read "Components" and "Voice"); `docs/design/preview.html` has working CSS for each component, `docs/design/check.mjs` is the `design tokens` step of `make check`.
- `deploy/charts.go` is the precedent for embedding files that live outside `cmd/`: a Go package next to the files.
- `SIBILLA_CONSOLE_URL` (`deploy/platform.yaml`) is the console's public URL, `https://console.<domain>[:port]`: `https://console.sibilla.localhost:18443` locally, no port on a server. `internal/config/address.go` already derives a project's URL from a platform address.
- Known defects of today's pages, all in what this task touches:
  - `project.html` and `projects.html` hard-code `http://<ref>.sibilla.localhost:18000`, and `project.html` says `supabase --profile sibilla-local`.
  - The `?notice=` and `?error=` a redirect carries are put in `Data` by the handlers, but the layout reads them from the page, so nobody ever sees them. They should not be in the address either: anyone can write a link that makes the console say anything.
  - `error.html` shows its message twice.
  - `formatTime` prints the pod's local time without a zone.
  - `api.go` puts a ref, as decoded from the address, unescaped in the path of the API request.

## Scope

1. **Addresses.** The console reads the platform's address out of `SIBILLA_CONSOLE_URL`, which becomes required: `https://console.<domain>[:port]`, anything else stops it at startup with a message that says what is expected. A project's URL comes from it everywhere. The project page's CLI section uses our CLI with the real address and ref (`sibilla login --address ...`, then linking the project; check the exact form in `docs/spec/cli.md`), one command per block.

2. **The Site page**, `GET /projects/{ref}/site`.
   - A small menu on the project page and on this one, two entries, "Project" and "Site", the current one marked with `aria-current="page"`.
   - The `<h1>` names the project. Then the site's address, a link only when something is live; then which deploy is live, with when, who, how many files and how big.
   - "Deploys": number, deployed at, by, files, size; the live one carries the status component with the word `live`. Every other row has a form with one button: "Roll back to deploy 3" when it is below the live one, "Make deploy 5 live" when it is above or nothing is live. Sizes in B, KiB, MiB with one decimal at most; times in UTC and saying so; a null `created_by` reads `unknown`. When the list holds 100 rows, a line says that only the latest 100 are listed. A live deploy that is not in the list is still named by its number.
   - Nothing deployed yet: no table, a sentence and the commands.
   - "Deploy from your machine": `sibilla login --address <platform>`, `sibilla deploy dist --project <ref>` and `sibilla rollback --project <ref>`, with the real address and ref, one command per block, and one sentence saying `dist` is the built folder.
   - A project that is not healthy: the page answers 200 with the project's status and one notice saying the site shows up when the project is healthy; no commands that would fail. A ref the user cannot see: the API's 404 as any other page shows it.

3. **The rollback**, `POST /projects/{ref}/site/rollback` with `csrf` and `number`.
   - No confirmation: a rollback is undone by a rollback. Success and refusal both redirect (303) to the Site page, which shows one notice, once: `deploy 3 is live`, or the API's own message (400, 404, 409).
   - A number that is not a whole number from 1 is refused without calling the API.
   - No answer, or a 5xx: the notice says that the rollback may have happened and that the list shows which deploy is live. A 401 ends the session as everywhere.
   - The rollback is never sent twice by us.

4. **Notices that survive a redirect** live in the session, are shown once on the next page that session renders, and replace `?notice=` and `?error=` in every handler that uses them. Two requests of one session at the same time are safe. A page never shows text taken from its own query string.

5. **Tokens.** `tokens.css` and `mark.svg` are embedded from `docs/design` (a Go package there, as `deploy/charts.go`), not copied. The console serves them and its own stylesheet under `/static/`, without a session, with the right `Content-Type`, `nosniff`, and revalidated on use (an `ETag`, answered with 304). `layout.html` has no `<style>` left. The stylesheet uses the tokens only (colors, type, spacing, radii, focus ring) and the components of `system.md` that the pages already have: site header with the mark, page header, button kinds, input, table in its own sideways scroll, notice kinds, status, code block. One primary button per page at most, the danger kind for what deletes or revokes. Pages keep their present structure.
   - `check.mjs` also refuses a color written in the console's stylesheet or in its templates (the same rule as `preview.html`), and a `style` attribute or a `<style>` block in a template. `make check` fails with the file and the line.
   - `system.md`, Status table: one more row, `live`, `success`, a deploy that is serving.

6. **The CLI's hint.** For a deploy number that does not exist, `sibilla rollback` points at the project's Site page on the console, with the full address (`internal/config.Address` has the console's). Update `docs/spec/cli.md` if it says otherwise.

7. **Refs in paths**: everything `api.go` puts in a request path is escaped.

8. **End to end.** A new file after `test/sibilla-deploy.test.ts` in `e2e/run.ts`, on the suite's project, with the `Browser` of `e2e/src/console.ts`: at least two deploys made with the `sibilla` CLI; the project page links to the Site page; the page lists both by number with the person's email, says which one is live and links the address; the form brings the earlier one live and the site host serves that deploy's bytes; the notice is there once and gone after a reload; the other button brings the newer one back; a post without the forgery token is 403 and moves nothing; a stylesheet of the console answers without a session. The project page shows the project's own URL. The file leaves the newest deploy live. It passes whatever deploys the files before it left, and on both targets: see how `sites.test.ts` and `studio.test.ts` bridge the port of the address the platform prints (`target.ts`).

9. **Docs**: `docs/spec/console.md` (pages, the menu, notices, `/static/`, the required setting), `docs/testing.md`, `docs/backlog.md` (the hard-coded address leaves the list). `docs/status.md` and `docs/handoff.md` are the planner's.

## Out of scope

The API and its routes, deleting a deploy, previews of a deploy that is not live, pagination, uploading from the browser, JavaScript, a new layout or navigation beyond the two-entry menu, the Studio pages, a different Content-Security-Policy, any upstream image.

## Acceptance criteria

- [ ] Go tests in `cmd/sibilla-console` for: the list with a live deploy, with none live, with a live one outside the list, empty; both button labels; 100 rows; null `created_by`; the not-healthy project; an unknown ref; rollback done, refused with 400/404/409, 5xx, no answer, 401, without the forgery token (the fake API records no call), with a number that is not one; a notice shown once and only to its session; nothing from the query string on the page; a project name with markup escaped; the static files with and without `If-None-Match`; a console URL of each refused kind.
- [ ] Each of these breaks, tried by you and reverted, fails a named test: the forgery check off for the rollback route, a notice not removed once shown, the project's URL built with another domain, the 5xx reported as a plain refusal, both labels the same, a ref not escaped, a color in the stylesheet.
- [ ] No `localhost` and no `18000` in `cmd/sibilla-console` outside its tests.
- [ ] `grep -rn "<style\|style=" cmd/sibilla-console/templates` finds nothing.
- [ ] The existing console and Studio suites pass unchanged, or the change is explained in the report.

## Verification

```
make check
make check-selftest
make env-up && make e2e
```

This server is arm64 with 2 cores: `env-up` takes about 22 minutes and wants 27 GB free on `/` (check `df -h /` first; under 25 GB, stop and report). Run it once, at the end of your work or when the Go part is done, and use `make env-console` for later changes to the console. Never prune Docker. Never touch the containers `app-server-1`, `app-postgres-1`, `app-caddy-1`. Leave the environment up when you finish: the planner reruns everything from scratch, so do not repeat the sequence. Never `git add -A`; commit in small commits on this branch with the subject style of `AGENTS.md`, no trailers; do not push.

## Report

What was done, what was not, each break with the test it failed, the choices the brief left open, and anything where the brief and reality differ.

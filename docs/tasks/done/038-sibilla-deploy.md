# 038: `sibilla deploy` and `sibilla rollback`

## Goal

`sibilla deploy <dir>` uploads a built folder to the linked project and prints where it is live; `sibilla rollback [number]` makes an earlier deploy live. The end-to-end suite proves milestone 3's exit with them: a built single-page app is deployed with `sibilla deploy`, a person signs in from it with a magic link against the same project, and a rollback brings the previous deploy back.

## Context

- The platform side is done: `docs/spec/sites.md` is the contract (routes, limits, path rules), `cmd/sibilla-api/sites.go` and `site-upload.go` the code. An API error is `{"message": "..."}`.
- The CLI is `cmd/sibilla` (routing in `main.go`, `commands.go`, flags in `help.go`, `link` and `findProject` in `passthrough.go`), `internal/config` (the platform client), `internal/terminal` (everything printed). Spec in `docs/spec/cli.md`; the look and the wording in `docs/design/system.md` (read "A step, running and finished", "An error" and "Voice").
- `deploy` and `rollback` are not commands of the pinned official CLI 3.2.0 (its `--help` lists neither), so they are ours outright.
- The official `link` writes the ref in `supabase/.temp/project-ref` under its working directory, which it finds by "searching upward from the current directory" for the `supabase/` folder (its `--help`, `--workdir`).
- The CLI builds for Linux and macOS, on amd64 and arm64.

## Scope

1. **One set of rules.** The limits and the path rules (`maxSite*` and `cleanSitePath` in `cmd/sibilla-api/site-upload.go`) move to a package both binaries import (for example `internal/siterules`, free of `internal/store` and of HTTP), with their tests. The API's behaviour, statuses and messages do not change.

2. **`sibilla deploy <dir> [--project <name-or-ref>] [--json]`.**
   - The project is `--project` (exact ref, else exact name, as `link`), else the linked one. The linked one is found upward from the working directory: the nearest directory whose `supabase/` holds `.temp/project-ref` decides, and a `supabase/config.toml` without a link stops the search, so a nested app never deploys to its parent's project. Check with the pinned CLI where it looks (a nested directory, with and without `config.toml`) and follow it where this differs; say so in the report. Not linked: exit 1, with a hint naming `sibilla link` and `--project`. A linked ref that is not among the user's projects: exit 1 naming the ref, the file it came from and the platform. `findProject`'s messages must read right for `link`, `deploy` and `rollback`.
   - `<dir>` is required and is exactly one; a missing one, or a file, is an error that says to pass the built folder. `<dir>` itself may be a symlink.
   - Every check that can be made locally is made before anything is sent, with the path in the message: `index.html` at the root, only regular files (a symlink, a socket, a FIFO is refused without being opened), the path rules, the five limits (files, one file, total, path, compressed body). All the refused paths are listed, at most 10 and then how many more, in one error. The only files left out in silence are macOS's own: `.DS_Store` and names starting with `._`, anywhere in the tree. Any other dot file is refused, never skipped, so nobody believes it was deployed. An unreadable file or folder is an error. An empty folder is nothing.
   - The archive is written to a private temporary file which no exit leaves behind (interrupt included; unlink it as soon as it is open). Entries are in path order with mode 0644 and no owner, time or local detail, so the same folder gives the same bytes. Nothing holds a whole file or the archive in memory. A file that changes size while being read is an error that names it.
   - Before the upload, `GET .../site` is asked: it refuses a project that is not `healthy`, a token that is not valid and a platform without site deploys, so none of these costs an upload.
   - The upload has a `Content-Length`, is not under the client's 30 s timeout, and cannot hang: it fails when no byte moved for 60 s, or no answer came 5 minutes after the last byte. It never follows a redirect and is never sent twice. When the connection breaks after the body was sent, the message says that the deploy may be live.
   - Output: one step on stderr, `deploying notes`, then `notes (deploy 4) is live at <url>`; nothing on stdout. A refusal before the upload prints the error only. With `--json` there is no step line at all: one document on stdout, `{"project":{"name","ref"},"number","url","files","bytes"}`, or one error document on stderr.
   - The platform's own refusal (400, 404, 409, 413) is shown with its message, never as "not a Sibilla platform". The project that is not ready reads as in `docs/design/system.md`, with the name and the ref. Whatever the platform sends is cleaned of control characters, in `--json` too when it is in a message.

3. **`sibilla rollback [number] [--project <name-or-ref>] [--json]`.** Number: a whole number from 1, anything else is wrong usage (2). One line on stdout when it worked, `notes (deploy 3) is live at <url>` with the success symbol (`Terminal.Success`); `--json` as for deploy. The platform's refusals are shown as they are, with a hint where there is something to do. No confirmation is asked: a rollback is undone by a rollback.

4. **Routing and help.** `deploy` and `rollback` with `--help` or `-h` print our help; unknown flags and extra arguments exit 2. The help text names both. Signed out: the error of the other commands.

5. **Go tests** for all of the above against a fake platform (`cmd/sibilla/fakeplatform_test.go` is the model), including: the archive the CLI builds is accepted by the rules the API applies and holds exactly the folder's files; the same folder twice gives equal bytes; each refusal named above sends no request with a body; a FIFO does not hang; a slow upload longer than the ordinary client timeout passes (make the timeouts fields a test can shrink); a stalled one fails; a redirect is not followed and does not see the token; `--json` streams hold exactly one document; no temporary file left after success, refusal and a failed upload; the linked-project search.

6. **End to end.** A new `e2e/test/sibilla-deploy.test.ts`, run after `sites.test.ts` in `e2e/run.ts`, all through the `sibilla` binary:
   - link in a temporary working directory with `sibilla link <project name>`, then deploy from it with no `--project`, and with `--project` from an unlinked one;
   - the single-page app: a small fixture in `e2e/site-app/` (an `index.html`, an `assets/app.js` written by hand, no bundler and no new dependency) that the test builds into a `dist` folder with the project's public URL and publishable key written in, next to the `supabase.js` UMD bundle of the installed `@supabase/supabase-js`. The app has a sign-in (magic link, no `emailRedirectTo` that is not its own origin), takes the session from the URL it lands on, and reads and writes a row of the suite's table under row-level security;
   - the test fetches the app's files **from the site** and runs them in `node:vm` with the smallest stand-in for a browser (location, history, localStorage, document, fetch): it asks for the magic link from the app, follows the mail's link to its redirect, loads the app again at that landing address, and checks that the app itself says who is signed in and reads back its own row. The app served is the only thing run: no client of the test's own in between. `fetch` in the stand-in sends the site as `Origin`, and refuses an answer whose `Access-Control-Allow-Origin` does not let the site read it, with the preflight asked for where a browser would;
   - a second deploy with a visible change, `sibilla rollback`, the first is served on the next request and its sign-in still works; `sibilla rollback <number>` forward;
   - refusals: a dot file, a symlink, a folder without `index.html`, an unlinked directory, a project of another organization, each with its exit code, an empty stdout, the live site unchanged and no new deploy in `GET .../site`;
   - it cleans up after itself and leaves the project usable for the files after it.
   The existing suite already runs the backend workflow through `sibilla` (`cli()` in `e2e/src/cli.ts`); list in the report the few places that still call the official CLI directly and why.

7. **Docs.** `docs/spec/cli.md` (both commands, the linked project, the rules), `docs/spec/sites.md` where it should point at the CLI, `docs/design/system.md` and `docs/design/terminal-preview.sh` (and `preview.html` if it repeats it) with the finished line that names the deploy's number, `docs/testing.md` for the new suite. `docs/install.md` if it says how a site is uploaded.

## Out of scope

- Building the app, watching, uploading only changed files, deleting or listing deploys, previews, custom domains, injecting the URL or key into a site.
- The console. Any change to the API's routes, statuses, limits or messages.
- A browser as a dependency of the suite; the planner checks the app in a real one by hand.
- New Go or npm dependencies, new images.
- `docs/status.md`, `docs/handoff.md`, `docs/backlog.md` (the planner's).

## Acceptance criteria

- [ ] `make check` and `make check-selftest` pass.
- [ ] `make e2e` passes on an environment created with this branch, every earlier test included.
- [ ] `GOOS=darwin GOARCH=arm64 go build ./cmd/sibilla` and `GOOS=linux GOARCH=amd64 go build ./cmd/sibilla` pass (write the output outside the repository).
- [ ] Deliberate breaks, each reverted, each failing a named test: a dot file skipped instead of refused; a symlink followed; the linked search going past an unlinked `supabase/config.toml`; the upload under the 30 s client timeout; redirects followed; the archive carrying modification times; the temporary file left behind on a failed upload; `--json` printing a step line; in the e2e, the app ignoring the session in its URL.
- [ ] `make env-down` is not run; leave the environment up.

## Verification

```bash
make check
make check-selftest
make env-up
make e2e
```

This host has 2 cores and 11 GB of memory; `make env-up` takes about 20 minutes and needs at least 24 GB free on `/` before it starts (check `df -h /`; stop and say so if there is less). Do all the Go work with its tests first, and write the e2e before `make env-up`, which is run once (`make env-api` for a later change of the API). While working on the new e2e file, run that file alone against a kept project (`SIBILLA_E2E_KEEP=1`, see `e2e/run.ts`) rather than the whole suite. The planner reruns everything from scratch twice after you, so run each long command once. Never run a global Docker prune. Never touch the containers `app-server-1`, `app-postgres-1`, `app-caddy-1` or the GitHub Actions runner.

## Report

What was built, what was not; where the pinned CLI looks for a linked project, with what you ran; which test failed on each deliberate break; the output of a real deploy and rollback, on a terminal (`script -qc`) and piped; every choice you made that the brief leaves open; anything that did not behave as this brief says.

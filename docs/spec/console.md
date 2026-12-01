# The console

The console at `console.<domain>` is a React application served as static files by a Go server, which keeps the session and the platform access token. Every page is the application's, except three small answers the server writes itself. It is a client of the platform API only: it holds no state but the sessions, and never touches the platform database, the cluster or the engine. Decision 0021 has the shape and why; decision 0014 has the session and the token.

## The two halves

`cmd/sibilla-console/web/` is the application: Vite, React, TypeScript, `react-router` and `@tanstack/react-query`, every version exact and a committed lockfile, and no other runtime dependency. It is built to `web/dist/` and embedded in the binary with `go:embed`. A clean checkout carries a placeholder in that folder, so `go build`, `go vet` and `go test` work without Node having run; the console then answers 503 saying it was built without its application.

The Go server (`cmd/sibilla-console`) serves that build, answers the JSON routes the application calls, proxies a fixed list of the platform API, and hands the browser to a project's Studio. No page is a template: the few answers that are not the application's build are small pages the server writes itself, with no template engine.

`make check` builds and tests the application as its `console web` step: `npm ci`, the type check, `node --test` and the build. `make console-dev` runs Vite against a running environment's console.

## Sign-in and sessions

There is no sign-up: an administrator runs `sibilla-api admin bootstrap`, which sets the user's password (argon2id, `internal/password`) as well as creating the user and its organization.

`POST /_console/sign-in` takes a JSON body with an email and a password and asks the API for a console token, which is kept in memory behind a random session id in a host-only, `HttpOnly`, `SameSite=Lax` cookie, `Secure` when the console is served over HTTPS (`SIBILLA_CONSOLE_SECURE_COOKIES` forces it either way; the platform manifest sets it to `true`, since every host is HTTPS). A restart of the console signs everyone out, which decision 0014 accepts with one replica. The sign-in has no session yet, so its forgery check is the `Origin` header and a JSON content type.

The API limits sign-ins two ways. Five failed sign-ins for one email within 15 minutes lock that email for 15 minutes, whether the email exists or not, and a success resets the count. One client address may try 20 sign-ins a minute, right or wrong (`SIBILLA_SIGN_IN_ATTEMPTS_PER_MINUTE`, which only the local environment loosens, for the end-to-end suite). Both refusals come before the password is hashed, and answer 429 with `Retry-After` in seconds and a message with the minutes left, which the console passes on and the form shows. A lockout, and an address that goes over its limit, each write one line in the API's log with the email and the address.

The counts live in the API's memory. With one replica that is enough: a restart forgets them, and only an operator can restart the API, so someone guessing cannot cut a lockout short.

The client address is read through the hops the cluster has: Traefik in front of the API and the console, and the console in front of the API's sign-in, which sends the address it read in `X-Forwarded-For`. The API and the console believe that header only from a peer in the pod network (`10.42.0.0/16`, k3s's default, which the install keeps), and read it from the right, where those hops write, so whatever a client puts in it never counts past the address Traefik appended (`internal/clientaddr`). Traefik and the console have no fixed address inside that network, so the trust is the network rather than the two pods. The address Traefik appends is the client's own only because its Service has `externalTrafficPolicy: Local` (`deploy/https.yaml`, which the install and every upgrade apply): with k3s's ServiceLB and the default `Cluster`, Traefik sees an address of the node's, and every client would share one limit.

An install behind a proxy such as Cloudflare names it with `install.sh --trusted-proxies` (`docs/install.md`). Its ranges are one more trusted hop: Traefik keeps the proxy's `X-Forwarded-For` instead of dropping it (`forwardedHeaders.trustedIPs` on both entrypoints), and the API, the console and the sites server trust the same ranges (`SIBILLA_TRUSTED_PROXIES` in the platform's ConfigMap), so the visitor's address is the one counted. A client that reaches Traefik directly still cannot claim one: Traefik drops the header of a peer outside those ranges.

`GET /_console/session` answers the person's email, the session's forgery token and the platform's own address (which every project URL and every command on the pages is built from), or 401 without a session. `POST /_console/sign-out` revokes the session's token and forgets the session.

`SIBILLA_CONSOLE_URL` is the console's own public URL and is required: `https://console.<domain>[:port]`, the same shape on the local environment (`https://console.sibilla.localhost:18443`) and on a server (no port). Its host has to start with `console.`, and what is left is parsed as the platform address by the same code the CLI uses, so an underscore, a doubled dot, an IP address, a path, a query or a scheme other than https are refused. Anything else stops the console at startup with a message naming `SIBILLA_CONSOLE_URL` and that shape. `SIBILLA_API_URL` is required too: it is the API the cluster reaches, `http://sibilla-api.sibilla-system.svc`. Nothing in the console names the local environment.

## The JSON routes the application calls

| Route | Answer |
|---|---|
| `GET /_console/session` | 200 with `email`, `csrf` and `platform`; 401 without a session |
| `POST /_console/sign-in` | 200 with the same body; the API's own message for a refused one, with its `Retry-After` on a 429; 403 for another origin or a body that is not JSON |
| `POST /_console/sign-out` | 200, the token revoked; 403 without the forgery token or from another origin |
| `POST /_console/projects/{ref}/studio` | 200 with `url`, the address a section's frame loads, `no-store`; the API's own message and status for a refused one (409, 404, 502); 502 when the address is not on that project's Studio host |
| `GET /_console/version` | 200 with `version` (the version the console was built from), `latest` and `release_url` (the newest release and its page when it is newer than `version`, else `null`); 401 without a session |
| `POST /_console/mail-preview` | A form (`csrf` and `html`) answered with `html` as a document of its own, for the mail page's preview frame; 401 without a session, 403 without the forgery token or from another origin (the console's `Referrer-Policy: no-referrer` makes the browser send the form with `Origin: null`, so that one is taken when `Sec-Fetch-Site` is `same-origin`), 400 for a body that is not a form or is over 512 KiB |
| `POST /_console/projects/{ref}/secret-key` | 200 with `api_key` and nothing else, `no-store`; 401 without a session, 403 without the forgery token or from another origin (the console's `Referrer-Policy: no-referrer` makes the browser send the form with `Origin: null`, so that one is taken when `Sec-Fetch-Site` is `same-origin`), the API's own message and status for a refused project (404, 409, 502) |
| `/api/v1/organizations` | `GET`, forwarded |
| `/api/v1/projects` | `GET` and `POST`, forwarded |
| `/api/v1/projects/{ref}` | `GET` and `DELETE`, forwarded |
| `/api/v1/projects/{ref}/api-keys` | `GET`, forwarded, with `reveal=true` kept and every other argument dropped |
| `/api/v1/projects/{ref}/config/auth` | `GET` and `PATCH`, forwarded |
| `/api/v1/projects/{ref}/secrets` | `GET`, `POST` and `DELETE`, forwarded |
| `/api/v1/projects/{ref}/functions` | `GET`, forwarded |
| `/api/platform/projects/{ref}/site` | `GET`, forwarded |
| `/api/platform/projects/{ref}/site/rollback` | `POST`, forwarded |
| `/api/platform/projects/{ref}/backups` | `GET`, forwarded |
| `/api/platform/projects/{ref}/backend` | `POST` and `DELETE`, forwarded with the body (the removal's name and `without_copy`) |
| `/api/platform/projects/{ref}/site/domains` | `GET` and `POST`, forwarded |
| `/api/platform/projects/{ref}/site/domains/{host}` | `DELETE`, forwarded; the host is lower case letters, digits, hyphens and dots, at most 253 |
| `/api/platform/projects/{ref}/app/env` | `GET` and `PUT`, forwarded |
| `/api/platform/projects/{ref}/app/registry` | `GET`, `PUT` and `DELETE`, forwarded |
| `/api/platform/projects/{ref}/app/logs` | `GET`, forwarded with `tail` (1 to 9999) and `previous` (`true` or `false`) kept and every other argument dropped; the answer is the API's plain text |
| `/api/platform/access-tokens` | `GET` and `POST`, forwarded |
| `/api/platform/access-tokens/{id}` | `DELETE`, forwarded; the id is the version-4 UUID the API mints and no other shape |

Nothing else is forwarded, whatever it is. The list is checked against the **escaped** path, since Go has already turned `%2f` into `/` in the decoded one, and a path carrying a percent sign, a backslash, a dot segment, an empty segment or a control character is refused before the list is even looked at. The ref has to be the 20 lower case letters and digits the API mints, so a path that is not a project's does not become one here.

The session's token is added server side, so the browser never sees it: no cookie goes to the API and no header of its answer comes back but the content type. Bodies are bounded (1 MiB in, the API's own bound on an auth config with its mail templates, and 4 MiB out), and an answer over the bound is a 502. A 401 of the API ends the session.

**The secret keys never reach the browser on the keys route.** `reveal=true` answers the publishable key and the secret one in the same body, so the console keeps only the publishable keys and the legacy `anon` one, and drops everything else: it is an allow list, so a key type the API grows later does not reach the browser by being unknown. An element without a name or without a type, and a body that is not the list, are a 502, never something passed through.

The secret key has a route of its own, `POST /_console/projects/{ref}/secret-key`, which a page asks for when a person presses Reveal. It is checked like a write (the session, the session's forgery token and the console's own `Origin`), so another site cannot read a key through a page the person happens to have open. It answers `{"api_key": "..."}` and nothing else of the list: not the publishable key, not the legacy pair, and no other field. The console asks the API for `api-keys?reveal=true` and keeps the one `secret` key; a list with no secret key in it is a 502, never an empty 200. The answer is `no-store`, and neither the key nor the list it came from reaches a log line.

Every request that is not `GET` or `HEAD` needs the session's forgery token in `X-Sibilla-CSRF` **and** an `Origin` that is the console's own. Neither is enough alone: the token is what a page reads from its own session, the origin is what a browser sends and another site cannot forge.

The answer of `POST /api/platform/access-tokens` carries the new token's plaintext, the one time it exists. It is the only answer of the proxy a token can be in, it is `no-store`, and no log line holds it.

## `/cli/`, the platform's own CLI

The console serves the `sibilla` binaries and their checksums, so a machine that deploys a site downloads a CLI of the version the platform runs instead of trusting a copy of its own. It is the console's and not the API's because the API's image also runs the sites server and a sidecar in every project's pod: the binaries belong in the image that runs once.

| Path | Answer |
|---|---|
| `GET /cli/SHA256SUMS` | the checksums of the four binaries, `text/plain`, whose first line is `# sibilla <version>`: the version they were built from, which is what `sibilla version` prints |
| `GET /cli/sibilla-linux-amd64`, `sibilla-linux-arm64`, `sibilla-darwin-amd64`, `sibilla-darwin-arm64` | that binary, `application/octet-stream` |

No session and no token: a runner that deploys has neither, and a published binary is not a secret. The four names are an allow list, so no path ever leaves the folder, and a name that is not one of the five is a 404 even when a file of that name is there. A console whose image carries no binaries answers 503 naming `SIBILLA_CLI_DIR`, rather than an empty file a runner would execute.

Every answer carries `X-Sibilla-Version`, the version the image was built from, and `SHA256SUMS`'s first line says the same string: a runner checks the two agree before it runs a binary, so a half-replaced image is a platform to fix rather than a CLI of an unknown version. `deploy/console/Dockerfile` writes both from the same `SIBILLA_VERSION` build argument, which `scripts/env.sh` and `scripts/dist.sh` take from `git describe`, the same string `scripts/cli.sh` puts in the bundle's binaries.

The files are in the console's image at `/cli`, built by `deploy/console/Dockerfile` with `scripts/cli.sh`'s own version string, and `SIBILLA_CLI_DIR` says where they are. The console's image builds all four platforms, since the runner's machine is not the server's. A console upgrade replaces them, so the answer carries `Cache-Control: no-cache`: a stored copy is worth having only once it has been revalidated. `actions/deploy/` is the workflow that uses them (`docs/github-actions.md`).

## The pages

| Page | Path | What it does |
|---|---|---|
| Sign in | `/sign-in` | Email and password; a refusal is the API's own message, the password is emptied and the email kept; signing in lands on the page the person was going to, when it is a page of this console; the page holds only the brand, the heading, the labels, the button and a refusal |
| Projects | `/projects` | One table per organization when there is more than one: name, ref, status, site address and last deploy. A project the API answers `GOING_DOWN` or `REMOVED` is deleted and is not listed, here or in the switcher; one without a backend is listed as `site only`, with its site like any other. "New project" opens a dialog with the name (and the organization, when there is more than one) and the Backend switch, on by default, and lands on the project's overview; with the switch off the create carries `"backend": false`. The `sibilla login` command is at the bottom |
| Overview | `/projects/{ref}` | The project's header over the ridge, "Visit site" when a deploy is live, the site (address, live deploy, who and when, how big), and "Connect your app" (project URL and publishable key side by side, the three `sibilla` commands in a row, each with a Copy that says it copied). A project without a backend has the Backend card in the place of "Connect your app" and the backups |
| Settings | `/projects/{ref}/settings` | General (the name and the ref, read-only, the ref with Copy), the sign-in addresses, the API keys, the function secrets, the Backend card and the delete |
| Mail | `/projects/{ref}/mail` | The sender, then one mail at a time with its subject, its template and a preview of it with sample data |
| Site | `/projects/{ref}/site` | The site's address (a link only when something is live), "Visit site" when it is, which deploy is live with when, who, how many files and how big, the command to deploy from a machine with a Copy, and "Deploys": the newest 100 the API answers, number, state, content, when and the button each row earns. An image deploy (`spec/apps.md`) shows its image as named and a short digest; one on its way has its own line under the live one. When the site runs an app, "Variables", "Registry" and "Logs" follow the deploys. A site with nothing deployed and a live deploy outside the listed ones have their own words, in every status of the project. Under them, "Domains": each custom domain with its state and cert-manager's reason when it is not ready, Remove, and the record to set (its type and its target, with a Copy); a link to the sign-in addresses once, when a domain is ready; "Add domain" opens a dialog with the host |
| Database | `/projects/{ref}/database`, `/database/sql`, `/database/policies` | Studio's table editor, its SQL editor and its policies, in a frame, with the three tabs in the header |
| Authentication | `/projects/{ref}/authentication` | Studio's users, in a frame |
| Storage | `/projects/{ref}/storage` | Studio's buckets and files, in a frame |
| Functions | `/projects/{ref}/functions` | The project's functions as the API lists them (slug, version, last deploy), and the two commands that deploy them. Self-hosted Studio reads functions from its own disk, so its section has none of ours |
| Realtime | `/projects/{ref}/realtime` | Studio's inspector, in a frame |
| Access tokens | `/access-tokens` | The caller's tokens, newest first, each with its state (`valid`, `expired`, `revoked`); the revoked and expired ones are hidden behind "Show revoked and expired (N)", a "Create token" dialog (name; "expires in": never, 30 days, 90 days, as the API's `expires_in_hours`), the plaintext shown once in a notice with Copy and "I copied it", and a revoke dialog that names the token because it cannot be undone |
| Unknown project | `/projects/{ref}` of a segment that is not a ref, of a project this person cannot see, or of a deleted one (`GOING_DOWN` or `REMOVED`), on any of its pages | A page of its own, never an error nobody can act on, and no request for a segment that is not a ref |
| Not found | anything else, a project's own address with something after it included | A page of its own, never the application's entry point |

A project's status comes from one query, which the overview and the menu both read: the menu's backend entries turn from disabled spans into links as soon as the poll sees the project healthy, with no reload. The overview polls every 3 seconds while the project is not in a resting state (`ACTIVE_HEALTHY`, `INIT_FAILED`, `REMOVED`, `INACTIVE`), every 30 seconds once it is, and never while the tab is hidden. A 404 or a deleted project stops the polling: the project is not there and asking will not make it so. The project list polls with the shortest interval of the projects it lists, so one that is created or deleted moves without a reload.

A poll that fails keeps the page it has, and says the refresh did not happen with the API's message and a way to try again. A page with nothing to show says the API's message with a way to try again. A 401 anywhere ends the session and lands on sign-in, carrying the page the person was on. A console that cannot be asked who is signed in says so on the sign-in page, with a way to try again, instead of showing the form as if nobody were signed in. A sign-out the console refuses leaves the person signed in and says why.

Signing in and signing out both empty the query cache, so the next person in the same tab never sees the first one's projects.

The project's menu is the mockups': App (Overview, Site), Backend (Database, Authentication, Mail, Storage, Functions, Realtime) and Project (Settings), each with its icon. The sidebar is as tall as the window and stays there while the page scrolls, on `--sib-surface`; it carries the brand, the project switcher, the menu (which scrolls on its own when the window is short) and the account pinned at its bottom: the address, Access tokens, Sign out and the platform's version. The pages without a project carry the account and the version in the top header. Every entry is a page of the application, current when it is open, and while the project is not healthy the backend ones are disabled and the menu says why: Settings stays, with General, the Backend card and the delete, and says there why the rest is not there yet. A project without a backend (`INACTIVE`) has App and Project only, and no Backend group; while its backend is being removed (`PAUSING`) the Backend group stays, disabled, with the status under it. Each Studio entry asks the server for a section by the server's own name (`database`, `users`, `storage`, `realtime`): the application keeps no Studio path of its own.

The switcher is a button that opens a menu of ours, in the menu-button pattern: the arrows, Home and End move through the projects, a letter jumps to the next one starting with it, Enter takes one, Escape closes it and gives the focus back, and a click outside closes it. The current project is checked, one that is not healthy has its state, and "All projects" leads to the list. Taking a project keeps the page: the settings of one lead to the settings of the other.

Every page of a project has one header: the project's name over the page's name (both in the `h1`), the project's state beside them, then the page's tabs and actions. The project's name and state come from the list as soon as it knows them, so a page opened from the switcher or the list has its header at once and never shows the ref as a title; until the project is known the header holds blanks of the same size, and so does the body. The overview draws the ridge behind the same header.

The version is the one the console was built from. The console asks `https://github.com/marcodellemarche/sibilla/releases/latest` once at start and once an hour (only when it runs a release, `X.Y.Z`), reads the tag it redirects to, and keeps the last answer; a failure keeps what it knew and shows nothing. A newer release is a link beside the version that opens a dialog with both versions and `sudo sibilla-upgrade` to copy. The console never upgrades: that needs root on the host.

The router owns every address. A link between pages of the console is a `<Link>`, so no navigation is a reload. The application's router is a data router (`createBrowserRouter`), because the sign-in addresses ask before they are left unsaved and a blocker only works inside one. The one route that leaves the application is the Studio hand-off, `/projects/{ref}/studio`, which is a redirect to the project's own Studio host.

### The settings page

`/projects/{ref}/settings` is the project's settings, in the mockup's five cards: General, the sign-in addresses, the API keys, the function secrets and the delete.

General is read-only: the name, and the ref with a Copy. There is no rename, because there is no route that renames a project.

The sign-in addresses are `site_url` and `uri_allow_list`, the API's comma-separated string shown as one address per line. Save sends only the fields whose value differs from what `GET` answered, and is disabled with nothing changed: what a person typed is compared as the API would keep it, so a space or an empty line is not a change. A refusal is the API's own message, next to the form, and what was typed stays where it is. After a save the page says the change is being applied, which takes about a minute: the API stores a revision and the reconciler rolls the project's auth. Leaving with a change not saved asks first, by the router (a dialog, Stay or Leave) and by the browser (`beforeunload`, on a reload or a closed tab). Two PATCHes at the same moment are last writer wins on the pair, so a person who saves one field while another tab saves the other can lose one of them.

The API keys are the publishable key with a Copy, and the secret key behind Reveal. The secret key is in that component's state only: not in the query cache, not in browser storage, and gone when the page is left or Hide is pressed. The pages of a project are keyed by its ref, so nothing revealed or typed for one is on the page of another. One line says what it can do (it passes row-level security) and that it belongs on a server. The keys route the proxy forwards answers without it, as it always has.

The function secrets are the names, when each was last written, in the order the API answers. "Add secret" is a dialog with a name and a value (the value in a `textarea`, never shown again), which says when the name exists that the write replaces its value. Remove asks by a dialog that names the secret. The API's refusals (a `SUPABASE_` name, a name that is not a variable) are shown as they are. After a write one line says a function picks it up within seconds. The value lives in the dialog's state and is in the write's body only: it is never in the query cache, which keeps the names and the digests.

The delete is here, and not on the overview: a card that says what goes with the project (the database, the files, the functions and the site) and a dialog where the name has to be typed.

### A project without a backend

Decision 0026. The API answers a project with no backend as `INACTIVE`, worded `site only` in the success color, and one whose backend is being removed as `PAUSING`, worded `removing backend` in the info color (`docs/design/system.md`).

The site does not wait for the backend: the overview, the Site page and the list read the site in every status of a project that is there, and only a deleted one has none.

The Backend card is on the overview of a project without a backend and on the settings of every project, just above the delete. It is the heading, the status and one action: Add backend when there is no backend, Remove backend (a danger button, the card framed as the delete's) when the API would take a removal (`COMING_UP`, `ACTIVE_HEALTHY`, `INIT_FAILED`), and the status alone otherwise. The Database, Authentication, Mail, Storage, Functions and Realtime pages of a project without a backend, reached by their address, show the Backend card in the place of the page, with no tabs and no Studio actions.

Add backend opens a dialog with what comes (a database, sign-in, storage, functions, realtime, new keys) and what stays (the site, its domains, its address), and sends `POST /platform/projects/{ref}/backend`. The answer's status (`COMING_UP`) is put in place at once and the poll shows the project coming up like a new one: the menu's backend entries turn into links and the keys arrive once it is healthy. A refusal (403 at the quota, 409) is the API's own message in the dialog.

Remove backend opens a dialog with what goes (the database, the users, the files, the functions and their secrets, the keys), what stays (the site, its domains, its address), the final copy and the project's name to type; its danger button names the project and is off until the name is typed. The final copy is read from `GET /platform/projects/{ref}/backups`: `the backup bucket` when backups are on, `none` when they are off, and then the dialog says the data is lost and asks for an explicit choice, a "Remove without a copy" checkbox, before the button turns on; only then does the body carry `"without_copy": true`. The removal is `DELETE /platform/projects/{ref}/backend` with `{"name": ...}`, the answer's `PAUSING` is put in place at once, and the project ends `site only` on the poll. Both actions drop what the console read of the old backend (its keys, settings, secrets, functions, backups and Studio addresses), so a new backend never shows the keys of the last one.

The delete of a project without a backend says that the site and its domains go with it.

### The mail page

`/projects/{ref}/mail` is the project's own sign-in mail (`docs/spec/projects.md`, "A project's own mail"): the sender's address and name, then the five mails (magic link, sign-up confirmation, password reset, invite, email change) as tabs, one at a time, `?mail=<kind>` naming the one shown. A mail is its subject and its template, edited as text in a monospace `textarea` or loaded from a file with "Load from file", which puts the file's text in the field to be saved like any typing. An empty field is the platform's default, which the placeholder says. What is typed in one mail is kept while another is shown, and a tab with a change not saved has a dot. Save sends every change at once, as the sign-in addresses' does: only the fields that changed, an emptied one as the empty string that clears it, the sender and the subjects trimmed and a template sent as written; a refusal (a template that does not parse, with the parse error) is the API's own message, and after a save the page says the change is being applied. Leaving with a change not saved asks first, the same way.

Beside the editor (under it on a phone) is the preview: the subject and the template with sample data in place of GoTrue's fields (`{{ .ConfirmationURL }}`, `.Token`, `.TokenHash`, `.SiteURL`, `.RedirectTo`, `.Email`, `.NewEmail`); anything else is left as written. A frame of the page's origin inherits the page's policy, which refuses the inline styles a mail is written with, so the page posts the filled template to `POST /_console/mail-preview` with a form that targets the frame, and the console answers it as a document with a policy of its own: `sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:; form-action 'none'; base-uri 'none'; frame-ancestors 'self'`. The frame is also `sandbox` with no permission. Nothing in it runs and nothing is fetched, an image included. Each post goes to a new frame, so the preview adds nothing to the browser's history.

### The backend sections

Database, Authentication, Storage and Realtime are pages of the console with the project's own Studio in a frame: `/projects/{ref}/database` (with the tabs Tables, SQL and Policies, at `/database`, `/database/sql` and `/database/policies`), `/authentication`, `/storage` and `/realtime`. Each has the project's header (with the tabs, "Reload" and "Open in Studio") and the frame filling what is left of the window, so the page itself never scrolls and the frame is the only scroll bar. The frame has a `title`, a line says Studio is opening until its `load` arrives, and the focus is never taken.

A ticket works once, so a page mounts one frame: leaving and coming back, the back and forward buttons and "Reload" all ask for a new address. That is why the browser's back button walks the console's pages and never a spent ticket.

A project that is not healthy shows its status and why, keeps polling, and the frame opens by itself when it is. A refused address (409, 404, 502) is the API's message with a way to try again. A frame that sends no `load` in 30 seconds says so, with "Reload" and "Open in Studio". "Open in Studio" is the same page whole, in a tab of its own, with Studio's own header and menu.

At 390 px the frame shows Studio's narrow layout: its header is a bar of its own, so the proxy's stylesheet keeps there only the button that opens the section's pages and the one that shows how an app connects, and hides the bar of shortcuts that floats over the bottom. The tables of the project are reached with that button and a tap on the table, the users are listed and a bucket opens. A row wider than the frame, like the realtime inspector's, scrolls inside it; no page of the console scrolls sideways.

At 390 px the menu folds behind one button, no page scrolls sideways, and every target is at least 44 px. Focus is visible, the dialogs are the platform's `<dialog>` with `showModal()`, so the focus trap, the inert page behind, `Escape` and the focus going back are the browser's and not code of ours, each page has one `h1` and a title of its own (`<page> · Sibilla`), and both color schemes work.

## The pages the server writes itself

Three answers are not the application's build and carry no script: the not-found page, a Studio hand-off that did not work, and a section name the hand-off does not know. Each is a small HTML page written by the server, on `docs/design`'s tokens and its own `static/page.css`, with a way back to the projects.

| Answer | When |
|---|---|
| The not-found page, 404 | A path that is not a page of the application: anything else, a project's own address with something after it included |
| The Studio hand-off, `GET /projects/{ref}/studio` | Asks the API for a one-time Studio ticket and redirects the browser to the project's Studio host. `?section=` takes one of `database`, `sql`, `policies`, `users`, `storage`, `functions`, `realtime`; anything else is 400 |
| A hand-off that did not work, 409, 404 or 502 | The page names what happened in the API's own words and links back to the project. A 401 ends the session and lands on sign-in |

`/organizations` and `/organizations/{slug}/projects` are 303 redirects to `/projects`: a browser keeps a 301 forever, and the page the application serves moves again as soon as a task moves it.

The Site page's rules are the application's. The list of deploys is read again every 30 seconds while the tab is visible, and when it becomes visible, so a deploy made from a terminal shows up without a reload; a background read that fails keeps the list and says so. The rollback asks no confirmation, because a rollback is undone by a rollback. A success is a notice and the list read again; a refusal (400, 404, 409) is the API's own message; a 5xx, no answer at all, a 3xx or a 2xx that does not name the deploy asked for says that the platform did not confirm the rollback, so it may have happened, and reads the list again. The buttons are all off while one is being asked, the console's client follows no redirect, and a rollback is never sent twice. The domains are read again every 10 seconds while one is waiting and every minute otherwise, and when the tab becomes visible, so a certificate shows up as it arrives. A ready domain links to itself and says that, to sign in from it, `https://<host>/**` has to be added to the sign-in addresses, with a link to Settings: adding a domain does not change them. The add dialog catches a pasted address (a scheme, a path or a port) before sending; every other refusal is the API's own message, in the dialog. Remove asks first, in a dialog whose danger button names the host. At 5 domains "Add domain" is off and the page says why. Times are relative as on the overview ("18 minutes ago"), with the UTC time in `title` and for a screen reader. Sizes are B, KiB or MiB with one decimal at most, and a deploy with no creator reads `unknown`.

An image deploy's state is `live`, `pending`, `failed` or `kept`, and a failed one has its reason in a row under it, with the app's last lines apart when it crashed. A pending deploy has no button; a failed image has one, since a rollback to it tries it again. While an image is pending the list is read every 5 seconds instead of 30. A rollback the API answers 202 is a notice that the deploy is pending and goes live once the app is ready, and the list says when it does.

The app's cards are there while an image is live or pending, and when the newest deploy is an image that failed, which is when its variables may be what needs fixing. "Variables" lists each name and when it was set, never a value: Add variable and Replace open a dialog with the name (fixed for a replace) and a value that is sent once and kept in that dialog's state only; Remove asks first. Each change is one `PUT` of `app/env` and its answer is the new list; a refusal is the API's own message in the dialog. "Registry" shows the registry, the user and when they were set, or none; Set or Replace credentials opens a dialog with the registry, the user and the token, an empty token field every time, and Remove asks first. "Logs" shows the last 200 lines of the current run, scrolled to the newest, with Current and Previous to switch to the run before the last restart and Refresh to read again; a run that is not there is the API's own sentence. The logs are not polled.

The access tokens page keeps a new token's plaintext in that page's own state and nowhere else: not in the query cache, not in browser storage, and it is gone when the page is left or "I copied it" is pressed.

## The files the server serves

`/assets/{file}` is the application's build: `Cache-Control: public, max-age=31536000, immutable`, since the name carries a hash of the bytes, with its own `Content-Type` written in the server rather than read from the host. The build writes a gzipped copy next to every file, and a browser asking for `gzip` gets it with `Content-Encoding: gzip` and `Vary: Accept-Encoding`; a `q` of zero is a refusal and anything above it is not. A path under `/assets/` that climbs or escapes is a 404, never a redirect to a cleaned one.

`/static/tokens.css`, `/static/mark.svg` and `/static/page.css` are served with no session, because a stylesheet is fetched before there is one. The first two are `docs/design`'s own files, embedded through the Go package `docs/design` (as `deploy/charts.go` embeds the charts), so there is no copy to drift; the third is the small pages'. Each is served with its `Content-Type`, `X-Content-Type-Options: nosniff`, `Cache-Control: public, max-age=0, must-revalidate` and an `ETag` that an `If-None-Match` answers with 304, so a new console is visible at once.

`index.html` and every page of the application are `no-store`: every one of them is about one session.

## Headers

Every answer carries them, the refusals included:

- `Content-Security-Policy: default-src 'self'; frame-src https://*.studio.<domain>[:port] <console>/_console/mail-preview; frame-ancestors 'none'; base-uri 'none'; form-action 'self'; object-src 'none'`, with no `unsafe-inline` and no `unsafe-eval`. The second source is the mail preview, the one answer of the console that a page of it frames, named by its path so no other page of the console can be framed.
- `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`.

The mail preview replaces the policy with its own (above) and `X-Frame-Options` with `SAMEORIGIN`.

The application imports `docs/design/tokens.css` as it is, and its own stylesheet reads the tokens and nothing else: `docs/design/check.mjs` fails on a color, a `<style>` block or a `style` attribute in `web/src`, the same way it holds `static/page.css`.

## The `/platform/` routes on the API

These are for the console and live outside `/v1/`, so the Management API surface stays what the CLI expects. Every route but `sign-in` needs an access token like any `/v1/` route.

| Route | Answer |
|---|---|
| `POST /platform/sign-in` | 200 with `access_token` (a new token named `console`, valid 12 hours), `token_name`, `expires_at` and `user`; 401 with one message for an unknown email or a wrong password; 429 with `Retry-After` for a locked email or an address over its limit; 400 for a body that is not JSON or is missing a field |
| `POST /platform/sign-out` | 200, the calling token revoked |
| `GET /platform/access-tokens` | 200 with the caller's own tokens, newest first, revoked and expired ones included; never a plaintext |
| `POST /platform/access-tokens` | 201 with the token and its plaintext, the only time it exists; `name` is required, `expires_in_hours` is optional (0 means no expiry) |
| `DELETE /platform/access-tokens/{id}` | 200 when it is the caller's own token; 404 for another user's token, the same as one that does not exist |
| `POST /platform/projects/{ref}/studio-ticket` | 200 with `ticket` and the `url` the browser takes it to; 404 for a project the user cannot see; 409 while the project is not healthy; 400 for a `path` that is not a page of a project's Studio |

An unknown email and a wrong password cost the same time (a dummy argon2id verify runs for the unknown email) and answer the same body, so the route says nothing about which accounts exist.

Sign-ins, failed sign-ins (with the email and a reason, never the password) and token issues and revocations go in the audit log as `sign_in.succeeded`, `sign_in.failed`, `token.issued` and `token.revoked`. No password, token or session id reaches a log line of the API or the console: both log the method, the path, the status and the duration of a request, and the API adds the lockout and throttle lines above, with an email and an address.

## Studio

Each project's stock Studio is served on a host of its own, `<ref>.studio.<domain>`, off the tenant hosts `<ref>.<domain>`, which run tenant code and must never be handed a platform cookie. The API is the proxy: it reads the `Host` header, so a wildcard Ingress for `*.studio.<domain>` sends those hosts to it, and everything else goes to the `/v1/` and `/platform/` routes as before.

The hand-off has three steps.

1. A backend entry of the project's menu opens `/projects/{ref}/studio?section=<name>` in a new tab, which calls `POST /platform/projects/{ref}/studio-ticket` with the user's token and the Studio page of that section.
2. The API makes a one-time ticket (60 seconds, bound to the ref, to the console token that asked for it and to the page the browser lands on) and answers the address `https://<ref>.studio.<domain>/_sibilla/enter?ticket=...`; the console redirects the browser there.
3. The API spends the ticket, sets a random session id in a host-only, `HttpOnly`, `SameSite=Lax` cookie on the Studio host, and redirects to the ticket's page: `/` when it named none. From then on the API proxies every request on that host to the project's Envoy, adding the Envoy basic auth credential from `<fullname>-envoy-auth` and dropping any `WWW-Authenticate` from the answer, so the browser never sees the credential and never gets a basic auth prompt.

A Studio session lives in the API's memory, tied to the user, the project and the console token that asked for the ticket. It ends when its console token is revoked or expires, or when the user leaves the organization: the API checks on a request and caches the answer for at most 30 seconds, so signing out of the console closes Studio within that window. A request for a host, a project or a session that does not check out is `403`, never a redirect, so the answer says nothing about which projects exist. Studio's streaming answers and its WebSocket upgrades are passed through unchanged. A `GET` or `HEAD` that the project's Envoy answers with 503 is asked again, once: Envoy does so when Studio closes a connection it was reusing, and a lost script leaves Studio's page blank.

Tickets and Studio sign-ins go in the audit log as `studio.ticket_issued` and `studio.signed_in`, with no ticket, session id or credential in the details.

### The page a ticket asks for

The ticket route takes an optional JSON body, `{"path": "/project/default/editor"}`. The path is kept with the ticket on the server and `/_sibilla/enter` redirects to it, so nothing in the address the browser sees can choose where it goes: a `path` in the query of the ticket route or of the enter changes nothing.

A path is accepted only when it starts with `/project/default`, followed by nothing or by `/` and plain segments of letters, digits, `-` and `_`, at most 200 bytes, with no query, no fragment and no percent sign. Anything else is 400 with a message saying the shape. No body, `{}` or an empty path is `/`, as before.

### In a frame, and in a tab

Every answer of a Studio host, the API's own pages and refusals included, drops `X-Frame-Options` and has its `frame-ancestors` replaced with the console's origin, exactly, with the platform's public port when it has one. An answer with no policy gets one holding that directive alone, and the rest of an upstream policy is kept, several `Content-Security-Policy` headers included. It is replaced and not removed because the console and Studio are on the same site: the cookie is sent in a frame of any host of the domain, a project's own site included, and that site runs tenant code.

When the request carries `Sec-Fetch-Dest: iframe` and the answer is HTML with status 200, the proxy adds two files right after the opening `<head ...>` tag: a script that sets `localStorage.theme` to `dark` when it is not set, and a stylesheet. Both are embedded in the API and served on the Studio host under `/_sibilla/`, with a hash of their bytes in the name, `Cache-Control: public, max-age=31536000, immutable`, and their own `Content-Type`; neither needs a session. Upstream is asked for an uncompressed body for such a request (`Accept-Encoding: identity`) and no conditional header is sent, and `Content-Length`, `ETag` and `Content-Encoding` of the edited answer are dropped. At most the first 64 KiB are read, where the tag has to be: a page whose `<head>` is not there passes through unchanged and one line is logged. Every HTML answer carries `Vary: Sec-Fetch-Dest`. A WebSocket upgrade and a streaming answer are never a page and are passed through as they are.

The stylesheet hides Studio's own header (`header.h-11`), its icon rail (`div.group.peer:has(> div > [data-sidebar="sidebar"])`) and its promotion card (`div.fixed.bottom-4.right-4`); the menu inside a section stays, because it is where a section's pages are. Narrower than Studio's own breakpoint that header is a bar across the top instead, so below 768 px the stylesheet also hides its link back to Studio, its project switcher and its account, which the console's sidebar already has, and keeps the two buttons a finger needs: the one that opens the section's pages and the one that shows how an app connects. It sets Studio's color variables to the dark values of `docs/design/tokens.css`: `--hue: 248`, `--chroma: .014` and `--surface: .2` give our backgrounds, and `--primary`, `--primary-solid` and its hover and foreground give our blue. A Go test fails when a value in the stylesheet and its token disagree.

The rules depend on Studio's markup, so they belong to the pinned version (`STUDIO` in `deploy/versions.env`): `e2e/test/studio-frame.test.ts` fails when an upgrade moves the header, the rail or the primary button, and an upgrade of the image has to pass it.

## Limits

- Any pod in the pod network can claim a client address on sign-in, a project's function included, since no NetworkPolicy keeps them apart yet (decision 0008). It still meets the lockout of each email it tries.
- The sign-in counts live in the API's memory: a second replica would need them in the database.
- Sessions live in the console's memory; an expired one is dropped when it is next used, not before.
- Every console page answers with `X-Frame-Options: DENY` and `frame-ancestors 'none'`, so no other site can frame it. A Studio host names the console instead, so the console may frame Studio and nothing else may.
- The frame's stylesheet reads Studio's markup, so it is tied to the pinned image and an upgrade has to pass the browser test.
- A notice on a page is that page's own state: a reload does not repeat it, and leaving the page loses it.
- Studio sessions and tickets live in the API's memory: an API restart signs everyone out of Studio, like the console.
- Studio starts with its project and costs its memory whether or not anyone opens it. Starting it on demand is still an option (decision 0003).
- The application asks the platform for a project's site and its keys once it is healthy, and a failure of either is shown in its own place, never in place of the page.

## Deployment

`deploy/console/Dockerfile` builds the application in a Node stage pinned by digest (`SIBILLA_CONSOLE_NODE_IMAGE` in `deploy/versions.env`: `npm ci`, the type check and `vite build`), then `cmd/sibilla-console` on the same pinned Go image as the API, with the build embedded. `deploy/dev/platform.yaml` runs it as a Deployment with an Ingress for `console.sibilla.localhost`. `scripts/env.sh` builds, pushes and deploys it with the rest, `make env-console` rebuilds only it, and `make env-status` has a line for it.

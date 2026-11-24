# A React console, with Platform Kit sections and Studio inside our shell

Run on 2026-11-24 against the local environment (`make env-up`: k3d, operator 0.8.4, Studio `2026.11.02-sha-a05e7ec`), Node 24.22.2, Go 1.27.3, Playwright 1.65.1 with its Chromium 159 and Firefox 159.

Result: it works. A Vite and React application builds with no Next.js package, keeps the access token on the server, runs four Platform Kit sections against our real Management API and frames the stock Studio in both browsers. It is a bigger and more fragile thing than the templates we have. Secrets, users and the tables work against our API as it is; the auth settings half work; storage, logs and suggestions need routes we do not have.

## Criteria (final run)

- `PASS A`: `npm ci` and the production build succeed, the lockfile holds no `next` package, and `tsc` passes.
- `PASS B`: the project list and the overview show the real project, its ref, its URL and its publishable key.
- `PASS C`: a secret added on the Settings page is in `GET /v1/projects/{ref}/secrets` and gone after removing it there; the sign-in addresses saved on the page are what `GET .../config/auth` answers.
- `PASS D`: the users section shows the two users, the tables section the table with its three rows, and an edited cell is in the database.
- `PASS E`: Studio in a frame lists the table in Chromium and Firefox, and Storage, Functions and Realtime land on their Studio page.
- `PASS F`: no answer, cookie or storage the browser can read holds the access token, the secret key or the Envoy credential; a write with no forgery token is 403; a path outside the allow list is 403; a page on another origin cannot frame the console.
- `PASS G`: the browser contacted the console host and the project's Studio host, and nothing else.
- `PASS H`: the numbers of question 5 are below, measured.
- `PASS`: nothing is left behind, and no secret, certificate, browser binary, `node_modules` or build output is committed.
- `PASS`: `gofmt -l spikes/console-react` prints nothing, and `go vet ./...` and `go test ./...` pass in `server/`.

Screenshots of every page at 1440 and 390 pixels are in `.cache/console-react/screens/`, with `requests.json` (every request, host, path and status) and `results.json` next to them.

## The planner's review

Rerun from scratch on 2026-11-24 (`make env-up`, `make env-bootstrap EMAIL=admin@sibilla.localhost`, `verify.sh`): every line passes. Without the bootstrap `verify.sh` stops at once, because it needs the platform token. These points correct the text below or the checks:

- The check that each menu entry lands on its Studio page cannot fail: it looks for words that Studio's own menu always holds. The planner opened seven pages in a frame in both browsers (editor, SQL, policies, storage, functions, users, realtime) and each one ended on its own path, with no error page. The first one in a browser needs a few seconds and shows Studio's "Taking longer than expected" text meanwhile.
- Dropping `frame-ancestors` is not enough to be safe: any origin can then frame Studio. A page on another host of the same domain did frame it, signed in, because the cookie is same-site. That includes every project's own site (`<ref>.site.<domain>`), which runs tenant code. The proxy must replace the directive with `frame-ancestors https://console.<domain>`, not remove it.
- `frame-src` names every host of the domain. It must be `https://*.studio.<domain>`.
- The `sibilla_frame` value goes into `Location` as it is: a ticket address with `sibilla_frame=https://evil.example/` answers 303 to it. It must accept only a path that starts with one slash.
- The leak check never looked for the access token. The planner did, for `sbp_` in every answer of both browsers: none. The allow list lets a page call `POST /platform/access-tokens`, whose answer holds a new token; no page of the spike uses it and it should not be there.
- The check that another origin cannot frame the console passes for any cross-origin frame. What holds is the header, which is checked too.
- Studio can be made to look like a part of the console. With the dark theme set in its `localStorage` (`theme`) and a few CSS rules in its page, its header, its icon menu and its promotion card are gone, and its backgrounds take our colors: the table editor then reads as one application. The proxy can add one stylesheet link to Studio's HTML, with no change to the image. The rules depend on Studio's markup, so they are tied to the pinned version and need a check in the suite that fails when an upgrade moves it. The Studio menu inside a section (schema, policies, migrations) stays, which is useful.
- Studio's colors come from a few CSS variables on `[data-theme="dark"]` (`--hue`, `--chroma`, `--surface`, `--primary`, `--primary-solid` and its foreground, `--brand-*`). Setting them gives our blue and our backgrounds without touching single components.
- Studio is slow today because of us. The proxy in the API reads the project's Envoy credential from Kubernetes on every request, and the Kubernetes client allows 5 reads a second, so a page of about 200 requests takes 27 s to show a table's rows; the same limit delays the API's other reads meanwhile. With the credential kept for 30 s the rows show in 2.5 to 4 s. The fix is on the branch `task/studio-credential-cache`.
- The times below are for a person. They are not measured.

## The five questions

### 1. Does the copied code build and run with Vite and plain React, no Next.js, against a Go proxy in front of our real Management API, with the token kept on the server?

Yes. The copied files are plain React; the only Next.js things in the registry are `next/link` in the dialog footer and the two `app/api` routes, and none of the three is copied. The build is `tsc -b && vite build`, 296 packages in the tree and 25 direct dependencies, and no `next` anywhere.

The proxy is `server/`, 915 lines of Go with the standard library only. It serves the built `dist` from `go:embed`, signs in through `POST /platform/sign-in`, keeps the access token in memory behind a host-only, `HttpOnly`, `Secure`, `SameSite=Lax` cookie, forwards an allow list of API paths with the token added, requires `X-Sibilla-CSRF` on every write, and proxies the Studio hosts. The browser never sees a token: the check searches every answer's headers and body, every cookie and both web storages for the secret key and for the project's real Envoy password, and finds neither.

Three things the copied code needed from us, all in `web/src/platform-kit/README.md`: the openapi-fetch client's base URL is `/api` and it has to add our forgery token; the secrets section calls `FormLabel` outside a `FormField` and crashes the page with the shadcn/ui of today; Monaco loads from a CDN unless it is pointed at our own copy.

### 2. Which sections work against our API as it is?

| Section | Calls it makes | What our API answers | Verdict |
|---|---|---|---|
| Secrets | `GET`, `POST`, `DELETE /v1/projects/{ref}/secrets` | 200, 201, 200 | works unchanged |
| Authentication settings | `GET`, `PATCH /v1/projects/{ref}/config/auth` | 200 for the two fields it sets, 400 for every other field in the form | the form is there, every field but `site_url` and `uri_allow_list` is refused |
| Users | `POST /v1/projects/{ref}/database/query` (`select * from auth.users …`) and the same route for the signups chart | 200 | works unchanged |
| Database tables | `POST /v1/projects/{ref}/database/query` with Platform Kit's `listTablesSql`, then one more per table view | 200 | works unchanged |
| Database row edit | the same route with `UPDATE public."t" SET … WHERE …` | 200 | works unchanged |
| Storage | `GET /v1/projects/{ref}/storage/buckets` | 404 `page not found` | needs a route |
| Logs | `GET /v1/projects/{ref}/analytics/endpoints/logs.all` | 404 | needs a route and a log store behind it |
| Suggestions | `POST /api/ai/sql` and `/v1/projects/{ref}/advisors` | not copied, no route | out of scope |

So of the seven sections Platform Kit ships, three work as they are (secrets, users, database), one half works (auth settings, two fields of about twenty), and three need routes we do not have.

What the Authentication section really shows is the problem. Its general settings form offers `disable_signup` and `external_anonymous_users_enabled`, its email form offers eight more fields, its phone form fifteen, and our `PATCH` refuses every one of them with `this platform does not support these auth settings: …; it sets site_url and uri_allow_list only`. The form is honest about the refusal, but a section whose every control is refused is worse than no section.

The two database tabs are the interesting comparison, and the answer is not the one the brief expected: Platform Kit's table view is a SQL editor with a grid under it, not a table editor. It has no column types, no add-row, no delete, no pagination, no foreign keys, and every cell goes through `JSON.stringify`. For a person who wants to look at their data it is enough; for a person who wants to change it, it is a text box.

### 3. Can the stock Studio be framed inside the shell after the normal hand-off?

Yes, in both browsers, but only after the proxy removes two headers. Nothing else about Studio changes: its own left menu, its own header, its own "Default Project", its own theme and its own fonts all stay inside our frame, and it looks like what it is, a different application in a box.

The headers. Studio answers every page with `X-Frame-Options: DENY` and `Content-Security-Policy: frame-ancestors 'none';`. Either one alone stops the frame. No header of ours can override either, so the change has to be in the proxy that already sits between the browser and Studio: it drops `X-Frame-Options` and takes `frame-ancestors` out of the policy, keeping the rest of it. In `cmd/sibilla-api/studio.go` that is `proxyStudio`, in its `ModifyResponse`, exactly where it already drops `WWW-Authenticate`. The spike does it in `server/app.go`.

The session works in the frame, and this is the part worth writing down. The hand-off ticket becomes a host-only cookie on the Studio host. A frame on the console's origin cannot read or write that cookie, so the hand-off has to happen *inside* the frame: the frame's `src` is the API's own ticket address, which answers 303 to `/`, which Studio sends on to `/project/default`. That works. What does not work is then asking the frame for another page from outside, because its location is not readable across origins. The spike solves it in the proxy: the frame puts the page it wants in a query parameter, and the proxy rewrites the hand-off's `Location: /` to that page. One navigation, no timer, and the menu entry lands where it says.

Which pages open in the frame, in each browser. The brief names five paths; four of them are the hosted dashboard's and answer 404 in self-hosted Studio, so the spike uses the self-hosted spelling of each:

| The brief's path | What self-hosted Studio answers | What the frame shows |
|---|---|---|
| `/project/default/editor` | 200 | Table Editor, the table list and the grid |
| `/sql/new` | 404; `/project/default/sql/new` is 200 | the SQL editor |
| `/auth/policies` | 404; `/project/default/auth/policies` is 308 to `/project/default/database/policies` | the policies page |
| `/storage/buckets` | 404; `/project/default/storage/buckets` is 308 to `/project/default/storage/files` | the Files page with the real bucket |
| `/functions` | 404; `/project/default/functions` is 200 | the Edge Functions page |

In Chromium all five open, the table editor lists `spike_notes`, and Storage, Functions and Realtime each land on their own page. In Firefox the same pages open and the table editor lists `spike_notes` too, but Firefox takes longer to paint a fresh Studio, so the check waits for the table name rather than for a fixed time.

What must change in our headers so that only the console can frame it: in the proxy, `frame-ancestors` must name the console (see the planner's review). The stand-in console sends `X-Frame-Options: SAMEORIGIN` and `frame-ancestors 'self'`. The console's own policy has to name the Studio hosts in `frame-src`, with the port, because a host source without a port matches the scheme's default port only: `frame-src 'self' https://*.sibilla.localhost` blocked the frame on port 18090 until the port was in it.

Two things about framing Studio are worth knowing before anyone builds on it. Studio is a Next.js application that assumes it owns the window: it reads `window.location` for its own routing, it opens its own dialogs over the whole viewport, and at 390 pixels it collapses to its own mobile layout inside our frame. And the frame is a second full Studio load every time a menu entry is clicked, about 680 requests and several seconds, where the templates would have drawn a page.

### 4. How far can our tokens restyle the copied components?

Further than expected, and the reason is that Platform Kit's components are shadcn/ui, which reads its colors from CSS custom properties. `web/src/index.css` maps `--background`, `--foreground`, `--primary`, `--muted`, `--border`, `--ring` and the rest onto `--sib-*`, and every copied component takes our palette without a line of its own changing: the secrets form, the tables grid, the users chart, the buttons, the inputs, the dialogs.

What is left looking foreign:

- The type. Platform Kit's pages are set for a wide dashboard: 20 px headings inside a card, `max-w-3xl` forms centred in a page that is already narrow. Our system says 28 px page header, 16 px body, 14 px in a table, and the copied sections do not follow it.
- The spacing. Platform Kit pads at 6, 8 and 12 units where our scale stops at 48 px, and its cards are `rounded-lg` where ours are 6 px.
- The density. A shadcn/ui table row is 48 px tall with 32 px of horizontal padding; ours is a `--sib-space-2` by `--sib-space-3` cell.
- The Monaco editor, which brings its own `vs-dark` theme and its own fonts, and cannot be talked into our palette without a Monaco theme of our own.
- The toasts. `sonner` draws its own dark panel in the bottom right corner, outside the page, with its own radius and shadow.

So: the colors are ours in an afternoon, the type and the spacing are a week of overriding a component library we do not own, and the result still will not look like the design system, it will look like shadcn/ui in our colors.

### 5. What does the React build cost?

Measured on this machine, in the final run:

| What | Number |
|---|---|
| Direct dependencies | 25, plus 9 dev |
| Packages in the tree | 296 |
| `npm ci`, cold cache | 16.7 s |
| `vite build` (plus `tsc -b`) | 91 s |
| The first page load, compressed | 314 kB: 307 kB of JavaScript and 7 kB of CSS |
| The first page load, as the stand-in serves it | 1074 kB in 7 answers, uncompressed |
| The whole `dist` | 15.1 MB raw, 3.69 MB compressed, 99 files |
| Monaco, on its own chunk, only when a section that runs SQL opens | 1.03 MB compressed |
| Studio in the frame, one page | 682 requests, several seconds |

The 15.1 MB of `dist` is almost all Monaco: its TypeScript worker alone is 7 MB raw and 1.5 MB compressed, and its CSS worker, HTML worker and JSON worker follow. It is behind a dynamic import, so the first page does not pay for it, but the container image carries it and the browser downloads 1 MB the first time somebody opens the Database tab.

The change to the container image build: the console today is one `go build` on the pinned Go image, and the result is a 15 MB distroless binary. A React console needs a Node stage before it: `npm ci`, `tsc -b`, `vite build`, then the Go stage with `go:embed` over the output. That is a second pinned image and a lockfile in the build, and the build goes from seconds to about two minutes. It is not hard, and `deploy/console/Dockerfile` is the only file that changes.

What happens offline: Monaco loads from `jsdelivr.net` by default, and the copied `@monaco-editor/react` does exactly that. A console that loads nothing from outside its own server has to point it at its own copy, which `web/src/lib/monaco.ts` does: `loader.config({ monaco })` with the package imported, and the worker emitted beside it. Without that line the console contacts a CDN the first time somebody opens the Database tab, and criterion G fails.

## Facts in the brief that were wrong or incomplete

- The five Studio paths are the hosted dashboard's. `/sql/new`, `/auth/policies`, `/storage/buckets` and `/functions` all answer 404 in self-hosted Studio; the real ones are `/project/default/sql/new`, `/project/default/auth/policies`, `/project/default/storage/buckets` and `/project/default/functions`, and two of those are 308 redirects to `/project/default/database/policies` and `/project/default/storage/files`.
- "The database section lists the `public` tables and edits existing rows; the SQL editor is read-only" is right about what it does, but the table view is a SQL editor with a grid, not a table editor, and there is no way to add or delete a row.
- "`config/auth` holds `site_url` and `uri_allow_list` only" is right, and it makes the Authentication section mostly unusable: the PATCH refuses every other field the form sends.
- `POST /v1/projects/{ref}/database/query` takes one statement per call: a `create table …; insert …` in one body is 503 `cannot insert multiple commands into a prepared statement`. Platform Kit's `listTablesSql` is one statement, so it is fine; a setup script has to split.
- The Studio proxy has to drop `X-Frame-Options` *and* `frame-ancestors`, not one of the two: both are on every Studio page.
- A project is `ACTIVE_HEALTHY` before its database answers a query, so a setup script needs a retry loop, not a status check.
- An allow list checked against `r.URL.Path` is not a check: Go decodes `%2f` into `/` before the handler runs, so `/v1/projects/<ref>%2fsecrets` arrived as `/v1/projects/<ref>/secrets`, matched, and was forwarded. The check has to read `r.URL.EscapedPath()`, and it has to refuse every percent sign, since no path of ours needs one. The spike had this bug and the browser check caught it: it is the one bug in the proxy the unit tests alone would have missed.
- The Platform Kit registry's `dependencies` list does not include what the files really import: `lucide-react`, `zod`, `sonner`, `@tanstack/react-table`, `cmdk` and `react-markdown` appear only in the files' own imports.
- The registry's `registryDependencies` names twenty shadcn/ui components; what the four sections the spike uses need is fourteen, and `card` comes in only through `chart`.

## What looks wrong in the screenshots

- 390 pixels: the shell's left menu was a 224 px column on a 390 px screen, so every page was pushed off the right edge. It now becomes a row of groups above the page under `md`, and the pages are usable. Studio inside the frame keeps its own mobile layout, which is correct for Studio and does not match ours.
- 390 pixels: the Overview's project URL and the publishable key overflowed their column; they wrap now, and the key is unbroken across lines, which is ugly but readable.
- The copied sections are visibly a different application: Platform Kit's headings are 20 px inside a card that sits under our 28 px page header, its forms are centred with `max-w-3xl` and 48 px of padding, its table rows are 48 px tall, and `sonner`'s toast floats over the bottom right corner in its own panel.
- Studio in the frame brings its own header (a "Default Project" button, a Connect button, a search box, six icon buttons) inside ours, so a person sees two headers and two menus. That is what the brief asked to look at, and it is the strongest argument against the frame: it reads as an application inside an application, not as one product.

## What to do

Go React for the shell, but take far less from Platform Kit than the spike did, and keep Studio for the backend.

The shell is worth it. A left menu with a project switcher, client-side routes and a page that updates without a reload is what the console wants, and the design system is easier to follow in components than in `html/template`. The cost is real and bounded: a Node stage in the image build, a lockfile to keep current, about 300 kB compressed on the first page.

Platform Kit is worth it for two sections only: Secrets and Database's table view. Both work against our API as it is, both are a form and a grid, and both are the kind of thing we would otherwise write twice.

The order I would do it in, with a rough size for each:

1. The shell: Vite, React, the routes, the menu, the tokens, the sign-in through the existing `/platform/sign-in`, the project list and the project page. About 1500 lines, of which 300 are ours and the rest is the copied shadcn/ui components the shell itself uses. Two weeks with the tests.
2. Secrets, copied from Platform Kit unchanged but for the `FormLabel` fix and the client's base URL and forgery token. Two days.
3. The database table view, copied from Platform Kit, with the SQL editor behind a "SQL" tab of its own rather than in place of the grid. A week, because the row editor is the fiddly part.
4. Studio in a frame, for everything else: Storage, Functions, Realtime, Logs, Authentication's providers, the policies. This needs the two headers dropped in `proxyStudio`, which is a two-line change in the API, plus the query-parameter rewrite of the hand-off redirect, which is about twenty. Two days for the API side and the frame, then however long the look takes to accept.
5. Write ourselves, rather than copy: the Overview (it is our status, our URL and our key, and Platform Kit has nothing like it), Settings' sign-in addresses (Platform Kit has no field for them), and the project list.

What I would not do: the Authentication section. A form of twenty fields where our API accepts two is worse than a link to Studio, which has the real thing and works.

## How to run it

```sh
make env-up
make env-bootstrap EMAIL=admin@sibilla.localhost
bash spikes/console-react/verify.sh
```

It needs Docker, Go, Node, `kubectl` and network access to npm and the Playwright browser download. The first run downloads Playwright and its Chromium and Firefox into `.cache/console-react/browsers`, which is gitignored. `SIBILLA_SPIKE_KEEP=1` keeps the console and the project. A full run takes about 6 minutes on a running environment, most of it the project being created and Studio booting in the frame.

`verify.sh` deletes the project it created and stops the console it started, also when a check fails, and it refuses to start when something already answers on its port.

# The `sibilla` CLI

What the `sibilla` binary does, as of task 074. It signs in to one platform, runs every command of the pinned official Supabase CLI against it unmodified (decision 0019), deploys a built folder or an image to a project's site, sets up the app an image runs (decision 0027), and creates projects with or without a backend (decision 0026).

## Commands of our own

| Command | What it does |
|---|---|
| `sibilla` | the banner, on a terminal, and the help on stdout, exit 0. The same for `help`, `--help` and `-h` |
| `sibilla version`, `sibilla --version` | its own version and the official CLI version it is pinned to |
| `sibilla login [--address <url>] [--token <t> \| --token-stdin] [--ca <file>]` | asks what is missing when stdin is a terminal, checks the token with `GET /v1/profile`, writes the configuration and prints `signed in as <email>` |
| `sibilla logout` | removes the configuration. Not being signed in is a success that says so |
| `sibilla whoami` | the email and the platform address, from a live `GET /v1/profile` |
| `sibilla projects` | the table of the design system, from `GET /v1/projects` |
| `sibilla create <name> [--org <slug>] [--no-backend] [--json]` | creates a project, with a backend or only a site, and prints its ref and its site address |
| `sibilla link <name-or-ref> [arguments]` | finds the project by exact ref, else by exact name, and runs the official `link --project-ref <ref>` with the rest of the arguments as they are; a project with no backend is linked by `sibilla` itself (below) |
| `sibilla backend [--project <p>] [--json]` | whether the project has a backend, and its status |
| `sibilla backend add [--project <p>] [--json]` | gives a project with no backend one |
| `sibilla backend remove [--project <p>] [--confirm <name>] [--without-copy] [--json]` | takes the project's backend down and keeps its site |
| `sibilla deploy <dir> [--project <p>] [--json]` | uploads a built folder as the project's next site deploy and prints where it is live |
| `sibilla deploy --image <reference> [--port <n>] [--memory <MiB>] [--no-wait] [--project <p>] [--json]` | deploys an image as the project's site and waits until it is live or failed |
| `sibilla rollback [number] [--no-wait] [--project <p>] [--json]` | makes an earlier deploy live |
| `sibilla deploys [number] [--project <p>] [--json]` | the project's deploys, or one of them, with kind, image, state and reason |
| `sibilla app env (list \| set NAME=value ... \| unset NAME ...) [--project <p>] [--json]` | the app's variables, by name only |
| `sibilla app registry (set <registry> <username> \| show \| clear) [--project <p>] [--json]` | the app's pull credentials |
| `sibilla app logs [--tail <n>] [--previous] [--project <p>]` | the last lines the app wrote |
| `sibilla domains [--project <p>] [--json]` | the project's custom domains, with each one's state and DNS record |
| `sibilla domains add <host> [--project <p>] [--json]` | gives the project's site one more host |
| `sibilla domains remove <host> [--project <p>] [--json]` | takes a host away from the project's site |

`login`, `logout`, `whoami`, `projects`, `version`, `deploy`, `rollback`, `deploys`, `app env`, `app registry`, `domains`, `create` and `backend` take `--json` and print one JSON document each: `{"address":...,"email":...}` for `login` and `whoami`, `{"signed_in":false}` for `logout`, an array of `{"name","ref","status","url"}` for `projects`, `{"version","supabase_cli"}` for `version`, one deploy document for `deploy`, `rollback` and `deploys <number>` (below), `{"project","url","live","pending","deploys":[...]}` for `deploys`, `{"project","variables":[{"name","updated_at"}]}` for `app env`, `{"project","registry","username","updated_at"}` for `app registry` (nulls for none), `{"project":{"name","ref"},"domains":[{"host","url","state","reason","dns":{"type","name","value"}}]}` for `domains`, the project and one domain's fields side by side for `domains add`, `{"project":{"name","ref"},"host","removed":true}` for `domains remove`, `{"name","ref","status","site","url"}` for `create`, `{"project":{"name","ref"},"backend","status"}` for `backend` and `backend add`, and the same with `"final_copy"` for `backend remove`. The status word is the design system's (`healthy`, `coming up`, `upgrading`, `going down`, `failed`, `removed`, `site only` for `INACTIVE`, `removing backend` for `PAUSING`); `site only` is green like `healthy` and `removing backend` cyan like the others on their way. A status we do not know is shown as the API sent it, unpainted.

A command of our own refuses an unknown flag or argument with exit code 2, and so does an argument after a `--`. Every command of ours with `--help` or `-h` prints our own help and exit 0.

## `deploy` and `rollback`

`deploy <dir>` uploads a built folder to a project's site, which answers at `<ref>.site.<domain>`; `docs/spec/sites.md` is the contract on the platform's side.

The project is `--project`, by exact ref and then by exact name, the way `link` finds it. Without it, the project is the linked one, found from the working directory the way the pinned CLI finds it: the working directory is the nearest ancestor holding a `supabase/config.toml`, `config.json` or `config.jsonc`, else the directory the command ran in, and the ref is read from `supabase/.temp/project-ref` under that one. A nested app with a configuration of its own is therefore never deployed to its parent's project. A directory with no link is exit 1 with a hint naming `sibilla link` and `--project`, and a linked ref that is not among the caller's projects is exit 1 naming the ref, the file it came from and the platform.

`<dir>` is required and is exactly one. None or a second one is wrong usage (2); one that is not there, or a file, is exit 1 saying to pass the built folder. `<dir>` itself may be a symlink.

Everything that can be checked without the platform is checked first, and every refusal names the path:

- `index.html` at the root of the folder;
- only regular files: a symlink, a socket or a FIFO is refused without being opened;
- the path rules and the limits of `docs/spec/sites.md` (files, one file, total, path, compressed body);
- regular files named `.DS_Store` or `._*` are the Finder's own and are left out in silence, anywhere in the tree. Every other dot file is refused, never skipped, and a refused folder is named once, not walked.

All the refused paths, a file over its limit included, are listed in one error, at most ten of them and then how many more; the number of files and the total are each an error of their own. An unreadable file or folder is an error. An empty folder is `index.html is missing`.

The archive is a gzipped tar in a private temporary file, unlinked as soon as it is open, so no exit leaves it behind, an interrupt included. Entries are in path order with mode 0644 and no owner, time or local detail, so the same folder gives the same bytes. Nothing holds a whole file or the archive in memory. A file that changes size while it is being read is an error that names it.

Before the upload, `GET /platform/projects/{ref}/site` is asked, so a project that is not `healthy`, a token that is not valid and a platform without site deploys all cost no upload. The upload has a `Content-Length`, is not under the client's 30 s timeout, never follows a redirect, and cannot hang: it fails when no byte moved for 60 s, or when no answer came 5 minutes after the last byte. When the connection breaks after the body was sent, the message says the deploy may be live, and the same holds for a rollback that got no answer or a 5xx.

`deploy` prints one step on stderr, `deploying <name>`, whose last line is the result, `<name> (deploy <n>) is live at <url>`: on a terminal the result replaces the spinner, off one it is the second plain line, and stdout stays empty for a pipe. A refusal before the upload prints the error only. With `--json` there is no step line: one document on stdout, or one error document on stderr.

The platform's own refusals (400, 404, 409, 413) are shown with the platform's message, except the 409 of a project that is not healthy, which reads `the project <name> (<ref>) is not ready yet` with a hint to watch it. A 404 on the site route that is not one of our documents is a platform older than site deploys, and says so. Control characters are stripped from whatever the platform sends, in `--json` too.

The order is what a person can fix first: signed in, then the folder's own checks, then the project (from `--project` or the link on disk), then the platform. A folder the CLI refuses costs no request at all.

`rollback [number]` makes an earlier deploy live: without a number it is the highest deploy below the live one, with one it is that deploy, so the same command goes back and forward. A number is a whole number from 1, and anything else is exit 2 before anything is sent. One line on stdout, `<name> (deploy <n>) is live at <url>`, or the platform's refusal with a hint where there is something to do. No confirmation is asked: a rollback is undone by a rollback. A number that is not a deploy of the project points at the project's Site page on the console, which lists the deploys there are and the one live: `see the project's deploys on https://console.<domain>/projects/<ref>/site`.


## Images

`deploy --image <reference>` deploys an image the owner built and pushed as the project's site; `docs/spec/apps.md` is the contract on the platform's side. The project is found the way `deploy <dir>` finds it. A folder and `--image` together are wrong usage, and so are `--port`, `--memory` and `--no-wait` without `--image`; a port that is not 1 to 65535 and a memory that is not a whole number from 1 are wrong usage before anything is sent. Without `--port` or `--memory` the body names only the image and the platform's defaults apply (3000, 512 MiB); its maximum memory is the install's own, so above it the platform's 400 is shown.

The deploy is sent as `POST /platform/projects/{ref}/site/deploys` with `{"image", "port", "memory_mib"}`. The platform pins a tag to its digest and answers a pending deploy; `deploy` prints a first step, `deploying <image> to <name>`, ending with `deploy <n> of <name> is pending: <image> (sha256:<12 digits>)`, and a second, `waiting for deploy <n> to be ready`, while it asks `GET /site/deploys/<n>` every 2 seconds. It ends with `<name> (deploy <n>) is live at <url>` and exit 0, or with `deploy <n> of <name> failed` and the error `deploy <n> of <name> failed: <reason>`, exit 1, the app's last lines from the reason under it, dimmed, and a hint that the deploy that was live still serves. The wait gives up after 6 minutes, a minute past the platform's own limit, saying the deploy goes on and naming `sibilla deploys <n>`; so does a failed read during the wait. Interrupting the wait stops nothing on the platform. `--no-wait` prints the pending deploy on stdout and returns at once.

`rollback` to a deploy of an image gets a pending deploy back (202) and waits the same way, `--no-wait` included. A rollback to files is live at once, as before.

With `--json` there are no step lines: the deploy document on stdout once it is live (or pending, with `--no-wait`), or one error document on stderr for a failure; the full reason is in `sibilla deploys <n> --json`. The deploy document is `{"project":{"name","ref"},"number","url","created_at","created_by","live","files","bytes","kind","image","digest","port","memory_mib","state","reason"}`, the platform's own fields; a platform older than apps names no kind or state, which reads as `files` and `ready`.

`deploys` reads `GET /platform/projects/{ref}/site` and prints the table `DEPLOY`, `KIND`, `CONTENT` (`<image> (sha256:<12 digits>)`, or `<n> files, <size>`), `STATE` (`live` green, `ready`, `pending` cyan, `failed` red) and `CREATED`, newest first, then one line `deploy <n>: <reason>` with the first line of each failed deploy's reason. `deploys <n>` reads `GET /site/deploys/<n>` and prints the deploy's state, kind, image, full digest, port, memory, when and by whom, and the whole reason. A number is checked the way `rollback` checks it.

## `app`

`app` sets up the app a project's image runs. The project is found the way `deploy` finds it, the routes are those of `docs/spec/apps.md`, and the command is ours outright.

- `app env list` prints the table `NAME`, `UPDATED`, or `the app of <name> has no variables`. A value is never read back.
- `app env set NAME=value ...` sends every pair in one `PUT /app/env` and prints the names set and that a running app restarts with them. One `NAME` alone reads its value from stdin, so a secret stays out of the shell's history: typed without echo on a terminal, the whole of a pipe otherwise (at most 64 KiB) less one ending newline. Two names alone, a name twice and an empty name are wrong usage. Names are checked by the platform.
- `app env unset NAME ...` sends them as `unset` in one request.
- `app registry set <registry> <username>` reads the token from stdin the same way, trimmed, and an empty one is wrong usage; it prints `<name> pulls its images from <registry> as <username>`. `show` prints the same, or `<name> has no pull credentials: its images are pulled anonymously` (exit 0). `clear` removes them; clearing none is the platform's 404, exit 1. The token is never printed.
- `app logs [--tail <n>] [--previous]` prints the platform's plain text on stdout, 200 lines unless `--tail` (1 to 1000) says otherwise, and with `--previous` the run before the last restart. Control characters are stripped and escape sequences dropped whole, lines and tabs kept. No app running is exit 1 with a hint to deploy one. It takes no `--json`.

Anything else after `app`, `app env` or `app registry` is wrong usage (2) and sends nothing.

## `domains`

`domains` lists, adds and removes the hosts a project's site answers on besides `<ref>.site.<domain>`; the routes and their rules are in `docs/spec/sites.md`. The project is found the way `deploy` finds it: `--project` by exact ref, then by exact name, else the linked one. The command is ours outright: the official CLI's `domains` manages the hosted platform's custom hostname for a project's API, which this platform does not have, so it is never passed through.

- `sibilla domains` prints the table `HOST`, `STATE`, `DNS RECORD` (`CNAME <ref>.site.<domain>`), the state in the design system's colors (`ready` green, `waiting` cyan, `failed` red), and then one line `<host>: <reason>` for each domain that is not ready. With none: `<name> has no custom domain: add one with sibilla domains add <host>`.
- `sibilla domains add <host>` prints `<host> is a domain of <name> (<ref>)` and the record to set, with the apex's A record named too, and that the certificate comes once the name resolves.
- `sibilla domains remove <host>` prints `<host> is not a domain of <name> (<ref>) any more`. No confirmation is asked: a domain is added back with one command.

Anything but nothing, `add <host>` or `remove <host>` is wrong usage (2) and sends nothing. The platform's refusals are shown with its message, the 409 of a project that is not healthy reads as it does for `deploy`.

## Projects with and without a backend

Decision 0026: a project can be only a site, get a backend later and lose it again (`docs/spec/projects.md`, "Projects without a backend"). Both commands are ours outright: the pinned official CLI has no `create` and no `backend`, and its `projects create` stays passed through.

`create <name>` reads `GET /v1/organizations` and sends `POST /v1/projects` with the name and `organization_slug`. The organization is `--org`, by slug or by name, else the caller's only one; more than one without `--org` is wrong usage (2) and lists the slugs, and an `--org` that is not one of the caller's is exit 1. With `--no-backend` the body also carries `"backend": false`; without it the body is the official CLI's. It prints `<name> (<ref>) is created`, the site address `<ref>.site.<domain>`, and either that the backend is coming up or how to deploy and add one. A platform that answers a `--no-backend` create with anything but `INACTIVE` is older than projects without a backend and installed one: that is exit 1, saying so.

The `backend` commands find the project the way `deploy` does: `--project` by exact ref, then by exact name, else the linked one. Anything but nothing, `add` or `remove` is wrong usage, and so is `--confirm` or `--without-copy` on anything but `remove`.

- `backend` prints `<name> (<ref>) has no backend: add one with sibilla backend add` for `INACTIVE`, else `<name> (<ref>) has a backend: <status>`.
- `backend add` sends `POST /platform/projects/{ref}/backend` and prints `<name> (<ref>) is getting a backend: coming up` and the command to watch it. The platform's refusals (a project that has a backend, the quota) are shown with its message.
- `backend remove` needs the project's name: on a terminal it prints on stderr what goes (the database, the users, the files, the functions and their secrets, the keys), what stays (the site, its domains, its sign-in settings) and where the final copy will be, then asks for the name; off a terminal `--confirm <name>` is required, and without it the command is wrong usage (2) and sends nothing. A name that is not exactly the project's is exit 1 and nothing is sent. A project with no backend, or one already `PAUSING`, is exit 1 before anything is sent.
- Before it asks, `backend remove` reads `GET /platform/projects/{ref}/backups`. With backups on, the final copy is required and `--without-copy` is exit 1. With no backups, the data is lost, and the command needs `--without-copy` (exit 1 with that hint otherwise), which it sends as `"without_copy": true`. A backend that is not healthy cannot answer that route (409): the removal is then sent with the flags as given, and the platform's own 409 for a missing `without_copy` gets the `--without-copy` hint.
- It sends `DELETE /platform/projects/{ref}/backend` with `{"name": ...}` and prints `the backend of <name> (<ref>) is going: removing backend`, then where the final copy is (the platform's backups, which `sibilla-api admin restore` brings back into a new project, or none), and that the site stays at its address.

`link <name-or-ref>` on a project whose status is `INACTIVE` does not pass through, because the official `link` stops on it with `project is paused`. It writes `supabase/.temp/project-ref` in the working directory the pinned CLI would use (the nearest ancestor with a project configuration, else the directory it ran in, or `--workdir` as given), which is where `deploy` reads it, and prints `<name> (<ref>) is linked; it has no backend, so only sibilla deploy, rollback and domains work here`. The official link's other arguments are about the database and are not read. On any other status it passes through as before.

## `projects`

`sibilla projects` is ours only with no argument or exactly `--json`. `projects list`, `projects --help` and `projects -o=json` are the official CLI's and are passed through, like any other command.

## The address

A platform lives under one domain, and a port is the same for every host of it, so the address a person types is enough to derive everything: the API is `api.<domain>`, the console `console.<domain>`, a project `<ref>.<domain>`.

`sibilla login --address` applies these rules:

- a bare domain gets `https://`;
- `http://` is refused, because the token would travel in clear;
- a path, a query, a fragment, credentials or an empty host is refused;
- a trailing slash is dropped and the host is lowercased;
- the host has to be a DNS name: lowercase letters, digits and hyphens per label, no empty label, at most 63 characters per label and 253 in all, and no label starting or ending with a hyphen. An IP address is refused, because the API, the console and every project are subdomains of the domain;
- a port has to be between 1 and 65535.

Every refusal says what is wrong and what to type instead.

## The configuration

The directory is `$SIBILLA_CONFIG_DIR`, else `$XDG_CONFIG_HOME/sibilla`, else `~/.config/sibilla`. The directory is 0700 and every file 0600, also when they already existed with wider modes; each file is written to a temporary name and renamed, and a failed login changes nothing on disk.

| File | What it holds |
|---|---|
| `platform.json` | `{"address": ..., "email": ...}` |
| `profile.yaml` | the official CLI's profile: `name: sibilla`, `api_url`, `dashboard_url`, `project_host` without the port |
| `token` | the access token |
| `ca.crt` | the copy of the `--ca` file, when a login gave one |

A login without `--ca` removes the `ca.crt` of an earlier one, and the joined certificate file of an earlier pass-through. The token is never printed, logged or put on a command line: `--token-stdin` exists for scripts, and a terminal prompt reads it without echo.

A login writes every file to a temporary name first and renames them at the end, the token last, and it removes the token before the new files land: a run that dies halfway leaves nobody signed in, never one platform's address with another's token.

`logout` removes the files a login wrote, and the directory only when that leaves it empty. A file somebody else put there stays, and so does its directory.

An answer to `GET /v1/profile` without a `primary_email` is not a platform: a login that gets one writes nothing and says the host did not answer as a Sibilla platform, and so do a 3xx and any non-200 other than 401.

## The pass-through

Any other first argument runs the official CLI with every argument as given, after `--profile <config dir>/profile.yaml`, in place of this process (`syscall.Exec`), so the streams, the signals and the exit code are the official CLI's own. That includes `projects` with a subcommand and `link` without a project name.

The child's environment is ours with:

- `SUPABASE_ACCESS_TOKEN` and `SUPABASE_PROFILE` of the caller removed and our token in their place: a token for one platform must not be sent to another;
- the caller's copy of every variable we set dropped first, because `syscall.Exec` does not dedupe and the first copy is the one a program reads;
- `SUPABASE_TELEMETRY_DISABLED=1`, `DO_NOT_TRACK=1`, `SUPABASE_NO_UPDATE_NOTIFIER=1`;
- `NODE_EXTRA_CA_CERTS` at our `ca.crt`, when there is one. A caller's own `NODE_EXTRA_CA_CERTS` is joined with ours in one private file, so the child trusts both.

Rules:

- `--profile` or `--profile=...` anywhere before a `--` is refused with exit code 2 and a hint to run `supabase` itself: the last flag wins, so it would send the platform's token somewhere else.
- Signed out, a passed-through command exits 1 with a hint to run `sibilla login`, and nothing runs, so nothing can fall back to supabase.com. Signed in means the platform, the profile and the token are all in the configuration. The one exception is `--help` or `-h` before a `--`: help needs no token, so it runs with no profile and no token.

## Finding the official CLI

1. `SIBILLA_SUPABASE_CLI=<path>`, when it is set. A bare name is made absolute against the working directory, never looked up in `PATH`, and the binary's own `--version` must be the pin, checked on each run; otherwise the error names both versions. This comes first, because it is the way out of every other failure here, a platform with no pin included.
2. The copy in the cache: `$XDG_CACHE_HOME/sibilla/supabase-cli/<version>-<os>-<arch>/supabase`, else the same under `~/.cache`.
3. A download of the pinned release, once, as a step on stderr that ends with where the binary landed. Its SHA-256 is checked against the pin before anything is unpacked, only the `supabase` file is taken out, its size is bounded, and it is renamed into place: an interrupted or wrong download is never run, and two first runs at once do not break each other.

`supabase` from `PATH` is never used. A platform with no pin, a failed download, an archive that is not the binary and a wrong checksum each have an error of their own that names `SIBILLA_SUPABASE_CLI` as the way out.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | success |
| 1 | a failure: the platform refused the token, the project is not there, a download failed, the folder holds a path a deploy cannot take |
| 2 | wrong usage: an unknown flag, a missing one, `--profile`, a rollback number that is not a whole number from 1, `--image` with a folder, a port or memory that is not a number in range, `backend remove` off a terminal without `--confirm`, `create` with several organizations and no `--org` |
| the official CLI's own | a passed-through command |

## Where the pins are

`SUPABASE_CLI_VERSION` and the four archive checksums are in `deploy/versions.env`; `deploy/versions.go` parses them and `deploy/versions_test.go` keeps the version equal to the one in `e2e/package.json`. `make cli` builds the host's own binary into `.cache/bin/sibilla`, and `make dist` builds the four platforms into `cli/sibilla-<os>-<arch>` in the bundle.

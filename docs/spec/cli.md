# The `sibilla` CLI

What the `sibilla` binary does, as of task 036. It signs in to one platform and runs every command of the pinned official Supabase CLI against it, unmodified (decision 0019).

## Commands of our own

| Command | What it does |
|---|---|
| `sibilla` | the banner, on a terminal, and the help on stdout, exit 0. The same for `help`, `--help` and `-h` |
| `sibilla version`, `sibilla --version` | its own version and the official CLI version it is pinned to |
| `sibilla login [--address <url>] [--token <t> \| --token-stdin] [--ca <file>]` | asks what is missing when stdin is a terminal, checks the token with `GET /v1/profile`, writes the configuration and prints `signed in as <email>` |
| `sibilla logout` | removes the configuration. Not being signed in is a success that says so |
| `sibilla whoami` | the email and the platform address, from a live `GET /v1/profile` |
| `sibilla projects` | the table of the design system, from `GET /v1/projects` |
| `sibilla link <name-or-ref> [arguments]` | finds the project by exact ref, else by exact name, and runs the official `link --project-ref <ref>` with the rest of the arguments as they are |

`login`, `logout`, `whoami`, `projects` and `version` take `--json` and print one JSON document each: `{"address":...,"email":...}` for `login` and `whoami`, `{"signed_in":false}` for `logout`, an array of `{"name","ref","status","url"}` for `projects`, `{"version","supabase_cli"}` for `version`. The status word is the design system's (`healthy`, `coming up`, `upgrading`, `going down`, `failed`, `removed`); a status we do not know is shown as the API sent it, unpainted.

A command of our own refuses an unknown flag or argument with exit code 2, and so does an argument after a `--`. `login`, `logout`, `whoami` and `version` with `--help` or `-h` print our own help and exit 0.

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
| 1 | a failure: the platform refused the token, the project is not there, a download failed |
| 2 | wrong usage: an unknown flag, a missing one, `--profile` |
| the official CLI's own | a passed-through command |

## Where the pins are

`SUPABASE_CLI_VERSION` and the four archive checksums are in `deploy/versions.env`; `deploy/versions.go` parses them and `deploy/versions_test.go` keeps the version equal to the one in `e2e/package.json`. `make cli` builds the host's own binary into `.cache/bin/sibilla`, and `make dist` builds the four platforms into `cli/sibilla-<os>-<arch>` in the bundle.

# Backlog

Known gaps that are nobody's task yet. Milestones are in `roadmap.md`; a gap leaves this list when its brief is written.

| Gap | Where it comes from |
|---|---|
| The Domains card of the Site page is crowded: an intro sentence, the sign-in hint under every state, the DNS record and its apex note in a table wider than the card, so it scrolls sideways even on a desktop. Labels and data only: the domain, its state, the record to copy; the sign-in hint once, or as a link to Settings | Marco, 2026-11-28 |
| Switching project shows the next project's ref as the title and "Reading the project..." under it before the page appears: keep the page's frame steady while the next project loads (keep the previous page until the new data is in, or a skeleton of the same layout), with no jump of title or text | Marco, 2026-11-28 |
| Static sites with no backend: a project today always runs the whole stack (Postgres, auth, Studio and the rest) even when the app is only HTML, CSS and JS. Let a project be a site only: no namespace and no Helm release, just deploys, rollback and custom domains through `sibilla-sites`, which already serves sites from the platform's own database; it could become a full project later by adding the backend. Optional: a site behind a password, with the files encrypted on the laptop and decrypted in the browser, so the server never holds them in clear | Marco, 2026-11-28 |
| `GET /v1/organizations` answers `{"id","name"}` with no `slug`, so the official CLI's `orgs list` (and `sibilla orgs list`) fails with `SchemaError(Missing key at [0]["slug"])` | a user, 2026-11-28 |
| The sidebar's footer (the user's address, Access tokens, Sign out) sits at the end of the menu's content and scrolls away with it: keep it pinned to the bottom of the sidebar, always visible | Marco, 2026-11-28 |
| The Mail section makes Settings very long: move it to a page of its own (Supabase keeps it under Authentication, Emails), one mail at a time, with a preview of the template rendered with sample data in a sandboxed frame | Marco, 2026-11-28 |
| Access tokens lists revoked tokens forever: hide revoked (and expired) ones, with a way to show them | Marco, 2026-11-28 |
| The page header differs on every page (Settings "notes settings" with a rule, Realtime a title with the project beside it, Site the name with its URL and state, the overview the name over the mountain with state and ref): one header for every page of a project, with the section as the title | Marco, 2026-11-28 |
| The project switcher opens the browser's native `<select>` list, which ignores the design system: a menu of our own, like the rest of the console | Marco, 2026-11-28 |
| The console shows the platform's version and whether a newer release exists, with the command to run (no upgrade from the console: it needs root on the host) | Marco, 2026-11-28 |
| Upgrading k3s, the operator chart, cert-manager and a project's own service images (Postgres, GoTrue and the rest), tried on the box: today an upgrade refuses a bundle that moves them, so security fixes upstream cannot reach an install | Marco, 2026-11-28 |
| A link to sign in lasts 24 hours (GoTrue's default `GOTRUE_MAILER_OTP_EXP`) and a project cannot set it; an app whose mail says one hour is wrong | moving a real app, 2026-11-28 |
| Back and forward in the console can stay inside Studio: Studio adds history entries of its own from inside the frame (its editor opens the last table), so `console-studio.test.ts` "back and forward go through the console's pages" fails now and then. The spec promises the back button walks the console's pages | task 048, Marco 2026-11-27 |
| `supabase config push` stops at `GET /v1/projects/{ref}/billing/addons` and needs `GET /v2/projects/{ref}/config`, and after the PATCH it decodes the whole `AuthConfigResponse` (239 keys) while the platform answers only the fields it honours | tasks 034 and 053 |
| No password reset, no way to invite members | Marco |
| A function's `entrypoint_path` is not validated by the API | milestone 2 review, in the handoff |
| The functions main service fetches `jose` from JSR when its pod starts, so a server with no outbound network cannot serve functions | milestone 2 review, in the handoff |
| The API logs every functions-sync poll, one line per project every 2 s | milestone 2 run, in the handoff |
| Projects created before task 030 have no sync token and no Edge Runtime | milestone 2 run, in the handoff |
| `database/query` takes one statement per call | milestone 2 run, in the handoff |
| `env-up` does not check the free space: the image import takes about 19 GB at its peak, and a run started with 19 to 24 GB free hit the kubelet's disk pressure (the API stops answering) | task 036, in the handoff |
| A CI job for the VM, if a runner has KVM | milestone 1 |
| Nothing limits how many site deploys a project keeps, nor deletes one | decision 0020 |
| `serve-sites` logs in as the platform's own database user: the read-only session is a guard against mistakes, not a boundary. A role that reads only the sites tables would be one | task 037 |
| A readable site address instead of `<ref>.site.<domain>`: unique names, and what happens when one changes | Marco, 2026-11-24 |
| `GET /platform/projects/{ref}/site` answers 409 "its site cannot be changed" while a project is not healthy, also to who only reads it | milestone 3 review |
| Nothing limits the uploads a user runs at the same time, so the API's temporary space can fill | milestone 3 review |
| On a slow disk the first project can take k3s down for 10 s: the kubelet pulls the project's images in parallel (`serializeImagePulls` is false in k3s), the disk stalls, the compaction of k3s's SQLite database passes its deadline and k3s exits (`Transaction commit failed: sql: transaction has already been committed or rolled back`). systemd restarts it, the pods stay up, an install in progress goes on. Serial pulls in the kubelet configuration, or the project's images in the bundle, are the candidates | the first real install, 2026-11-24 |
| The first project of an install waits for about 2 GB of images, 7 minutes on a small arm64 cloud server, and the console only says "coming up" | the first real install, 2026-11-24 |
| The disk needs about 12 GB for k3s, the platform and the images of one project, and `install.sh` checks nothing | the first real install, 2026-11-24 |
| `sibilla db push` without `--remote` is the official CLI's push to a local stack, and fails with "Make sure Docker is running" in a linked folder | the first real install, 2026-11-24 |
| GoTrue logs on every mail that the project's host is not in `GOTRUE_MAILER_EXTERNAL_HOSTS`; the links are right all the same | the first real install, 2026-11-24 |
| Only `console-studio.test.ts` survives `ERR_NETWORK_CHANGED` (a Docker network made or removed on the host while Chromium loads a page): the other browser files fail, and a run has to be repeated | task 043 |
| The Functions section shows Studio's "Failed to retrieve edge functions": self-hosted Studio reads functions from a folder on its own disk, and ours live in the platform database. A page of our own (the list from the API, as the CLI deploys them) instead of the frame, or the folder filled for Studio. The suite's check passed because the error holds the word it looks for | Marco, 2026-11-26 |
| Every backend page opens Studio from nothing ("Studio is opening", several seconds) and so does every tab: keep one frame alive across the sections and move it inside Studio instead of asking a new ticket each time | Marco, 2026-11-26 |
| `sibilla deploy` on an empty folder says "index.html is missing, pass the built folder itself, not the folder that holds it": it should say the folder is empty (or what is in it), and name the subfolder when one level down holds an `index.html` | Marco, 2026-11-26 |
| A removed custom domain, and a deleted project's site, leave their certificate's Secret in `sibilla-system`: cert-manager keeps the Secrets it issued unless it runs with `--enable-certificate-owner-ref`, and the upgrade does not reconfigure cert-manager. Harmless (re-adding the host reuses it; a ref is never reused), but they pile up | task 050, decision 0023, task 063 |
| The upgrade test installs with the operator's own certificate, which has no issuer, so it cannot carry a custom domain across an upgrade: the box would need a CA issuer like the local environment's | task 050 |

# Backlog

Known gaps that are nobody's task yet. Milestones are in `roadmap.md`; a gap leaves this list when its brief is written.

| Gap | Where it comes from |
|---|---|
| To evaluate: site files are stored uncompressed (`site_bodies.body` is `STORAGE EXTERNAL`, so a `Range` read fetches only its bytes), and HTML, JS and CSS take 3 to 5 times their gzipped size in the platform database; Traefik compresses on every response. Store text bodies compressed and serve them as they are to a client that accepts the encoding, decompressing only for a `Range` request or a client that does not; weigh the CPU and the code against the space | Marco, 2026-11-29 |
| Static sites with no backend: a project today always runs the whole stack (Postgres, auth, Studio and the rest) even when the app is only HTML, CSS and JS. Let a project be a site only: no namespace and no Helm release, just deploys, rollback and custom domains through `sibilla-sites`, which already serves sites from the platform's own database; it could become a full project later by adding the backend. Optional: a site behind a password, with the files encrypted on the laptop and decrypted in the browser, so the server never holds them in clear | Marco, 2026-11-28 |
| `GET /v1/organizations` answers `{"id","name"}` with no `slug`, so the official CLI's `orgs list` (and `sibilla orgs list`) fails with `SchemaError(Missing key at [0]["slug"])` | a user, 2026-11-28 |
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
| Every backend page opens Studio from nothing ("Studio is opening", several seconds) and so does every tab: keep one frame alive across the sections and move it inside Studio instead of asking a new ticket each time | Marco, 2026-11-26 |
| `sibilla deploy` on an empty folder says "index.html is missing, pass the built folder itself, not the folder that holds it": it should say the folder is empty (or what is in it), and name the subfolder when one level down holds an `index.html` | Marco, 2026-11-26 |
| A removed custom domain, and a deleted project's site, leave their certificate's Secret in `sibilla-system`: cert-manager keeps the Secrets it issued unless it runs with `--enable-certificate-owner-ref`, and the upgrade does not reconfigure cert-manager. Harmless (re-adding the host reuses it; a ref is never reused), but they pile up | task 050, decision 0023, task 063 |
| The upgrade test installs with the operator's own certificate, which has no issuer, so it cannot carry a custom domain across an upgrade: the box would need a CA issuer like the local environment's | task 050 |
| The console's deploys table cuts a long image name at 390 px instead of wrapping it | task 075 |
| An access token reaches every project of its user: a CI secret that deploys one site can also drive every other project. A token scoped to one project (and to deploys) would fit CI | moving the first app, 2026-11-30 |
| A custom domain added before its DNS record exists stays waiting while the server's resolver caches the NXDOMAIN answer (the zone's negative TTL, 1800 s on Cloudflare), and `domains remove` plus `add` reuses the same challenge and token, so it does not restart it | the owner's server, 2026-12-13 |
| Right after a change of auth settings, the auth pod's switch can drop a request: `admin.createUser` got a 503 (91 bytes, from the proxy in front of auth) about 6 s after the rollout, once in `auth-mail`. Retries would live in the proxy config the operator generates | e2e run, 2026-12-13 |
| Removing a backend right after adding it fails its final copy with "there is no copy of the project's keys in the archive", and the reconciler retries after 5 minutes: slow, not wrong | e2e run, 2026-12-13 |
| Sites answer 503 for the seconds the platform database restarts, which an upgrade does whenever the backup image changes: the sites server reads every site from that database. A cache in the sites server would close the gap | task 086 |
| A project's Postgres with the spec without backups (`fsGroup` and no `fsGroupChangePolicy: OnRootMismatch`) crash-looped on its existing data folder after a rollback, because the folder became group-writable. Not verified on a plain restart of an install without backups | task 086 |
| The API exits instead of retrying when the platform database refuses it at start, so an upgrade that restarts that database waits on the API's crash backoff | task 086 |

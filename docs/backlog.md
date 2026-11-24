# Backlog

Known gaps that are nobody's task yet. Milestones are in `roadmap.md`; a gap leaves this list when its brief is written.

| Gap | Where it comes from |
|---|---|
| The React console with Studio inside (decision 0021), which is the design pass Marco asked for on 2026-11-23 | Marco, 2026-11-24 |
| `supabase config push` stops at `GET /v1/projects/{ref}/billing/addons` and needs `GET /v2/projects/{ref}/config` | task 034 |
| No rate limit or lockout on sign-in | `spec/console.md`, Limits |
| No password reset, no way to invite members | Marco |
| No `.dockerignore`: each API build adds about a gigabyte of build cache | milestone 2 run, in the handoff |
| A function's `entrypoint_path` is not validated by the API | milestone 2 review, in the handoff |
| The functions main service fetches `jose` from JSR when its pod starts, so a server with no outbound network cannot serve functions | milestone 2 review, in the handoff |
| The API logs every functions-sync poll, one line per project every 2 s | milestone 2 run, in the handoff |
| Projects created before task 030 have no sync token and no Edge Runtime | milestone 2 run, in the handoff |
| `database/query` takes one statement per call | milestone 2 run, in the handoff |
| The database calls the project's functions by an internal gateway name in the local setups; check the public URL on a real server | experiment B |
| `env-up` does not check the free space: the image import takes about 19 GB at its peak, and a run started with 19 to 24 GB free hit the kubelet's disk pressure (the API stops answering) | task 036, in the handoff |
| A first real install with Let's Encrypt on a public domain (needs Marco's domain and server) | task 033 |
| A CI job for the VM, if a runner has KVM | milestone 1 |
| Nothing limits how many site deploys a project keeps, nor deletes one | decision 0020 |
| `serve-sites` logs in as the platform's own database user: the read-only session is a guard against mistakes, not a boundary. A role that reads only the sites tables would be one | task 037 |
| An install cannot be upgraded to a newer bundle: a second `install.sh` run changes only the certificate | task 037, `install.md` |
| A readable site address instead of `<ref>.site.<domain>`: unique names, and what happens when one changes | Marco, 2026-11-24 |
| `GET /platform/projects/{ref}/site` answers 409 "its site cannot be changed" while a project is not healthy, also to who only reads it | milestone 3 review |
| Nothing limits the uploads a user runs at the same time, so the API's temporary space can fill | milestone 3 review |
| `install.sh` and the bundle are amd64 only; the local environment and the suite already run on arm64 | Marco's search for a server, 2026-11-24 |

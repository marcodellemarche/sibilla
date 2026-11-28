# 061: Site-only projects, the design

## Goal

A decision record and a spec for projects that are only a site, with no backend stack, and that can grow a backend later or drop it. No code in this task: the output is what the implementation tasks will be written from.

## Context

- Today every project runs the whole stack: a namespace, the operator's Helm release, Postgres, GoTrue, PostgREST, Realtime, Storage, Studio, the functions runtime (`internal/engine`, decisions 0004, 0008, 0011). Its site is served by `sibilla-sites` from the platform's own database (decision 0020, `docs/spec/sites.md`), with custom domains (decision 0023) and deploys through `sibilla deploy` and `actions/deploy`.
- Many apps are only HTML, CSS and JS (a landing page, a small static app): for them the stack is about a gigabyte of memory and minutes of image pulls for nothing.
- The owner's direction (2026-11-28): one project identity whose backend can be turned on and off. Proposed shape, to be challenged, not copied:
  - A project is created with or without a backend. Without one it has a ref, a name, a site, domains and access, and no namespace.
  - Adding a backend later provisions the stack on the same ref: site URL, domains and deploys do not change; the keys are born then.
  - Removing a backend takes the stack down after a confirmation that names the project and a final dump; the site stays.
  - The official Supabase CLI and supabase-js against a project with no backend fail with a clear message, not a crash or a hang.
- Read before writing: `docs/vision.md`, `docs/architecture/overview.md`, decisions 0002, 0004, 0020, 0022, 0023, 0024, `docs/spec/projects.md`, `docs/spec/sites.md`, `docs/spec/console.md`, `docs/spec/cli.md`, and the code paths they name (project create and delete in `cmd/sibilla-api`, the reconciler, `internal/store` for the projects table and its statuses).

## Scope

1. `docs/decisions/0026-site-only-projects.md`: the model and why, the alternatives considered (for example a separate "site" kind with no path to a backend, or a backend that is always there but scaled to zero) and why not.
2. A spec section (in `docs/spec/projects.md` and `docs/spec/sites.md`, marked "planned") that settles:
   - The project's states with and without a backend, and the transitions (create either way, add backend, remove backend, delete), including what each Management API route answers for a project with no backend (`GET /v1/projects/{ref}`, `api-keys`, `database/*`, `functions/*`, `config/*`), and what the official CLI then prints.
   - The API: how a create asks for no backend, how a backend is added and removed, what the status field says. Stay compatible with the official API's shapes where a route exists there.
   - The console: the Projects list and the project pages for a project with no backend (which sections exist, the one action that adds a backend), and removing one.
   - The CLI (`sibilla`): create without a backend, add, remove.
   - Upgrades (decision 0022, task 058's one at a time), backups (decision 0024: nothing to back up without a backend; what a removed backend leaves), quotas, the reconciler.
   - Edge cases: a site whose app code calls a backend that is not there; adding a backend while a deploy runs; removing one while Studio is open; domains and sign-in addresses across the change.
3. A short plan: the implementation split into reviewable tasks, in order, each with its acceptance in one or two lines.

## Out of scope

- Any code change.
- Static hosting outside the platform (object storage buckets, CDNs).

## Acceptance criteria

- [ ] The decision and the spec answer every bullet of Scope 2, or name it as an open question for the owner, in a short list at the end of the decision.
- [ ] Every claim about current behaviour points at the code or doc it comes from.
- [ ] `make check` passes (docs only, it should).

## Report

The model in five lines, the open questions for the owner, the proposed task split.

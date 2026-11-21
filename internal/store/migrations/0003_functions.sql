-- A project's Edge Functions and what each deploy uploaded. The eszip body and
-- the source files are kept byte for byte: whoever serves a function serves
-- what the client uploaded, it does not rebuild anything.

create table project_functions (
    project_ref text not null references projects (ref),
    slug text not null check (slug ~ '^[A-Za-z][A-Za-z0-9_-]*$'),
    name text not null check (length(name) between 1 and 200),
    version integer not null check (version >= 1),
    status text not null check (status in ('ACTIVE', 'REMOVED')),
    verify_jwt boolean,
    entrypoint_path text,
    import_map_path text,
    static_patterns text[] not null default '{}',
    -- The SHA-256 of a bundled upload's body, as the client sent it. It is what
    -- the CLI compares to decide a deploy has nothing to do.
    ezbr_sha256 text check (ezbr_sha256 ~* '^[0-9a-f]{64}$'),
    -- The eszip body of a bundled upload; null for a sources upload.
    eszip bytea,
    created_at timestamptz not null default now(),
    updated_at timestamptz not null default now(),
    deleted_at timestamptz,
    primary key (project_ref, slug),
    -- A deleted function keeps its slug and its version, and no code.
    constraint project_functions_removed_matches_status check ((status = 'REMOVED') = (deleted_at is not null)),
    constraint project_functions_removed_has_no_code check (status <> 'REMOVED' or eszip is null)
);

-- The sources of an --use-api upload, one row per file, under the path the CLI
-- uploaded them with: workdir-relative, so the layout imports resolve against
-- is the one the client had.
create table function_files (
    project_ref text not null,
    slug text not null,
    path text not null check (
        path <> ''
        and path !~ '^/'
        and path !~ '(^|/)\.\.(/|$)'
        and path !~ '\\'
    ),
    body bytea not null,
    primary key (project_ref, slug, path),
    foreign key (project_ref, slug) references project_functions (project_ref, slug) on delete cascade
);

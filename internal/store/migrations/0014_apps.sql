-- Apps (decision 0027): a deploy is either files or an image the owner built.
-- An image deploy waits as the project's pending deploy until its app is ready,
-- then becomes the live one; a file deploy is ready the moment it is stored.

alter table site_deploys
    add column kind text not null default 'files' check (kind in ('files', 'image')),
    -- The reference as the deploy named it, and the same image pinned by digest.
    add column image text,
    add column image_digest text,
    add column port integer check (port between 1 and 65535),
    add column memory_mib integer check (memory_mib >= 1),
    add column state text not null default 'ready' check (state in ('pending', 'ready', 'failed')),
    add column reason text not null default '',
    add constraint site_deploys_kind_shape check (
        (kind = 'files' and image is null and image_digest is null and port is null and memory_mib is null)
        or (kind = 'image' and image is not null and image_digest is not null and port is not null and memory_mib is not null)
    );

alter table project_sites
    add column pending_deploy integer,
    add column pending_since timestamptz,
    add constraint project_sites_pending_fkey foreign key (project_ref, pending_deploy)
        references site_deploys (project_ref, number),
    add constraint project_sites_pending_shape check ((pending_deploy is null) = (pending_since is null));

-- The app's variables, written into one Secret in its namespace.
create table app_variables (
    project_ref text not null references projects (ref) on delete cascade,
    name text not null check (name ~ '^[A-Za-z_][A-Za-z0-9_]*$' and length(name) <= 256),
    value text not null,
    updated_at timestamptz not null default now(),
    primary key (project_ref, name)
);

-- The one set of pull credentials a project may keep for a private image.
create table app_registries (
    project_ref text primary key references projects (ref) on delete cascade,
    registry text not null check (registry <> ''),
    username text not null check (username <> ''),
    password text not null check (password <> ''),
    updated_at timestamptz not null default now()
);

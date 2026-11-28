-- A project's own auth mail. An empty value, or a mail missing from the maps,
-- is the platform's default; a change moves the project's auth_revision.

create table project_mail (
    project_ref text primary key references projects (ref) on delete cascade,
    sender_email text not null default '',
    sender_name text not null default '',
    -- The mail's name (magic_link, confirmation, ...) to its subject or HTML.
    subjects jsonb not null default '{}',
    templates jsonb not null default '{}',
    updated_at timestamptz not null default now()
);

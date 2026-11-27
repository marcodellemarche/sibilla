-- The domains a project's site answers on besides <ref>.site.<domain>. A host
-- belongs to at most one project in the whole platform.

create table site_domains (
    host text primary key check (host ~ '^[a-z0-9.-]{1,253}$'),
    project_ref text not null references projects (ref) on delete cascade,
    created_at timestamptz not null default now(),
    -- Who added it; null when nobody was behind it.
    created_by uuid references users (id)
);

create index site_domains_project_ref on site_domains (project_ref);

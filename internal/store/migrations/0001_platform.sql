-- The platform's own state: who exists, who belongs where, what runs and what
-- was done. Every project's database is separate and unrelated to this one.

create table users (
    id uuid primary key default gen_random_uuid(),
    email text not null check (length(email) between 3 and 320),
    created_at timestamptz not null default now()
);

-- Two people cannot register the same address with different capitalisation.
create unique index users_email_lower_key on users (lower(email));

create table organizations (
    id uuid primary key default gen_random_uuid(),
    slug text not null unique check (slug ~ '^[a-z0-9][a-z0-9-]{1,38}[a-z0-9]$'),
    name text not null check (length(name) between 1 and 200),
    created_at timestamptz not null default now()
);

create table organization_members (
    organization_id uuid not null references organizations (id) on delete cascade,
    user_id uuid not null references users (id) on delete cascade,
    role text not null check (role in ('owner', 'member')),
    primary key (organization_id, user_id)
);

create table organization_quotas (
    organization_id uuid primary key references organizations (id) on delete cascade,
    max_projects integer not null check (max_projects >= 0)
);

create table projects (
    ref text primary key check (ref ~ '^[a-z]{20}$'),
    organization_id uuid not null references organizations (id),
    name text not null check (length(name) between 1 and 200),
    region text not null check (length(region) between 1 and 100),
    status text not null check (status in ('creating', 'healthy', 'failed', 'upgrading', 'deleting', 'deleted')),
    created_at timestamptz not null default now(),
    updated_at timestamptz not null default now(),
    deleted_at timestamptz,
    -- A deleted project is the only one with a deletion time, and the ref stays
    -- taken forever.
    constraint projects_deleted_at_matches_status check ((status = 'deleted') = (deleted_at is not null))
);

create index projects_live_by_organization_idx on projects (organization_id) where deleted_at is null;

create table access_tokens (
    id uuid primary key default gen_random_uuid(),
    user_id uuid not null references users (id) on delete cascade,
    name text not null check (length(name) between 1 and 200),
    -- SHA-256 of the token; the plaintext is shown once and never stored.
    token_hash bytea not null unique,
    created_at timestamptz not null default now(),
    last_used_at timestamptz,
    expires_at timestamptz,
    revoked_at timestamptz
);

create table audit_events (
    id uuid primary key default gen_random_uuid(),
    at timestamptz not null default now(),
    actor_user_id uuid references users (id),
    actor_token_id uuid references access_tokens (id),
    organization_id uuid references organizations (id),
    project_ref text references projects (ref),
    action text not null check (action ~ '^[a-z_]+\.[a-z_]+$'),
    details jsonb not null default '{}'::jsonb
);

create index audit_events_by_organization_idx on audit_events (organization_id, at desc, id);

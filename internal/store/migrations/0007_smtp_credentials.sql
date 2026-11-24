-- The platform's mail settings change as a whole, and every project follows.
-- platform_settings keeps the generation the API last spread: a value the
-- install draws when the credentials change, never a credential.

create table platform_settings (
    name text primary key,
    value text not null,
    updated_at timestamptz not null default now()
);

alter table projects
    add column smtp_revision integer not null default 0,
    add column smtp_applied_revision integer not null default 0,
    add constraint projects_smtp_revisions_sane check (smtp_applied_revision <= smtp_revision);

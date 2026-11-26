-- The platform's own generation: the API image plus a digest of what the engine
-- renders projects from. A project records the revision it was brought to.

insert into platform_settings (name, value) values ('platform.generation', '')
    on conflict (name) do nothing;

create table platform_revision (
    -- One row, ever.
    id boolean primary key default true check (id),
    revision integer not null default 0
);

insert into platform_revision (id, revision) values (true, 0)
    on conflict (id) do nothing;

alter table projects
    add column platform_applied_revision integer not null default 0,
    add constraint projects_platform_revision_sane check (platform_applied_revision >= 0);

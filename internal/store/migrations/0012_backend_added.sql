-- A backend added later (decision 0026): the create deadline counts from
-- backend_requested_at, and backend_generation counts the backends a project had.

alter table projects
    add column backend_requested_at timestamptz,
    add column backend_generation integer not null default 1,
    add constraint projects_backend_generation_sane check (backend_generation >= 0);

update projects set backend_generation = 0 where status = 'no_backend';

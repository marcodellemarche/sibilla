-- A project's auth URL settings: where a sign-in lands by default and which
-- other origins may finish it. auth_revision grows on every change, and
-- auth_applied_revision is what the cluster last got.

alter table projects
    add column auth_site_url text,
    add column auth_uri_allow_list text,
    add column auth_revision integer not null default 0,
    add column auth_applied_revision integer not null default 0,
    add constraint projects_auth_revisions_sane check (auth_applied_revision <= auth_revision);

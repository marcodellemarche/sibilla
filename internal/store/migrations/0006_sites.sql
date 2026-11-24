-- A project's static site: every deploy it uploaded, the files each one holds,
-- and one body per distinct content, kept once within the project.

create table site_deploys (
    project_ref text not null references projects (ref) on delete cascade,
    number integer not null check (number >= 1),
    created_at timestamptz not null default now(),
    -- Who uploaded it; null when nobody was behind the deploy.
    created_by uuid references users (id),
    files integer not null check (files >= 0),
    bytes bigint not null check (bytes >= 0),
    primary key (project_ref, number)
);

-- One row per distinct content within a project, so two deploys that ship the
-- same file keep one copy. The body is stored out of line: reading a range of
-- it reads only that range.
create table site_bodies (
    project_ref text not null references projects (ref) on delete cascade,
    sha256 text not null check (sha256 ~ '^[0-9a-f]{64}$'),
    size bigint not null check (size >= 0),
    body bytea not null,
    primary key (project_ref, sha256)
);

alter table site_bodies alter column body set storage external;

create table site_files (
    project_ref text not null,
    deploy_number integer not null,
    path text not null check (
        path <> ''
        and path !~ '^/'
        and path !~ '\\'
        and path !~ '//'
        and path !~ '(^|/)\.\.?(/|$)'
    ),
    sha256 text not null check (sha256 ~ '^[0-9a-f]{64}$'),
    size bigint not null check (size >= 0),
    primary key (project_ref, deploy_number, path),
    foreign key (project_ref, deploy_number) references site_deploys (project_ref, number) on delete cascade,
    constraint site_files_body_fkey foreign key (project_ref, sha256) references site_bodies (project_ref, sha256)
);

-- Which deploy a visitor gets, or none yet.
create table project_sites (
    project_ref text primary key references projects (ref) on delete cascade,
    live_deploy integer check (live_deploy >= 1),
    foreign key (project_ref, live_deploy) references site_deploys (project_ref, number)
);

-- Every project that exists gets the auth default of decision 0020 (its site
-- address as site_url, the site and the project URL in the allow list), so the
-- reconciler's next pass brings it to the cluster.
update projects set auth_revision = auth_revision + 1 where status <> 'deleted';

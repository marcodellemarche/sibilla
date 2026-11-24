-- A file of a deploy names a body the project holds: the two go together, or
-- the serving path looks for content that is not there. It comes here rather
-- than in 0006 because a migration already applied is never rewritten.

alter table site_files
    add constraint site_files_body_fkey
    foreign key (project_ref, sha256) references site_bodies (project_ref, sha256);

-- A project can live without a backend (decision 0026): no_backend is a live
-- project with nothing in the cluster, removing_backend one whose stack is
-- being taken down while the project stays.

alter table projects drop constraint projects_status_check;
alter table projects add constraint projects_status_check check (status in (
    'creating', 'healthy', 'failed', 'upgrading', 'deleting', 'deleted', 'no_backend', 'removing_backend'));

-- A project whose stack is missing from the cluster, as after a platform dump
-- restored on a new server (decision 0028): its row waits for its backend to be
-- restored into its own ref.

alter table projects drop constraint projects_status_check;
alter table projects add constraint projects_status_check check (status in (
    'creating', 'healthy', 'failed', 'upgrading', 'deleting', 'deleted', 'no_backend', 'removing_backend',
    'awaiting_restore'));

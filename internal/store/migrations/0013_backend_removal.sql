-- Removing a backend (decision 0026): whether the removal keeps a final copy of
-- the database, and when that copy was closed and checked. Both are null while
-- no removal runs.

alter table projects
    add column backend_removal_copy boolean,
    add column backend_closed_at timestamptz;

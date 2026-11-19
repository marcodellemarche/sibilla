-- The argon2id hash of a console password, in its encoded form: it carries its
-- own parameters. A user without one cannot sign in.
alter table users add column password_hash text;
alter table users add column password_updated_at timestamptz;

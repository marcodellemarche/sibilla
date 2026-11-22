-- The sync token a project's Edge Runtime sidecar polls the API with. The
-- API stores only its SHA-256: the plaintext lives in the token Secret in
-- the project's namespace and nowhere else.

create table project_sync_tokens (
    project_ref text primary key references projects (ref),
    token_sha256 text not null check (token_sha256 ~ '^[0-9a-f]{64}$'),
    created_at timestamptz not null default now()
);

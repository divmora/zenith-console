-- Tokens for scripts and CI. Only the SHA-256 of a token is stored.
CREATE TABLE api_tokens (
    id            UUID PRIMARY KEY,
    hash          BYTEA NOT NULL UNIQUE,
    name          TEXT NOT NULL,
    service       BOOLEAN NOT NULL,
    subject       TEXT NOT NULL DEFAULT '',  -- the owner of a personal token, as of their last sign-in
    email         TEXT NOT NULL DEFAULT '',
    groups        TEXT[] NOT NULL DEFAULT '{}',
    verified      BOOLEAN NOT NULL DEFAULT false,
    scopes        TEXT[] NOT NULL,
    repo_ids      TEXT[] NOT NULL DEFAULT '{}', -- empty = every repository; removed ones stay listed
    created_by    TEXT NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL,
    expires_at    TIMESTAMPTZ NOT NULL,
    last_used_at  TIMESTAMPTZ
);
CREATE INDEX api_tokens_subject ON api_tokens (subject);

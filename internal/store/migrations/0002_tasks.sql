CREATE TABLE hosts (
    id          UUID PRIMARY KEY,
    platform    TEXT NOT NULL,
    name        TEXT NOT NULL,
    base_url    TEXT NOT NULL,
    token_env   TEXT NOT NULL,
    created_by  TEXT NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL
);

CREATE TABLE repos (
    id              UUID PRIMARY KEY,
    host_id         UUID NOT NULL REFERENCES hosts (id),
    path            TEXT NOT NULL,
    default_branch  TEXT NOT NULL,
    created_by      TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL,
    UNIQUE (host_id, path)
);

CREATE TABLE tasks (
    id                UUID PRIMARY KEY,
    repo_id           UUID REFERENCES repos (id) ON DELETE SET NULL,
    host_id           UUID,
    repo_path         TEXT NOT NULL,
    base_branch       TEXT NOT NULL,
    prompt            TEXT NOT NULL,
    persona           TEXT NOT NULL DEFAULT '',
    model             TEXT NOT NULL DEFAULT '',
    status            TEXT NOT NULL,
    exit_code         INT,
    error             TEXT NOT NULL DEFAULT '',
    created_by        TEXT NOT NULL,
    created_at        TIMESTAMPTZ NOT NULL,
    started_at        TIMESTAMPTZ,
    finished_at       TIMESTAMPTZ,
    heartbeat_at      TIMESTAMPTZ,
    runner            TEXT NOT NULL DEFAULT '',
    cancel_requested  BOOLEAN NOT NULL DEFAULT false,
    cancelled_by      TEXT NOT NULL DEFAULT '',
    image             TEXT NOT NULL DEFAULT '',
    result            JSON,
    branch            TEXT NOT NULL DEFAULT '',
    commit_sha        TEXT NOT NULL DEFAULT '',
    diff              TEXT,
    diff_truncated    BOOLEAN NOT NULL DEFAULT false,
    bundle            BYTEA
);
CREATE INDEX tasks_queue ON tasks (created_at, id) WHERE status = 'queued';
CREATE INDEX tasks_running ON tasks (status) WHERE status = 'running';
CREATE INDEX tasks_created_at ON tasks (created_at DESC);

CREATE TABLE task_events (
    task_id  UUID NOT NULL REFERENCES tasks (id) ON DELETE CASCADE,
    seq      INT NOT NULL,
    type     TEXT NOT NULL,
    data     JSON NOT NULL, -- JSON, not JSONB: tool output may hold \u0000
    PRIMARY KEY (task_id, seq)
);

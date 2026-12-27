-- Where notifications go: channels set up by admins, and people by email.
CREATE TABLE notification_channels (
    id            UUID PRIMARY KEY,
    name          TEXT NOT NULL,
    kind          TEXT NOT NULL,
    url_env       TEXT NOT NULL,             -- the variable that holds the address; never the address itself
    secret_env    TEXT NOT NULL DEFAULT '',
    repo_ids      TEXT[] NOT NULL DEFAULT '{}', -- empty = every repository; removed ones stay listed
    events        TEXT[] NOT NULL DEFAULT '{}',
    summary       TEXT NOT NULL DEFAULT '',
    include_title BOOLEAN NOT NULL DEFAULT false,
    summary_from  TIMESTAMPTZ NOT NULL,      -- new findings since then are not in a summary yet
    created_by    TEXT NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL
);
CREATE TABLE notification_subscribers (
    subject       TEXT PRIMARY KEY,          -- the person, as of their last sign-in
    email         TEXT NOT NULL,
    groups        TEXT[] NOT NULL DEFAULT '{}',
    verified      BOOLEAN NOT NULL DEFAULT false,
    all_tasks     BOOLEAN NOT NULL DEFAULT false,
    events        TEXT[] NOT NULL DEFAULT '{}',
    summary       TEXT NOT NULL DEFAULT '',
    include_title BOOLEAN NOT NULL DEFAULT false,
    summary_from  TIMESTAMPTZ NOT NULL
);
-- One row for each message to one channel or person.
CREATE TABLE notifications (
    id              UUID PRIMARY KEY,
    channel_id      UUID REFERENCES notification_channels (id) ON DELETE CASCADE,
    subject         TEXT REFERENCES notification_subscribers (subject) ON DELETE CASCADE,
    event           TEXT NOT NULL,
    message         JSONB NOT NULL,
    status          TEXT NOT NULL,
    attempts        INT NOT NULL DEFAULT 0,
    next_attempt_at TIMESTAMPTZ NOT NULL,
    error           TEXT NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ NOT NULL,
    sent_at         TIMESTAMPTZ,
    CHECK ((channel_id IS NULL) <> (subject IS NULL))
);
CREATE INDEX notifications_due ON notifications (next_attempt_at) WHERE status = 'queued';
CREATE INDEX notifications_created ON notifications (created_at);
-- Set when a run ends, cleared together with adding its notifications.
ALTER TABLE tasks ADD COLUMN notice_pending BOOLEAN NOT NULL DEFAULT false;
CREATE INDEX tasks_notice_pending ON tasks (finished_at) WHERE notice_pending;

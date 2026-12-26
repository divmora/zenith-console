-- Problems that scans found, one row per problem of a repository.
CREATE TABLE findings (
    id              UUID PRIMARY KEY,
    repo_id         UUID NOT NULL REFERENCES repos (id) ON DELETE CASCADE,
    fingerprint     TEXT NOT NULL, -- zenith's: the same problem in a later scan has the same one
    title           TEXT NOT NULL,
    category        TEXT NOT NULL,
    severity        TEXT NOT NULL,
    confidence      TEXT NOT NULL,
    path            TEXT NOT NULL,
    start_line      INT NOT NULL,
    end_line        INT NOT NULL,
    evidence        TEXT NOT NULL,
    description     TEXT NOT NULL,
    suggested_fix   TEXT NOT NULL,
    how_to_check    TEXT NOT NULL,
    persona         TEXT NOT NULL DEFAULT '',
    base_branch     TEXT NOT NULL,
    base_sha        TEXT NOT NULL DEFAULT '', -- the commit the lines are of
    scan_task_id    UUID REFERENCES tasks (id) ON DELETE SET NULL, -- the last scan that reported it
    first_seen_at   TIMESTAMPTZ NOT NULL,
    last_seen_at    TIMESTAMPTZ NOT NULL,
    status          TEXT NOT NULL,
    task_id         UUID REFERENCES tasks (id) ON DELETE SET NULL, -- the last task started from it
    started_by      TEXT NOT NULL DEFAULT '',
    started_at      TIMESTAMPTZ,
    -- That task's pull request, kept here because tasks are deleted after the history retention.
    pr_url          TEXT NOT NULL DEFAULT '',
    pr_number       INT NOT NULL DEFAULT 0,
    pr_state        TEXT NOT NULL DEFAULT '',
    pr_checked_at   TIMESTAMPTZ,
    dismissed_by    TEXT NOT NULL DEFAULT '',
    dismissed_at    TIMESTAMPTZ,
    dismiss_reason  TEXT NOT NULL DEFAULT '',
    fixed_at        TIMESTAMPTZ,
    UNIQUE (repo_id, fingerprint)
);
CREATE INDEX findings_task ON findings (task_id) WHERE task_id IS NOT NULL;
CREATE INDEX findings_scan_task ON findings (scan_task_id) WHERE scan_task_id IS NOT NULL;
CREATE INDEX findings_pull_requests ON findings (pr_checked_at) WHERE pr_state = 'open';

ALTER TABLE tasks
    ADD COLUMN kind        TEXT NOT NULL DEFAULT '', -- 'scan' looks for problems and changes nothing
    ADD COLUMN finding_id  UUID REFERENCES findings (id) ON DELETE SET NULL;
CREATE INDEX tasks_finding ON tasks (finding_id) WHERE finding_id IS NOT NULL;

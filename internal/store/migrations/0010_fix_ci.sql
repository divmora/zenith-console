-- Following the CI of the pull requests the console opened.
ALTER TABLE pull_requests
    ADD COLUMN ci_checked_at  TIMESTAMPTZ,
    ADD COLUMN ci_attempts    INT NOT NULL DEFAULT 0, -- fixes tried since CI last passed
    ADD COLUMN ci_key         TEXT NOT NULL DEFAULT '', -- the CI result the last one was for
    ADD COLUMN ci_task_id     UUID REFERENCES tasks (id) ON DELETE SET NULL, -- the last one
    ADD COLUMN ci_stopped     BOOLEAN NOT NULL DEFAULT false; -- said on the pull request that it needs a person
CREATE INDEX pull_requests_ci ON pull_requests (ci_checked_at) WHERE state = 'open';
CREATE INDEX pull_requests_ci_task ON pull_requests (ci_task_id) WHERE ci_task_id IS NOT NULL;

-- Pull requests the console opened. Kept when the task that opened one is
-- deleted (history retention), so later work on it still finds it.
CREATE TABLE pull_requests (
    id           UUID PRIMARY KEY,
    repo_id      UUID NOT NULL REFERENCES repos (id) ON DELETE CASCADE,
    number       INT NOT NULL,
    url          TEXT NOT NULL,
    branch       TEXT NOT NULL,
    base_branch  TEXT NOT NULL,
    task_id      UUID REFERENCES tasks (id) ON DELETE SET NULL, -- the task that opened it
    model        TEXT NOT NULL DEFAULT '', -- the opening task's; later work uses it too
    state        TEXT NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL,
    UNIQUE (repo_id, number)
);
CREATE INDEX pull_requests_task ON pull_requests (task_id) WHERE task_id IS NOT NULL;

INSERT INTO pull_requests (id, repo_id, number, url, branch, base_branch, task_id, model, state, created_at)
SELECT gen_random_uuid(), repo_id, pr_number, pr_url, branch, base_branch, id, model, 'open', COALESCE(published_at, created_at)
FROM tasks WHERE publish_state = 'done' AND repo_id IS NOT NULL AND pr_number > 0 AND branch <> ''
ORDER BY created_at
ON CONFLICT DO NOTHING;

ALTER TABLE tasks
    ADD COLUMN pull_request_id  UUID REFERENCES pull_requests (id) ON DELETE SET NULL, -- kind 'revise': the one it works on
    ADD COLUMN revise_input     JSON; -- its review comments and CI logs
CREATE INDEX tasks_pull_request ON tasks (pull_request_id) WHERE pull_request_id IS NOT NULL;

ALTER TABLE repos ADD COLUMN fix_ci BOOLEAN NOT NULL DEFAULT false;

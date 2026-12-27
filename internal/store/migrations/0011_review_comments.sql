-- Review comments given to a task, so none is given twice.
CREATE TABLE review_comments (
    pull_request_id  UUID NOT NULL REFERENCES pull_requests (id) ON DELETE CASCADE,
    comment_id       TEXT NOT NULL,
    PRIMARY KEY (pull_request_id, comment_id)
);

-- A queued task isn't started before this: more review comments may join it.
ALTER TABLE tasks ADD COLUMN start_after TIMESTAMPTZ;

ALTER TABLE repos ADD COLUMN all_review_comments BOOLEAN NOT NULL DEFAULT false;

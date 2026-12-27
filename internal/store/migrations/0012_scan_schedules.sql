-- A schedule of kind 'scan' looks for problems, one persona on one area per run.
ALTER TABLE schedules
    ADD COLUMN kind        TEXT NOT NULL DEFAULT '',
    ADD COLUMN personas    TEXT[] NOT NULL DEFAULT '{}', -- empty = problems of every kind
    ADD COLUMN areas       TEXT[] NOT NULL DEFAULT '{}', -- paths; empty = the whole repository
    ADD COLUMN max_tokens  BIGINT NOT NULL DEFAULT 0;

ALTER TABLE tasks ADD COLUMN max_tokens BIGINT NOT NULL DEFAULT 0; -- 0 = zenith's default

-- The last scan of each persona and area of a schedule, kept when its task is deleted.
CREATE TABLE schedule_scans (
    schedule_id  UUID NOT NULL REFERENCES schedules (id) ON DELETE CASCADE,
    persona      TEXT NOT NULL,
    area         TEXT NOT NULL,
    task_id      UUID,
    state        TEXT NOT NULL DEFAULT '', -- what the scan looked at; the same state needs no second scan
    status       TEXT NOT NULL DEFAULT '', -- the task's, once it ended
    found        INT NOT NULL DEFAULT 0,
    covered      BOOLEAN NOT NULL DEFAULT false, -- the scan got through the area
    started_at   TIMESTAMPTZ,
    scanned_at   TIMESTAMPTZ,
    checked_at   TIMESTAMPTZ, -- the last time a run left the area out
    missing      BOOLEAN NOT NULL DEFAULT false, -- because the branch has no such path
    PRIMARY KEY (schedule_id, persona, area)
);
CREATE INDEX schedule_scans_task ON schedule_scans (task_id) WHERE task_id IS NOT NULL;

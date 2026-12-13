CREATE TABLE schedules (
    id             UUID PRIMARY KEY,
    name           TEXT NOT NULL,
    repo_id        UUID NOT NULL REFERENCES repos (id) ON DELETE CASCADE,
    cron           TEXT NOT NULL,
    prompt         TEXT NOT NULL DEFAULT '',
    persona        TEXT NOT NULL DEFAULT '',
    model          TEXT NOT NULL DEFAULT '',
    approve_plan   BOOLEAN NOT NULL DEFAULT false,
    enabled        BOOLEAN NOT NULL DEFAULT true,
    next_run_at    TIMESTAMPTZ,
    last_run_at    TIMESTAMPTZ,
    last_task_id   UUID,
    created_by     TEXT NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL
);
CREATE INDEX schedules_due ON schedules (next_run_at) WHERE enabled;

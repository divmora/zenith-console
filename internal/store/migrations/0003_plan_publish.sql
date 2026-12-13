ALTER TABLE hosts ADD COLUMN api_url TEXT NOT NULL DEFAULT '';

ALTER TABLE tasks
    ADD COLUMN approve_plan        BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN checkpoint          BYTEA,
    ADD COLUMN resume_action       TEXT NOT NULL DEFAULT '',
    ADD COLUMN resume_text         TEXT NOT NULL DEFAULT '',
    ADD COLUMN resumed_by          TEXT NOT NULL DEFAULT '',
    ADD COLUMN publish_state       TEXT NOT NULL DEFAULT '',
    ADD COLUMN publish_error       TEXT NOT NULL DEFAULT '',
    ADD COLUMN publish_started_at  TIMESTAMPTZ,
    ADD COLUMN pr_url              TEXT NOT NULL DEFAULT '',
    ADD COLUMN pr_number           INT NOT NULL DEFAULT 0,
    ADD COLUMN pr_draft            BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN published_by        TEXT NOT NULL DEFAULT '',
    ADD COLUMN published_at        TIMESTAMPTZ;

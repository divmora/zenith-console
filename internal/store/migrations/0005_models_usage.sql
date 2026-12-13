CREATE TABLE model_profiles (
    name          TEXT PRIMARY KEY,
    provider      TEXT NOT NULL,
    model         TEXT NOT NULL,
    api_key_env   TEXT NOT NULL DEFAULT '',
    base_url      TEXT NOT NULL DEFAULT '',
    region        TEXT NOT NULL DEFAULT '',
    input_price   DOUBLE PRECISION NOT NULL DEFAULT 0, -- USD per million input tokens
    output_price  DOUBLE PRECISION NOT NULL DEFAULT 0, -- USD per million output tokens
    created_by    TEXT NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL,
    updated_at    TIMESTAMPTZ NOT NULL
);

ALTER TABLE tasks
    ADD COLUMN model_spec     TEXT NOT NULL DEFAULT '',
    ADD COLUMN input_tokens   BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN output_tokens  BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN cached_tokens  BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN model_calls    INT NOT NULL DEFAULT 0,
    ADD COLUMN cost_usd       DOUBLE PRECISION NOT NULL DEFAULT 0;
CREATE INDEX tasks_finished_at ON tasks (finished_at) WHERE finished_at IS NOT NULL;

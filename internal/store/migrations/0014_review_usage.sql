-- The part of a task's tokens and cost that zenith's review of the change used.
ALTER TABLE tasks
    ADD COLUMN review_tokens   BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN review_cost_usd DOUBLE PRECISION NOT NULL DEFAULT 0;

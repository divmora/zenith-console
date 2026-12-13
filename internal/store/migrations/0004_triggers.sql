ALTER TABLE hosts ADD COLUMN webhook_secret_env TEXT NOT NULL DEFAULT '';

ALTER TABLE tasks
    ADD COLUMN source        TEXT NOT NULL DEFAULT '',
    ADD COLUMN issue_number  INT NOT NULL DEFAULT 0,
    ADD COLUMN issue_url     TEXT NOT NULL DEFAULT '',
    ADD COLUMN project_id    TEXT NOT NULL DEFAULT '';

-- Webhook deliveries already handled, so a redelivery starts nothing twice.
CREATE TABLE webhook_deliveries (
    host_id      UUID NOT NULL,
    delivery_id  TEXT NOT NULL,
    received_at  TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (host_id, delivery_id)
);
CREATE INDEX webhook_deliveries_received_at ON webhook_deliveries (received_at);

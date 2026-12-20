-- +goose Up
ALTER TABLE tickets
    ADD COLUMN IF NOT EXISTS is_overdue BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS overdue_at TIMESTAMPTZ;

CREATE INDEX IF NOT EXISTS idx_tickets_overdue ON tickets(is_overdue) WHERE is_overdue = TRUE;

-- +goose Down
DROP INDEX IF EXISTS idx_tickets_overdue;
ALTER TABLE tickets
    DROP COLUMN IF EXISTS overdue_at,
    DROP COLUMN IF EXISTS is_overdue;

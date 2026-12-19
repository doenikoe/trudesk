-- +goose Up
ALTER TABLE ticket_statuses
    ADD COLUMN IF NOT EXISTS is_resolved BOOLEAN NOT NULL DEFAULT FALSE;

UPDATE ticket_statuses
SET is_resolved = TRUE
WHERE LOWER(name) = 'resolved';

-- +goose Down
ALTER TABLE ticket_statuses
    DROP COLUMN IF EXISTS is_resolved;

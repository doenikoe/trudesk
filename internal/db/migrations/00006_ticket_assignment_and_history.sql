-- +goose Up
ALTER TABLE tickets
    ADD COLUMN IF NOT EXISTS team_id UUID REFERENCES teams(id) ON DELETE SET NULL;

CREATE INDEX IF NOT EXISTS idx_tickets_team_id ON tickets(team_id);

ALTER TABLE ticket_history
    ADD COLUMN IF NOT EXISTS old_value TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS new_value TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE ticket_history
    DROP COLUMN IF EXISTS new_value,
    DROP COLUMN IF EXISTS old_value;

DROP INDEX IF EXISTS idx_tickets_team_id;

ALTER TABLE tickets
    DROP COLUMN IF EXISTS team_id;

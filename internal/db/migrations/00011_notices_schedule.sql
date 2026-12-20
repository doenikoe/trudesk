-- +goose Up
ALTER TABLE notices
    ADD COLUMN IF NOT EXISTS starts_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS ends_at TIMESTAMPTZ;

CREATE INDEX IF NOT EXISTS idx_notices_active_window ON notices(active, starts_at, ends_at);

-- +goose Down
DROP INDEX IF EXISTS idx_notices_active_window;
ALTER TABLE notices
    DROP COLUMN IF EXISTS ends_at,
    DROP COLUMN IF EXISTS starts_at;

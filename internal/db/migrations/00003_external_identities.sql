-- +goose Up
ALTER TABLE users
    ADD COLUMN IF NOT EXISTS external_subject_id TEXT UNIQUE,
    ADD COLUMN IF NOT EXISTS auth_provider TEXT NOT NULL DEFAULT 'local';

CREATE INDEX IF NOT EXISTS idx_users_auth_provider ON users(auth_provider);

-- +goose Down
DROP INDEX IF EXISTS idx_users_auth_provider;
ALTER TABLE users
    DROP COLUMN IF EXISTS auth_provider,
    DROP COLUMN IF EXISTS external_subject_id;

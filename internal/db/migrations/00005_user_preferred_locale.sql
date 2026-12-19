-- +goose Up
ALTER TABLE users
    ADD COLUMN IF NOT EXISTS preferred_locale TEXT NOT NULL DEFAULT 'en';

-- +goose Down
ALTER TABLE users
    DROP COLUMN IF EXISTS preferred_locale;

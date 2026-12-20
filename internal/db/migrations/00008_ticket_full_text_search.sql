-- +goose Up
CREATE EXTENSION IF NOT EXISTS pg_trgm;

ALTER TABLE tickets
    ADD COLUMN IF NOT EXISTS search_vector tsvector
        GENERATED ALWAYS AS (
            setweight(to_tsvector('english', coalesce(subject, '')), 'A') ||
            setweight(to_tsvector('english', coalesce(issue, '')), 'B')
        ) STORED;

CREATE INDEX IF NOT EXISTS idx_tickets_search_vector ON tickets USING GIN (search_vector);
CREATE INDEX IF NOT EXISTS idx_tickets_subject_trgm ON tickets USING GIN (subject gin_trgm_ops);

-- +goose Down
DROP INDEX IF EXISTS idx_tickets_subject_trgm;
DROP INDEX IF EXISTS idx_tickets_search_vector;
ALTER TABLE tickets DROP COLUMN IF EXISTS search_vector;

-- +goose Up
-- Which replica of a managed pool answered an attempt, the command that started it and the GPUs it was seen on.
-- Null for a provider that is not a managed pool.
ALTER TABLE request_attempts ADD COLUMN served_by jsonb;

-- +goose Down
ALTER TABLE request_attempts DROP COLUMN served_by;

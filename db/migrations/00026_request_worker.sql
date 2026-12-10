-- +goose Up
-- A model or connector call made in a person's worker session is recorded with the worker it came through
-- (docs/worker-codex.md). The person is the key's owner as for any call.
ALTER TABLE requests ADD COLUMN worker_id text;

-- +goose Down
ALTER TABLE requests DROP COLUMN worker_id;

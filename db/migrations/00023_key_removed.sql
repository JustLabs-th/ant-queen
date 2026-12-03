-- +goose Up
-- A revoked key can be removed from the list. The row stays, because requests and budgets refer to it.
ALTER TABLE api_keys ADD COLUMN removed_at timestamptz;

-- +goose Down
ALTER TABLE api_keys DROP COLUMN removed_at;

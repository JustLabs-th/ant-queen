-- +goose Up
ALTER TABLE api_keys ADD COLUMN policy_name text REFERENCES policies(name) ON DELETE RESTRICT;
CREATE INDEX api_keys_policy ON api_keys(policy_name) WHERE policy_name IS NOT NULL;

-- +goose Down
ALTER TABLE api_keys DROP COLUMN policy_name;

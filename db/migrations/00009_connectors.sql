-- +goose Up
-- External tool servers Ant Code reaches through POST /v1/mcp. The credential is sealed with
-- the gateway encryption key ("connector:<name>" as associated data) and never leaves the
-- gateway; NULL means none is stored.
CREATE TABLE connectors (
 name text PRIMARY KEY,
 kind text NOT NULL CHECK (kind IN ('remote_mcp')),
 url text NOT NULL,
 enabled boolean NOT NULL DEFAULT true,
 credential_sealed bytea,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now()
);
-- Which connectors a policy (SSO identities) or an API key may use. Empty for everything that
-- exists today, so nobody gains a connector until an Owner grants it.
ALTER TABLE policies ADD COLUMN allowed_connectors text[] NOT NULL DEFAULT '{}';
ALTER TABLE api_keys ADD COLUMN allowed_connectors text[] NOT NULL DEFAULT '{}';
-- +goose Down
ALTER TABLE api_keys DROP COLUMN allowed_connectors;
ALTER TABLE policies DROP COLUMN allowed_connectors;
DROP TABLE connectors;

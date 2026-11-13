-- +goose Up
-- Providers added from the Admin UI. The API key is sealed with the gateway
-- encryption key (AES-256-GCM, provider name as associated data).
CREATE TABLE providers (
 name text PRIMARY KEY,
 type text NOT NULL CHECK (type IN ('openai','anthropic')),
 base_url text NOT NULL,
 api_key_sealed bytea,
 updated_at timestamptz NOT NULL DEFAULT now()
);
-- +goose Down
DROP TABLE providers;

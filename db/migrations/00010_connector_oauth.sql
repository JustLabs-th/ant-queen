-- +goose Up
-- How a connector authenticates its callers upstream. shared: one credential for everyone
-- (connectors.credential_sealed is the bearer token). per_user: each person connects their own
-- account through OAuth 2.0 (authorization code with PKCE) at oauth_issuer; credential_sealed
-- is then the OAuth client secret, and each person's tokens live in connector_tokens.
ALTER TABLE connectors
 ADD COLUMN auth text NOT NULL DEFAULT 'shared' CHECK (auth IN ('shared','per_user')),
 ADD COLUMN oauth_issuer text NOT NULL DEFAULT '',
 ADD COLUMN oauth_client_id text NOT NULL DEFAULT '',
 ADD COLUMN oauth_scopes text NOT NULL DEFAULT '';
-- One person's tokens for a per_user connector, sealed with the gateway encryption key
-- ("connector-token:<connector>:<user id>" as associated data).
CREATE TABLE connector_tokens (
 connector text NOT NULL REFERENCES connectors(name) ON DELETE CASCADE,
 user_id text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 token_sealed bytea NOT NULL,
 account text NOT NULL DEFAULT '',
 expires_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (connector, user_id)
);
-- An authorization in progress: single use, short-lived. Only the state's hash is kept.
CREATE TABLE connector_oauth_states (
 state_hash text PRIMARY KEY,
 connector text NOT NULL REFERENCES connectors(name) ON DELETE CASCADE,
 user_id text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 verifier text NOT NULL,
 expires_at timestamptz NOT NULL
);
-- +goose Down
DROP TABLE connector_oauth_states;
DROP TABLE connector_tokens;
ALTER TABLE connectors DROP COLUMN oauth_scopes, DROP COLUMN oauth_client_id, DROP COLUMN oauth_issuer, DROP COLUMN auth;

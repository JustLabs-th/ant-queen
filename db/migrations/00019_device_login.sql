-- +goose Up
-- Signing in to ant-drones, ant-worker and other tools through queen (docs/login-broker.md). A tool starts
-- a device grant, the person approves it in a browser after signing in with the identity provider, and the
-- tool trades it for queen's own tokens. Only hashes of codes and tokens are kept.

CREATE TABLE device_grants (
 device_hash text PRIMARY KEY,
 user_code text NOT NULL UNIQUE,
 client_id text NOT NULL,
 status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','approved','denied','used')),
 user_id text REFERENCES users(id) ON DELETE CASCADE,
 groups jsonb NOT NULL DEFAULT '[]',
 reason text NOT NULL DEFAULT '',
 interval_seconds int NOT NULL DEFAULT 5,
 last_polled_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(),
 expires_at timestamptz NOT NULL
);

-- One row per signed-in tool. The access token is short; the refresh token lasts days and is replaced at each
-- use. Revoking a row ends the sign-in at once. groups is what the identity provider said at sign-in.
CREATE TABLE login_tokens (
 id text PRIMARY KEY,
 user_id text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 client_id text NOT NULL,
 access_hash text NOT NULL UNIQUE,
 refresh_hash text NOT NULL UNIQUE,
 groups jsonb NOT NULL DEFAULT '[]',
 created_at timestamptz NOT NULL DEFAULT now(),
 access_expires_at timestamptz NOT NULL,
 refresh_expires_at timestamptz NOT NULL,
 last_used_at timestamptz,
 revoked_at timestamptz
);
CREATE INDEX login_tokens_user ON login_tokens(user_id);

-- +goose Down
DROP TABLE login_tokens;
DROP TABLE device_grants;

-- +goose Up
-- jti of every accepted back-channel logout token, so a captured token cannot
-- be replayed. Tokens are only accepted within 5 minutes of their iat, so a row
-- is needed for 10 minutes at most; the worker drops older ones.
CREATE TABLE logout_tokens (
 jti_hash text PRIMARY KEY,
 seen_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX logout_tokens_seen_at ON logout_tokens (seen_at);
-- +goose Down
DROP TABLE logout_tokens;

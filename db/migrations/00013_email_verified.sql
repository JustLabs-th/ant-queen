-- +goose Up
-- Whether the identity provider marked the person's e-mail address verified (email_verified: true) the
-- last time they signed in. An address nobody has verified must not be taken as proof of who someone is,
-- so linking a personal connector account, which is matched by e-mail, requires it. Existing rows start
-- unverified and are set at the person's next sign-in or SSO bearer call.
ALTER TABLE users ADD COLUMN email_verified boolean NOT NULL DEFAULT false;
-- +goose Down
ALTER TABLE users DROP COLUMN email_verified;

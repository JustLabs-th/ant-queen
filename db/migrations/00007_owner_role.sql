-- +goose Up
-- Owners can do everything Admins can, plus change providers (upstream
-- credentials) and people's roles. Existing Admins had all of that, so they
-- become Owners and nobody loses access.
ALTER TABLE users DROP CONSTRAINT users_role_check;
ALTER TABLE users ADD CONSTRAINT users_role_check CHECK (role IN ('owner','admin','viewer'));
UPDATE users SET role='owner' WHERE role='admin';
-- +goose Down
UPDATE users SET role='admin' WHERE role='owner';
ALTER TABLE users DROP CONSTRAINT users_role_check;
ALTER TABLE users ADD CONSTRAINT users_role_check CHECK (role IN ('admin','viewer'));

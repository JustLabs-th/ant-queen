-- +goose Up
-- Gateway-wide settings changed in the Admin UI.
CREATE TABLE settings (
 key text PRIMARY KEY,
 value jsonb NOT NULL,
 updated_at timestamptz NOT NULL DEFAULT now()
);
-- Whether a request's captured payloads are sealed with the gateway encryption key.
-- Each request keeps the mode it was captured with, so switching the setting never
-- makes older captures unreadable. Everything captured before this migration is sealed.
ALTER TABLE requests ADD COLUMN encrypted boolean NOT NULL DEFAULT true;
-- +goose Down
ALTER TABLE requests DROP COLUMN encrypted;
DROP TABLE settings;
